package workbench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// Readings of plugin apps follow Claude's pace: at most once a minute for
// each account, two at a time.
const (
	appQuotaInterval   = time.Minute
	appQuotaConcurrent = 2
	appMonitorInterval = time.Minute
)

// appAccountSwitch is the last move of an app's work to another account.
type appAccountSwitch struct {
	From   string `json:"from"`
	To     string `json:"to"`
	At     int64  `json:"at"`
	Reason string `json:"reason"`
}

// takeRefresh reports whether the account may be read now, and marks it.
func (s *Server) takeRefresh(app, id string, now time.Time) bool {
	m := &s.appAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.refreshed == nil {
		m.refreshed = map[string]int64{}
	}
	key := app + "/" + id
	if last := m.refreshed[key]; last != 0 && now.Unix()-last < int64(appQuotaInterval/time.Second) {
		return false
	}
	m.refreshed[key] = now.Unix()
	return true
}

func (s *Server) refreshSlot(ctx context.Context) (func(), error) {
	m := &s.appAccounts
	m.mu.Lock()
	if m.refreshing == nil {
		m.refreshing = make(chan struct{}, appQuotaConcurrent)
	}
	slots := m.refreshing
	m.mu.Unlock()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// readAppAccount asks the adapter who is signed in and what is left. Only
// a reading taken now is returned: the caller can count it as fresh.
func (s *Server) readAppAccount(ctx context.Context, p pluginApp, id string, now time.Time) (appIdentity, appQuota, error) {
	release, err := s.refreshSlot(ctx)
	if err != nil {
		return appIdentity{}, appQuota{}, err
	}
	defer release()
	// One adapter for the whole reading: for an account with an egress
	// node, a copy started in its network for both calls.
	adapter, done, err := s.accountAdapter(ctx, p, id)
	if err != nil {
		return appIdentity{}, appQuota{}, err
	}
	defer done()
	var identity appIdentity
	if err := s.callAdapterRole(ctx, adapter, p, accounts.ToolIdentity, id, &identity); err != nil {
		return appIdentity{}, appQuota{}, err
	}
	identity = checkIdentity(identity)
	reading := appQuota{Status: accounts.StatusNotApplicable}
	if p.app.Quota != nil && identity.LoggedIn {
		if err := s.callAdapterRole(ctx, adapter, p, accounts.ToolQuota, id, &reading); err != nil {
			reading = appQuota{Status: accounts.StatusError}
		} else {
			// Held against the time the answer came, not the start of the
			// refresh: an adapter that reads live stamps its windows with
			// the moment it asked, later than now.
			reading = checkQuota(reading, p.app.Quota.Kinds, time.Now())
		}
	}
	return identity, reading, nil
}

// refreshAppAccounts reads one account (id) or all, each at most once a
// minute, and records the readings. The default window is read with them,
// or alone (id "default", or the ID of the account it joined as).
func (s *Server) refreshAppAccounts(ctx context.Context, p pluginApp, id string, _ bool) error {
	if p.problem != "" {
		return errors.New(p.problem)
	}
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return err
	}
	now := time.Now()
	if joined := list.defaultAccount(); id == "" || id == appDefaultID || joined != nil && joined.ID == id {
		if s.takeRefresh(p.app.App, appDefaultID, now) {
			if err := s.refreshAppDefault(ctx, p, now); err != nil {
				return err
			}
		}
		if id != "" {
			return nil
		}
	}
	var ids []string
	for _, a := range list.Accounts {
		if (id == "" || a.ID == id) && !a.isDefault() {
			ids = append(ids, a.ID)
		}
	}
	if id != "" && len(ids) == 0 {
		return errors.New("账号不存在，请刷新后重试")
	}
	for _, account := range ids {
		if !s.takeRefresh(p.app.App, account, now) {
			continue
		}
		identity, reading, err := s.readAppAccount(ctx, p, account, now)
		if err != nil {
			diagnostics.Log("warn", "app-accounts", p.app.App+": "+err.Error())
			continue
		}
		if err := s.noteAppReading(p.app.App, account, identity, reading, now); err != nil {
			return err
		}
	}
	return nil
}

