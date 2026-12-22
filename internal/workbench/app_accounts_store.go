package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"sync"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
)

// Item 7: the accounts of the applications plugins describe. Each app has
// a file of its own, <profile>/app-accounts/<app>.json, written only here.
// Unlike Claude's registry it has a version; members this version does not
// know are kept as they are, and a file from a newer version is shown but
// never rewritten. An account's egress node works as a Claude account's.

const appAccountsVersion = 1

// appAccountNotice is something the environment helper had to do that the
// user should know: a copy it kept aside, a path it could not link.
type appAccountNotice struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Backup string `json:"backup,omitempty"`
	Error  string `json:"error,omitempty"`
}

type appAccountRecord struct {
	ID     string `json:"id"`
	Number uint32 `json:"number"`
	Name   string `json:"name,omitempty"`
	Label  string `json:"label,omitempty"`
	// Enabled takes part in automatic picks; an explicit choice ignores it.
	Enabled bool `json:"enabled"`
	// Status is pending (signing in), ready, signed_out, changed (another
	// sign-in than the one recorded) or duplicate (signed in as another
	// account already is).
	Status string `json:"status"`
	// Source is "default" for the default window's sign-in, joined to the
	// list as Claude's default login is: it keeps the real home and the
	// default instance, and has no home or window of its own.
	Source string `json:"source,omitempty"`
	// Editing the only sign-in should not change the previous no-roster
	// CLI fallback. An explicit scheduling decision ends this exception.
	ManualDefault bool   `json:"manual_default,omitempty"`
	Email         string `json:"email,omitempty"`
	Organization  string `json:"organization,omitempty"`
	Plan          string `json:"plan,omitempty"`
	Subject       string `json:"subject,omitempty"`
	HandoffGroup  string `json:"handoff_group,omitempty"`
	// ProxyNodeID is the account's egress node, as a Claude account's: its
	// window and terminals run in net-<id>, bound to that node, and never
	// fall back to the environment's egress. Empty follows the environment.
	ProxyNodeID string `json:"proxy_node_id,omitempty"`
	// LaunchArgs are optional per-account arguments appended when this
	// account's desktop window starts.
	LaunchArgs []string `json:"launch_args,omitempty"`
	// Windows are the last readings, kept until a newer reading replaces
	// them; Scope is the model in use when they were taken.
	Windows        []accounts.Window  `json:"windows,omitempty"`
	Scope          string             `json:"scope,omitempty"`
	CheckedAt      int64              `json:"checked_at,omitempty"`
	UsageStatus    string             `json:"usage_status,omitempty"`
	UsageCheckedAt int64              `json:"usage_checked_at,omitempty"`
	Notices        []appAccountNotice `json:"notices,omitempty"`

	extra map[string]json.RawMessage
}

type appAccountList struct {
	// The preferred window is a shortcut, independent of CLI scheduling and home ownership.
	PreferredDesktop  string               `json:"preferred_desktop,omitempty"`
	DefaultLaunchArgs []string             `json:"default_launch_args,omitempty"`
	Version           int                  `json:"version"`
	LastNumber        uint32               `json:"last_number"`
	Accounts          []appAccountRecord   `json:"accounts"`
	Scheduling        appAccountScheduling `json:"scheduling"`
	LastPick          string               `json:"last_pick,omitempty"`
	LastSwitch        *appAccountSwitch    `json:"last_switch,omitempty"`

	extra map[string]json.RawMessage
	// newer is a file written by a later version: shown, never saved.
	newer bool
}

var (
	appAccountRecordFields = jsonFieldNames(reflect.TypeFor[appAccountRecord]())
	appAccountListFields   = jsonFieldNames(reflect.TypeFor[appAccountList]())
)

func (r appAccountRecord) MarshalJSON() ([]byte, error) {
	type plain appAccountRecord
	data, err := json.Marshal(plain(r))
	if err != nil {
		return nil, err
	}
	return appendMembers(data, r.extra)
}

