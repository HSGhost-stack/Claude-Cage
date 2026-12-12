package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
)

// A paired phone's remote desktop shows one application window at a time:
// Claude Desktop by default, or, when the phone names an agent with `app`
// (and optionally one of its accounts with `account`), that agent's plugin
// desktop application. Each plugin application runs on a display of its own
// (/run/desktop-<instance>, see linux-app-desktop.sh); the host resolves the
// agent into that instance and the guest's view attaches to it.

// phoneDesktopApp is what a phone desktop session shows. The zero value is
// Claude Desktop.
type phoneDesktopApp struct {
	// instance is the plugin application's instance, the unit
	// desktop-<instance>.service; empty for Claude Desktop.
	instance string
	// title names the window in messages and frames.
	title string
}

func (a phoneDesktopApp) label() string {
	if a.title != "" {
		return a.title
	}
	return phoneDesktop.label()
}

var phoneAppName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// validPhoneDesktopApp checks the phone's choice before anything is looked up.
func validPhoneDesktopApp(app, account string) bool {
	if app == "" {
		return account == ""
	}
	return phoneAppName.MatchString(app) && (account == "" || validClaudeID(account) || app == claudeAgentID && account == appDefaultID)
}

// resolvePhoneDesktopApp turns the agent (and account) a phone named into the
// window to show. An error carries the status and message for the phone.
func (s *Server) resolvePhoneDesktopApp(app, account string) (phoneDesktopApp, int, string) {
	if app == "" || app == claudeAgentID {
		if account != "" {
			// Recheck the binding after the phone's catalog snapshot. The
			// default window may since have been removed or changed owners.
			if desktop, ok := s.nativePhoneDesktop(); !ok || desktop.DefaultAccountID != account {
				return phoneDesktopApp{}, http.StatusBadRequest, "此账号的桌面窗口暂不可用，请刷新后重试"
			}
		}
		return phoneDesktopApp{}, 0, ""
	}
	p, ok := s.agentApp(app)
	if !ok {
		return phoneDesktopApp{}, http.StatusNotFound, "这台电脑上没有这个应用，请刷新后重试"
	}
	if p.desktop == nil {
		if p.problem != "" {
			return phoneDesktopApp{}, http.StatusNotFound, p.problem
		}
		return phoneDesktopApp{}, http.StatusNotFound, p.app.Title + " 没有桌面版"
	}
	target := *p.desktop
	if account != "" {
		if p.accountless {
			return phoneDesktopApp{}, http.StatusBadRequest, p.app.Title + " 没有多个账号"
		}
		var err error
		if target, err = s.appAccountDesktopTarget(p, account); err != nil {
			return phoneDesktopApp{}, http.StatusNotFound, err.Error()
		}
	}
	title := target.app.Title
	if title == "" {
		title = p.app.Title
	}
	return phoneDesktopApp{instance: target.id, title: title}, 0, ""
}

// phoneDesktopAppConfirmed reports whether the guest's reply to an open
// names the application asked for. A guest helper from before this feature
// ignores the field and attaches to Claude Desktop instead.
func phoneDesktopAppConfirmed(out []byte, app phoneDesktopApp) bool {
	if app.instance == "" {
		return true
	}
	var reply struct {
		App string `json:"app"`
	}
	return json.Unmarshal(out, &reply) == nil && reply.App == app.instance
}

// phoneDesktopAppNotRunning is the phone's message for an application whose
// window is not open on the computer (the guest helper answers 412).
func phoneDesktopAppNotRunning(w http.ResponseWriter, app phoneDesktopApp) {
	http.Error(w, app.label()+" 没有在运行，请先在电脑上打开它", http.StatusConflict)
}

// phoneDesktopAppOutdated is the phone's message for a guest helper that
// cannot show plugin applications yet.
func phoneDesktopAppOutdated(w http.ResponseWriter, app phoneDesktopApp) {
	http.Error(w, "请在电脑的 Cage 中更新客机组件，再从手机打开 "+app.label(), http.StatusUpgradeRequired)
}

// desktopAppResizeScript resizes a plugin application's display for the
// computer's viewer. While a phone shows that display it holds its size, as
// it does Claude Desktop's: the size is recorded and the phone view's release
// (view.py restore_layout) applies it.
func desktopAppResizeScript(id string, wid, hei int, scale string) string {
	hold := fmt.Sprintf(`printf '%%s %%s %%s\n' %d %d "$scale" > /run/desktop-%s/desktop-size
if grep -qsF '"app": "%s"' /run/phone-desktop/layout.json; then exit 0; fi
`, wid, hei, id, id)
	return instanceResizeScript(id, wid, hei, scale, hold)
}