// refreshAppDefault reads the sign-in of the app's default window, the
// instance with the real home, and keeps it for the panel. A failed
// reading keeps the last one, with why it failed.
// When the default window has joined the list, its account takes the
// reading too, as any account's.
func (s *Server) refreshAppDefault(ctx context.Context, p pluginApp, now time.Time) error {
	identity, reading, err := s.readAppAccount(ctx, p, "", now)
	s.noteDefaultReading(p.app.App, identity, reading, err, now)
	if err != nil {
		return nil
	}
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return err
	}
	if joined := list.defaultAccount(); joined != nil {
		return s.noteAppReading(p.app.App, joined.ID, identity, reading, now)
	}
	return nil
}

func (s *Server) noteDefaultReading(app string, identity appIdentity, reading appQuota, err error, now time.Time) {
	m := &s.appAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.defaults == nil {
		m.defaults = map[string]appDefaultView{}
	}
	view, seen := m.defaults[app]
	if err != nil {
		diagnostics.Log("warn", "app-accounts", app+" default: "+err.Error())
		if !seen {
			view.Status = "unknown"
		}
		view.Error = err.Error()
		m.defaults[app] = view
		return
	}
	view.Error, view.CheckedAt = "", now.Unix()
	if !identity.LoggedIn {
		m.defaults[app] = appDefaultView{Status: "signed_out", CheckedAt: now.Unix()}
		return
	}
	// Another sign-in than the last one: the old readings are not its own.
	if subject := accounts.Subject(identity.Email, identity.Organization); subject != view.subject {
		view = appDefaultView{subject: subject, CheckedAt: now.Unix()}
	}
	view.Status, view.Email, view.Organization, view.Plan = "ready", identity.Email, identity.Organization, identity.Plan
	// noteQuota merges into the windows in place: work on a copy, so a
	// snapshot taken before never sees it change.
	record := appAccountRecord{Windows: slices.Clone(view.Windows), Scope: view.Scope}
	record.noteQuota(reading, now.Unix())
	view.Windows, view.Scope, view.UsageStatus, view.UsageCheckedAt = record.Windows, record.Scope, record.UsageStatus, record.UsageCheckedAt
	m.defaults[app] = view
}

// Register the existing sign-in under a stable ID. A first edit and the
// account record are one write. Only an explicit opt-in enables scheduling.
func (s *Server) joinAppDefault(ctx context.Context, p pluginApp, in appAccountInput) (string, error) {
	if p.problem != "" {
		return "", errors.New(p.problem)
	}
	edit := in.Action == "configure_default"
	if edit && (p.desktop == nil || in.Order != nil || in.ID != "") {
		return "", errors.New("未知的操作")
	}
	var node, id string
	if edit && in.ProxyNodeID != nil && *in.ProxyNodeID != "" {
		if !s.op.TryLock() {
			return "", errBrowserBusy
		}
		defer s.op.Unlock()
		if !s.appAccounts.routeMu.TryLock() {
			return "", errBrowserBusy
		}
		defer s.appAccounts.routeMu.Unlock()
		if !s.accountDesktopsSupported() {
			return "", errUnsupportedAccountNetwork
		}
		node = *in.ProxyNodeID
		if err := s.validateAccountNode(node); err != nil {
			return "", err
		}
		if err := s.checkAppRouteChange(ctx, p, defaultAppRecord()); err != nil {
			return "", err
		}
	}
	err := s.changeAppAccounts(p.app.App, func(list *appAccountList) error {
		view, read := s.appAccounts.defaults[p.app.App]
		if !read || view.Status != "ready" || view.Error != "" || in.Identity == "" || accounts.NormalizeEmail(in.Identity) != view.Email {
			return errors.New("默认窗口的登录已变化，请刷新后重试")
		}
		if list.bySubject(view.subject) != nil || list.defaultAccount() != nil {
			return errors.New("账号已在列表中")
		}
		id = newAppAccountID(*list)
		list.Accounts = append(list.Accounts, appAccountRecord{ID: id, Source: appDefaultID, Status: "ready", Enabled: !edit, ManualDefault: edit, ProxyNodeID: node,
			Email: view.Email, Organization: view.Organization, Plan: view.Plan, Subject: view.subject,
			Windows: slices.Clone(view.Windows), Scope: view.Scope, CheckedAt: view.CheckedAt, UsageStatus: view.UsageStatus, UsageCheckedAt: view.UsageCheckedAt})
		if edit {
			in.ID = id
			return in.apply(list)
		}
		return nil
	})
	return id, err
}