func (r *appAccountRecord) UnmarshalJSON(data []byte) error {
	type plain appAccountRecord
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	p.extra = unknownJSONFields(data, appAccountRecordFields)
	*r = appAccountRecord(p)
	return nil
}

func (l appAccountList) MarshalJSON() ([]byte, error) {
	type plain appAccountList
	data, err := json.Marshal(plain(l))
	if err != nil {
		return nil, err
	}
	return appendMembers(data, l.extra)
}

func (l *appAccountList) UnmarshalJSON(data []byte) error {
	type plain appAccountList
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	p.extra = unknownJSONFields(data, appAccountListFields)
	*l = appAccountList(p)
	return nil
}

// unknownFields names the preserved members, as Claude's registry does.
func (l appAccountList) unknownFields() []string {
	out := sortedKeys(l.extra)
	for _, a := range l.Accounts {
		for _, name := range sortedKeys(a.extra) {
			out = append(out, "#"+strconv.FormatUint(uint64(a.Number), 10)+" "+name)
		}
	}
	return out
}

// isDefault reports whether the account is the default window's sign-in.
func (r appAccountRecord) isDefault() bool { return r.Source == appDefaultID }

// roleAccount is the account as the role tools know it: "" is the default
// instance, with the real home.
func (r appAccountRecord) roleAccount() string {
	if r.isDefault() {
		return ""
	}
	return r.ID
}

// bySubject finds the account signed in as subject.
func (l *appAccountList) bySubject(subject string) *appAccountRecord {
	for i := range l.Accounts {
		if subject != "" && l.Accounts[i].Subject == subject {
			return &l.Accounts[i]
		}
	}
	return nil
}

// defaultAccount is the joined default window, if there is one.
func (l *appAccountList) defaultAccount() *appAccountRecord {
	for i := range l.Accounts {
		if l.Accounts[i].isDefault() {
			return &l.Accounts[i]
		}
	}
	return nil
}

func (l *appAccountList) onlyManualDefault() bool {
	return len(l.Accounts) == 1 && l.Accounts[0].isDefault() && l.Accounts[0].ManualDefault && !l.Accounts[0].Enabled
}

func (l *appAccountList) find(id string) *appAccountRecord {
	for i := range l.Accounts {
		if l.Accounts[i].ID == id {
			return &l.Accounts[i]
		}
	}
	return nil
}

// appAccountsState serializes changes to the apps' files.
type appAccountsState struct {
	mu sync.Mutex
	// Desktop starts run outside s.op. Serialize route changes with the
	// interval between resolving a route and the unit becoming visible.
	routeMu sync.RWMutex
	// refreshed is when each account's quota was last read, for the limit
	// of one reading a minute; refreshing bounds readings to two at once.
	refreshed  map[string]int64
	refreshing chan struct{}
	// defaults are the readings of each app's default window, by app.
	defaults map[string]appDefaultView
	monitor  sync.Once
	// helper, in tests, runs app-account.py instead of the environment.
	helper func(ctx context.Context, command string, spec []byte) ([]byte, error)
	// routedSpawn, in tests, starts the adapter's copy for an account's
	// network instead of the environment.
	routedSpawn func(ctx context.Context, p pluginApp, account, node string) (*exec.Cmd, error)
	// units, in tests, lists the running desktop units instead of the
	// environment.
	units func(ctx context.Context) (map[string]bool, error)
	// roleCall, in tests, answers the extensions' role calls instead of
	// the plugin.
	roleCall func(ctx context.Context, p pluginApp, tool, account string, extra map[string]any, out any) error
}

func (s *Server) appAccountsPath(app string) string {
	return filepath.Join(s.profile, "app-accounts", app+".json")
}

var errAppAccountsNewer = errors.New("这个应用的账号文件来自更新版本的 Cage，已保留原样，未作修改。请升级 Cage 后再更改")

