package workbench

import "net/http"

// The desktop programs a paired phone lists among its tools: those of the
// agents this computer has, as its own side panel lists them. Claude Desktop
// comes first while its component is installed; every other agent whose
// declaration names a desktop application that can run follows. The phone
// opens each in its remote window (/api/mobile/desktop/open with app).

type mobileApp struct {
	PreferredDesktop string `json:"preferred_desktop,omitempty"`
	// ID is the agent. An unnamed manual open uses the built-in desktop.
	ID      string `json:"id"`
	Title   string `json:"title"`
	Builtin bool   `json:"builtin,omitempty"`
	// An account may own the default window without having a separate display.
	DefaultAccountID string `json:"default_account_id,omitempty"`
	// Accounts are the agent's enabled accounts, for a window of each.
	Accounts []conversationAccount `json:"accounts,omitempty"`
}

// Only the default physical display is reachable on the phone. Its owner
// need not be the default CLI account. Never infer it from a label or order.
func (s *Server) nativePhoneDesktop() (mobileApp, bool) {
	if s.claudeComponentRemoved(claudeDesktopComponent) {
		return mobileApp{}, false
	}
	s.claudeAccounts.mu.Lock()
	list, err := s.loadClaudeAccounts()
	s.claudeAccounts.mu.Unlock()
	if err != nil || !list.hasDefaultDesktop() {
		return mobileApp{}, false
	}
	native := claudeAgentInfo()
	app := mobileApp{ID: native.ID, Title: native.DesktopTitle, Builtin: native.Builtin, DefaultAccountID: appDefaultID}
	if list.RestoredDefault != nil {
		// A restored default can share the same account as a private display.
		// Its observed owner is tracked separately from DesktopInstanceID.
		app.DefaultAccountID = list.RestoredDefault.AccountID
	} else if owner := list.desktopOwner("default"); owner != nil {
		app.DefaultAccountID = owner.ID
		if owner.DesktopStatus == "signed_out" {
			app.DefaultAccountID = ""
		}
	}
	return app, true
}

func (s *Server) mobileApps() []mobileApp {
	apps := []mobileApp{}
	if app, ok := s.nativePhoneDesktop(); ok {
		apps = append(apps, app)
	}
	for _, p := range s.agentApps() {
		if p.desktop == nil {
			continue
		}
		app := mobileApp{ID: p.app.App, Title: p.app.Title}
		if !p.accountless {
			s.appAccounts.mu.Lock()
			list, err := s.loadAppAccounts(p.app.App)
			s.appAccounts.mu.Unlock()
			// An unreadable list cannot tell us which window to offer.
			// Omit just this app, including for older phone clients.
			if err != nil {
				continue
			}
			app.PreferredDesktop = list.PreferredDesktop
			app.Accounts = list.enabledConversationAccounts()
		}
		apps = append(apps, app)
	}
	return apps
}

// GET /api/mobile/apps lists the desktop programs the phone can open.
func (s *Server) mobileAppsRoute(w http.ResponseWriter, r *http.Request) {
	if !s.mobileUnlocked(w, r) {
		return
	}
	jsonReply(w, map[string]any{"apps": s.mobileApps()})
}