func (s *Server) noteAppReading(app, id string, identity appIdentity, reading appQuota, now time.Time) error {
	return s.changeAppAccounts(app, func(list *appAccountList) error {
		list.noteIdentity(id, identity, now.Unix())
		// Readings of another sign-in than the account's are not its own.
		if a := list.find(id); a != nil && a.Status == "ready" {
			a.noteQuota(reading, now.Unix())
		}
		return nil
	})
}

// startAppAccountMonitor watches the running accounts of plugin apps: it
// keeps their readings current and moves their work on when, and only when,
// an account is confirmed used up.
func (s *Server) startAppAccountMonitor() {
	s.appAccounts.monitor.Do(func() {
		// Counted with the other monitors, so closing the workbench waits
		// for it to stop.
		s.mu.Lock()
		if s.closing {
			s.mu.Unlock()
			return
		}
		ctx := s.lifetimeContextLocked()
		s.monitors.Add(1)
		s.mu.Unlock()
		go func() {
			defer s.monitors.Done()
			ticker := time.NewTicker(appMonitorInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
				if !s.vmRunning() {
					continue
				}
				apps := s.pluginApps()
				for _, p := range apps {
					if p.problem == "" && p.desktop != nil {
						s.checkAppContinuation(ctx, p, time.Now())
					}
				}
				// After the continuation check, which takes its own fresh
				// readings: the accounts it did not read are read here.
				s.refreshRunningApps(ctx, apps, time.Now())
			}
		}()
	})
}

// refreshRunningApps reads the quota of every account whose window is open,
// the default window's included, at most once a minute each. Without it an
// account is read only while the accounts panel is on screen, so the user
// working in the app's own window sees readings from whenever the panel was
// last open. A window that is still starting reads as unavailable, which
// keeps the last reading; the next minute reads it again.
func (s *Server) refreshRunningApps(ctx context.Context, apps []pluginApp, now time.Time) {
	var wanted []pluginApp
	for _, p := range apps {
		if p.problem == "" && p.desktop != nil && p.app.Quota != nil {
			wanted = append(wanted, p)
		}
	}
	if len(wanted) == 0 {
		return
	}
	// One look at the environment for every app.
	units, err := s.activeDesktopUnits(ctx)
	if err != nil {
		return
	}
	for _, p := range wanted {
		s.refreshRunningAppAccounts(ctx, p, units, now)
	}
}

func (s *Server) refreshRunningAppAccounts(ctx context.Context, p pluginApp, units map[string]bool, now time.Time) {
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil || list.newer {
		return
	}
	// The default window, and with it the account it joined as.
	if units["desktop-"+p.desktop.id+".service"] && s.takeRefresh(p.app.App, appDefaultID, now) {
		_ = s.refreshAppDefault(ctx, p, now)
	}
	for _, a := range list.Accounts {
		if a.isDefault() || !units["desktop-"+appAccountInstanceOf(p, a)+".service"] || !s.takeRefresh(p.app.App, a.ID, now) {
			continue
		}
		identity, reading, err := s.readAppAccount(ctx, p, a.ID, now)
		if err != nil {
			diagnostics.Log("warn", "app-accounts", p.app.App+": "+err.Error())
			continue
		}
		_ = s.noteAppReading(p.app.App, a.ID, identity, reading, now)
	}
}

// activeDesktopUnits are the desktop units running in the environment.
func (s *Server) activeDesktopUnits(ctx context.Context) (map[string]bool, error) {
	return s.desktopUnitsInStates(ctx, "active")
}