// loadAppAccounts reads an app's accounts. Caller holds appAccounts.mu.
func (s *Server) loadAppAccounts(app string) (appAccountList, error) {
	data, err := os.ReadFile(s.appAccountsPath(app))
	if errors.Is(err, os.ErrNotExist) {
		return appAccountList{Version: appAccountsVersion, Accounts: []appAccountRecord{}, Scheduling: appAccountScheduling{Mode: accounts.ModeBalanced, SwitchPolicy: "ask"}}, nil
	}
	if err != nil {
		return appAccountList{}, fmt.Errorf("读取应用账号失败：%w", err)
	}
	var list appAccountList
	if err := json.Unmarshal(data, &list); err != nil || list.Version < 1 {
		return appAccountList{}, errors.New("应用账号文件无法识别，已保留原样，未作修改")
	}
	list.newer = list.Version > appAccountsVersion
	if list.Accounts == nil {
		list.Accounts = []appAccountRecord{}
	}
	if list.Scheduling.Mode == "" {
		list.Scheduling.Mode = accounts.ModeBalanced
	}
	if list.Scheduling.SwitchPolicy == "" {
		list.Scheduling.SwitchPolicy = "ask"
	}
	list.checkPreferredDesktop()
	return list, nil
}

func (l *appAccountList) checkPreferredDesktop() {
	if l.PreferredDesktop != "" {
		if a := l.find(l.PreferredDesktop); a == nil || !a.Enabled || a.isDefault() {
			l.PreferredDesktop = ""
		}
	}
}

// saveAppAccounts gives new accounts their numbers and command names and
// writes the file. Caller holds appAccounts.mu.
func (s *Server) saveAppAccounts(app string, list appAccountList) error {
	if list.newer {
		return errAppAccountsNewer
	}
	list.checkPreferredDesktop()
	numbers := make([]uint32, len(list.Accounts))
	for i, a := range list.Accounts {
		numbers[i] = a.Number
	}
	last, err := accounts.AssignNumbers(numbers, list.LastNumber)
	if err != nil {
		return err
	}
	// An account still signing in gets its command name once it has an
	// identity to name it after; until then its number reaches it.
	var named []int
	var entries []accounts.NameEntry
	for i := range list.Accounts {
		list.Accounts[i].Number = numbers[i]
		a := list.Accounts[i]
		if a.Status == "pending" && a.Name == "" {
			continue
		}
		named = append(named, i)
		entries = append(entries, accounts.NameEntry{Name: a.Name, Label: a.Label, Email: a.Email, Number: a.Number})
	}
	for j, name := range accounts.DeriveNames(entries) {
		list.Accounts[named[j]].Name = name
	}
	list.LastNumber, list.Version = last, appAccountsVersion
	if err := os.MkdirAll(filepath.Dir(s.appAccountsPath(app)), 0o700); err != nil {
		return err
	}
	if err := writePrivate(s.appAccountsPath(app), list); err != nil {
		return fmt.Errorf("应用账号未保存，请检查配置目录权限和磁盘空间：%w", err)
	}
	return nil
}

// newAppAccountID is 24 lowercase hexadecimal digits, as Claude's.
func newAppAccountID(list appAccountList) string {
	for {
		id := randomToken()[:24]
		if _, err := hex.DecodeString(id); err == nil && list.find(id) == nil {
			return id
		}
	}
}

// appAccountInstance is the environment's name for an account's own
// instance of a plugin desktop application. It never equals the default
// instance's, desktopAppInstance(plugin, app), which keeps the real home.
func appAccountInstance(plugin, desktopApp, account string) string {
	sum := sha256.Sum256([]byte("desktop-app\x00" + plugin + "\x00" + desktopApp + "\x00" + account))
	return hex.EncodeToString(sum[:12])
}

// appAccountInstanceOf is the instance an account opens: the default one
// for the default window's sign-in. The app must have a desktop app.
func appAccountInstanceOf(p pluginApp, a appAccountRecord) string {
	if a.isDefault() {
		return p.desktop.id
	}
	return appAccountInstance(p.desktop.plugin, p.desktop.app.ID, a.ID)
}

