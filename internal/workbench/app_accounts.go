package workbench

import (
	"context"
	"net/http"

	"github.com/sylvinus/agent-vm/internal/accounts"
)

// Item 7: the generic multi-account framework. Every app with accounts has
// an adapter. Claude's is built in and is a facade over the existing Claude
// account code (claude_app_adapter.go); app plugins will add theirs. The
// framework itself never reads or writes an app's files directly.

// appAccountInfo is what an adapter declares about its app.
type appAccountInfo struct {
	App     string `json:"app"`
	Title   string `json:"title"`
	Builtin bool   `json:"builtin"`
	// Command is the word after `cage` for this app's accounts. Claude
	// keeps its own forms (`cage <account>`, `cage claude`), so it has none.
	Command string `json:"command,omitempty"`
	// Panel is the workbench page that manages a built-in app's accounts.
	Panel string `json:"panel,omitempty"`
	// Login lists where an account can sign in: terminal, desktop, browser.
	Login []string `json:"login"`
	// Optional extension points, shown only when the adapter has them.
	Extensions []string `json:"extensions"`
	// Egress: per-account proxy nodes. Claude only, by decision.
	Egress bool `json:"egress"`
	// For an app a plugin describes: the plugin, whether accounts open a
	// desktop app or a terminal program, why the app cannot be used now,
	// and whether a Claude account of the same name takes the command.
	Plugin          string `json:"plugin,omitempty"`
	Desktop         bool   `json:"desktop,omitempty"`
	CLI             bool   `json:"cli,omitempty"`
	Problem         string `json:"problem,omitempty"`
	ProblemCode     string `json:"problem_code,omitempty"`
	ProblemDetail   string `json:"problem_detail,omitempty"`
	CommandShadowed bool   `json:"command_shadowed,omitempty"`
	// DesktopPlugin and DesktopAppID name the app's own desktop
	// application, whose default window is not an account: the sidebar
	// shows it at the head of the app's windows.
	DesktopPlugin string `json:"desktop_plugin,omitempty"`
	DesktopAppID  string `json:"desktop_app_id,omitempty"`
}

// appAccountView is one account in the framework's common form.
type appAccountView struct {
	ID                string            `json:"id"`
	Number            uint32            `json:"number"`
	Name              string            `json:"name"`
	Label             string            `json:"label"`
	Enabled           bool              `json:"enabled"`
	Status            string            `json:"status"`
	Email             string            `json:"email,omitempty"`
	Organization      string            `json:"organization,omitempty"`
	Plan              string            `json:"plan,omitempty"`
	HandoffGroup      string            `json:"handoff_group,omitempty"`
	Windows           []accounts.Window `json:"windows"`
	UsageStatus       string            `json:"usage_status,omitempty"`
	UsageCheckedAt    int64             `json:"usage_checked_at,omitempty"`
	DesktopInstanceID string            `json:"desktop_instance_id,omitempty"`
	// DesktopRunning: the account's own window is open. Read only while
	// the environment runs; false when it cannot be read.
	DesktopRunning bool `json:"desktop_running,omitempty"`
	// Plugin apps only.
	Scope   string             `json:"scope,omitempty"`
	Notices []appAccountNotice `json:"notices,omitempty"`
}

type appAccountScheduling struct {
	Mode         string `json:"mode"`
	SwitchPolicy string `json:"switch_policy"`
	// CloseExhausted stops an account's instance once its work has moved
	// to another account. Plugin apps only; off unless chosen.
	CloseExhausted bool `json:"close_exhausted,omitempty"`
}

type appAccountsEntry struct {
	appAccountInfo
	Scheduling    appAccountScheduling `json:"scheduling"`
	Accounts      []appAccountView     `json:"accounts"`
	UnknownFields []string             `json:"unknown_fields,omitempty"`
	Error         string               `json:"error,omitempty"`
	// LastSwitch is the last automatic move to another account.
	LastSwitch *appAccountSwitch `json:"last_switch,omitempty"`
}

// appAccountAdapter is implemented once per app. This first stage is
// read-only: changes still go through each app's own routes.
type appAccountAdapter interface {
	info() appAccountInfo
	// snapshot reads the app's accounts without contacting the
	// environment or writing anything.
	snapshot(ctx context.Context) (appAccountsEntry, error)
}

func (s *Server) appAccountAdapters() []appAccountAdapter {
	adapters := []appAccountAdapter{claudeAppAdapter{s}}
	for _, app := range s.pluginApps() {
		adapters = append(adapters, pluginAppAdapter{s, app})
	}
	return adapters
}

// GET /api/app-accounts lists every app that has accounts, for the sidebar
// and for `cage <app> <account>`. An app whose data cannot be read is listed
// with its error, so one app never hides the others.
func (s *Server) listAppAccounts(w http.ResponseWriter, r *http.Request) {
	s.startAppAccountMonitor()
	apps := []appAccountsEntry{}
	for _, adapter := range s.appAccountAdapters() {
		entry, err := adapter.snapshot(r.Context())
		if err != nil {
			entry = appAccountsEntry{appAccountInfo: adapter.info(), Accounts: []appAccountView{}, Error: err.Error()}
		}
		apps = append(apps, entry)
	}
	s.markRunningAppDesktops(r.Context(), apps)
	jsonReply(w, struct {
		Apps []appAccountsEntry `json:"apps"`
	}{apps})
}

// markRunningAppDesktops marks the accounts whose own window is open, with
// one look at the environment for every app. A failed look marks none.
func (s *Server) markRunningAppDesktops(ctx context.Context, apps []appAccountsEntry) {
	wanted := false
	for _, app := range apps {
		for _, a := range app.Accounts {
			wanted = wanted || a.DesktopInstanceID != ""
		}
	}
	if !wanted {
		return
	}
	units, err := s.activeDesktopUnits(ctx)
	if err != nil {
		return
	}
	for i := range apps {
		for j, a := range apps[i].Accounts {
			if a.DesktopInstanceID != "" {
				apps[i].Accounts[j].DesktopRunning = units["desktop-"+a.DesktopInstanceID+".service"]
			}
		}
	}
}