// A request can time out while its service is starting or stopping. These
// windows still own their profile and egress until systemd finishes.
func (s *Server) busyDesktopUnits(ctx context.Context) (map[string]bool, error) {
	return s.desktopUnitsInStates(ctx, "active,activating,reloading,deactivating")
}

func (s *Server) desktopUnitsInStates(ctx context.Context, states string) (map[string]bool, error) {
	if s.appAccounts.units != nil {
		return s.appAccounts.units(ctx)
	}
	if !s.vmRunning() {
		return nil, errors.New("请先启动 Cage 环境")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	// Do not hide a failed service query behind a successful cut.
	out, err := s.guestQuick(ctx, "units=$(systemctl list-units --state="+states+" --plain --no-legend 'desktop-*.service') && printf '%s\n' \"$units\" | cut -d' ' -f1")
	if err != nil {
		return nil, err
	}
	units := map[string]bool{}
	for _, unit := range strings.Fields(string(out)) {
		units[unit] = true
	}
	return units, nil
}

// activeAppInstances are the account instances of an app that are running.
func (s *Server) activeAppInstances(ctx context.Context, p pluginApp, list appAccountList) (map[string]bool, error) {
	units, err := s.activeDesktopUnits(ctx)
	if err != nil {
		return nil, err
	}
	active := map[string]bool{}
	for _, a := range list.Accounts {
		active[a.ID] = units["desktop-"+appAccountInstanceOf(p, a)+".service"]
	}
	return active, nil
}

// continuation is the decision for one running account.
type continuation struct {
	source, target string
	reason         string
}

// decideAppContinuation applies the unified rule to an account that is
// running: the adapter's quota event, or a reading taken now, must show the
// account used up for the model in use, and the policy, group and a
// candidate must allow a move. It reads only; the caller acts.
func decideAppContinuation(list appAccountList, source string, eventsSupported bool, events []appEvent, fresh *appQuota, active map[string]bool, now time.Time) continuation {
	a := list.find(source)
	if a == nil {
		return continuation{}
	}
	// "ask" is decided like "allow"; the caller then only tells the user.
	policy := list.Scheduling.SwitchPolicy
	if policy == "ask" {
		policy = "allow"
	}
	in := accounts.ContinueInput{Policy: policy, SourceGroup: a.HandoffGroup, EventsSupported: eventsSupported, Scope: a.Scope, Now: now, Source: a.Windows}
	if eventsSupported {
		for _, e := range events {
			if e.At <= now.Unix() && now.Unix()-e.At <= int64(accounts.Fresh/time.Second) && (e.Model == "" || a.Scope == "" || e.Model == a.Scope) {
				switch e.Kind {
				case accounts.SignalQuota:
					in.Signal = accounts.SignalQuota
				case accounts.SignalOverloaded, accounts.SignalAuth, accounts.SignalUnknown:
					if in.Signal == "" {
						in.Signal = e.Kind
					}
				}
			}
		}
	}
	if fresh != nil {
		in.ReadingPulled = true
		in.Source, in.Scope = fresh.Windows, fresh.Scope
	}
	if ok, reason := accounts.ShouldContinue(in); !ok {
		return continuation{source: source, reason: reason}
	}
	var candidates []accounts.Candidate
	for _, c := range list.Accounts {
		if c.ID == source || c.HandoffGroup != a.HandoffGroup {
			continue
		}
		count := 0
		if active[c.ID] {
			count = 1
		}
		candidates = append(candidates, accounts.Candidate{ID: c.ID, Enabled: c.Enabled, Ready: c.Status == "ready", Active: count, Windows: c.Windows, Scope: in.Scope})
	}
	target := accounts.Pick(candidates, list.Scheduling.Mode, list.LastPick, "", now)
	if target == "" {
		return continuation{source: source, reason: "no_candidate"}
	}
	return continuation{source: source, target: target}
}

// checkAppContinuation looks at each running account of an app once.
func (s *Server) checkAppContinuation(ctx context.Context, p pluginApp, now time.Time) {
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil || list.newer || list.Scheduling.SwitchPolicy == "wait" || len(list.Accounts) < 2 {
		return
	}
	active, err := s.activeAppInstances(ctx, p, list)
	if err != nil {
		return
	}
	eventsSupported := p.adapter != nil && p.adapter.OffersRoleTool(accounts.ToolEvents)
	for _, a := range list.Accounts {
		if !active[a.ID] || a.HandoffGroup == "" {
			continue
		}
		var events []appEvent
		if eventsSupported {
			var answer struct {
				Events []appEvent `json:"events"`
			}
			if s.callAccountRole(ctx, p, accounts.ToolEvents, a.roleAccount(), &answer) != nil {
				continue
			}
			events = answer.Events
		}
		if eventsSupported && !slices.ContainsFunc(events, func(e appEvent) bool { return e.Kind == accounts.SignalQuota }) {
			continue
		}
		// Confirm with a reading taken now, as Claude confirms before it
		// switches. Without events this reading is the trigger itself.
		key := a.ID
		if a.isDefault() {
			key = appDefaultID
		}
		if !s.takeRefresh(p.app.App, key, now) {
			continue
		}
		identity, reading, err := s.readAppAccount(ctx, p, a.roleAccount(), now)
		if err != nil {
			continue
		}
		if a.isDefault() {
			s.noteDefaultReading(p.app.App, identity, reading, nil, now)
		}
		_ = s.noteAppReading(p.app.App, a.ID, identity, reading, now)
		s.appAccounts.mu.Lock()
		list, err = s.loadAppAccounts(p.app.App)
		s.appAccounts.mu.Unlock()
		if err != nil {
			return
		}
		decision := decideAppContinuation(list, a.ID, eventsSupported, events, &reading, active, now)
		if decision.target == "" {
			continue
		}
		s.continueAppAccount(ctx, p, list, decision, active)
		return
	}
}

// continueAppAccount opens the target account's instance and, when the
// user chose so, stops the used-up one. With the ask policy it only tells
// the user. The default window is never stopped, even joined as an account.
func (s *Server) continueAppAccount(ctx context.Context, p pluginApp, list appAccountList, d continuation, active map[string]bool) {
	from, to := list.find(d.source), list.find(d.target)
	if from == nil || to == nil {
		return
	}
	title := func(a *appAccountRecord) string {
		if a.Label != "" {
			return a.Label
		}
		return fmt.Sprintf("#%d", a.Number)
	}
	if list.Scheduling.SwitchPolicy != "allow" {
		s.setMessage(fmt.Sprintf("%s 账号 %s 的额度已用完，可以切换到 %s", p.app.Title, title(from), title(to)))
		return
	}
	target, err := s.appAccountDesktopTarget(p, d.target)
	if err != nil {
		return
	}
	// The conversation goes along when the plugin can move it, before the
	// window it continues in opens.
	s.handoffOnSwitch(ctx, p, *from, *to)
	if !active[d.target] {
		if _, _, err := s.desktopAppOps.start(s, target, "start", func(ctx context.Context) error {
			return s.runDesktopAppSession(ctx, target, "start")
		}); err != nil {
			diagnostics.Log("warn", "app-accounts", "continue: "+err.Error())
			return
		}
	}
	_ = s.changeAppAccounts(p.app.App, func(l *appAccountList) error {
		l.LastPick = d.target
		l.LastSwitch = &appAccountSwitch{From: d.source, To: d.target, At: time.Now().Unix(), Reason: "quota"}
		return nil
	})
	if list.Scheduling.CloseExhausted && !from.isDefault() {
		if source, err := s.appAccountDesktopTarget(p, d.source); err == nil {
			_, _, _ = s.desktopAppOps.start(s, source, "stop", func(ctx context.Context) error {
				return s.runDesktopAppSession(ctx, source, "stop")
			})
		}
	}
	s.setMessage(fmt.Sprintf("%s 账号 %s 的额度已用完，已打开 %s", p.app.Title, title(from), title(to)))
}