// appAccountHome is an account's home folder in the environment, in the
// form linuxTemplate renders.
func appAccountHome(app, account string) string {
	return "/home/cage/.local/share/workbench/apps/" + app + "/accounts/" + account + "/home"
}

// resolveAppAccount finds an account by ID, number, command name, then
// email or label, as resolveCLIAccount does for Claude.
func resolveAppAccount(list appAccountList, selector string) (string, error) {
	if selector == "" {
		return "", errors.New("请指定账号")
	}
	for _, a := range list.Accounts {
		if a.ID == selector || strconv.FormatUint(uint64(a.Number), 10) == selector {
			return a.ID, nil
		}
	}
	for _, match := range []func(appAccountRecord) bool{
		func(a appAccountRecord) bool { return a.Name != "" && a.Name == selector },
		func(a appAccountRecord) bool { return a.Email != "" && accounts.NormalizeEmail(selector) == a.Email },
		func(a appAccountRecord) bool { return a.Label != "" && a.Label == selector },
	} {
		var found []string
		for _, a := range list.Accounts {
			if match(a) {
				found = append(found, a.ID)
			}
		}
		if len(found) == 1 {
			return found[0], nil
		}
		if len(found) > 1 {
			return "", fmt.Errorf("有多个账号符合 %s，请改用编号", selector)
		}
	}
	return "", fmt.Errorf("%w %s", errAppAccountUnknown, selector)
}

// errAppAccountUnknown is a selector that names no account at all, unlike
// one that names several.
var errAppAccountUnknown = errors.New("没有找到账号")

// noteIdentity records what the adapter read. A different sign-in than the
// recorded one marks the account changed; one another account already has
// marks it duplicate. Neither replaces the recorded identity.
func (l *appAccountList) noteIdentity(id string, identity appIdentity, now int64) {
	a := l.find(id)
	if a == nil {
		return
	}
	a.CheckedAt = now
	if !identity.LoggedIn || identity.Email == "" {
		if a.Status != "pending" {
			a.Status = "signed_out"
		}
		return
	}
	subject := accounts.Subject(identity.Email, identity.Organization)
	if a.Subject != "" && a.Subject != subject {
		a.Status = "changed"
		return
	}
	if slices.ContainsFunc(l.Accounts, func(o appAccountRecord) bool { return o.ID != id && o.Subject == subject }) {
		a.Status = "duplicate"
		return
	}
	a.Subject, a.Email, a.Organization, a.Plan, a.Status = subject, identity.Email, identity.Organization, identity.Plan, "ready"
}

// noteQuota keeps the newest reading of each window: an empty answer does
// not erase the last one, and an older one never replaces a newer. A
// reported answer names every window the account has: one it no longer
// names is gone (an app that groups its quota anew); a partial one adds to
// the last.
func (a *appAccountRecord) noteQuota(reading appQuota, now int64) {
	a.UsageStatus, a.UsageCheckedAt = reading.Status, now
	if reading.Status != accounts.StatusReported && reading.Status != accounts.StatusPartial {
		return
	}
	a.Scope = reading.Scope
	for _, w := range reading.Windows {
		i := slices.IndexFunc(a.Windows, func(old accounts.Window) bool { return old.Key == w.Key && old.Kind == w.Kind })
		switch {
		case i < 0:
			a.Windows = append(a.Windows, w)
		case w.ObservedAt >= a.Windows[i].ObservedAt:
			a.Windows[i] = w
		}
	}
	if reading.Status == accounts.StatusReported && len(reading.Windows) > 0 {
		a.Windows = slices.DeleteFunc(a.Windows, func(old accounts.Window) bool {
			return !slices.ContainsFunc(reading.Windows, func(w accounts.Window) bool { return w.Key == old.Key && w.Kind == old.Kind })
		})
	}
}
