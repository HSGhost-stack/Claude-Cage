package workbench

import "net/http"

// The desktop programs a paired phone lists among its tools: those of the
// agents this computer has, as its own side panel lists them. Claude Desktop
// comes first while its component is installed; every other agent whose
// declaration names a desktop application that can run follows. The phone
// opens each in its remote window (/api/mobile/desktop/open with app).

type mobileApp struct {
	// ID is the agent; "claude" is Claude Desktop, opened without app.
	ID    string `json:"id"`
	Title string `json:"title"`
	// Accounts are the agent's enabled accounts, for a window of each.
	Accounts []conversationAccount `json:"accounts,omitempty"`
}

func (s *Server) mobileApps() []mobileApp {
	apps := []mobileApp{}
	if !s.claudeComponentRemoved(claudeDesktopComponent) {
		apps = append(apps, mobileApp{ID: claudeAgentID, Title: "Claude Desktop"})
	}
	for _, p := range s.agentApps() {
		if p.app.DesktopApp == "" || p.problem != "" {
			continue
		}
		app := mobileApp{ID: p.app.App, Title: p.app.Title}
		if !p.accountless {
			for _, account := range s.conversationAccounts(p.app.App) {
				if account.ID != appDefaultID {
					app.Accounts = append(app.Accounts, account)
				}
			}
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
