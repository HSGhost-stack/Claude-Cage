package workbench

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// Claude Desktop and Claude account management are part of the application
// upstream. This fork lists them on the plugin page as two built-in parts
// that can be taken out and put back, the way another agent's desktop
// application and account plugin are installed and removed.
//
// Taking one out hides it and stops it from being used; nothing the user
// made is deleted:
//
//   - claude-desktop: the application is removed from the environment
//     (claude_desktop_remove.go) and cannot be installed or opened until the
//     part is put back. Sign-ins and settings stay.
//   - claude-accounts: registered accounts stay in claude-accounts.json but
//     no longer take part. New Claude terminals use the environment's own
//     sign-in, accounts are not switched, and the list reads as empty. A
//     conversation that already belongs to an account still resumes with it.
//
// Upstream files only ask claudeComponentRemoved at those places.
const (
	claudeDesktopComponent  = "claude-desktop"
	claudeAccountsComponent = "claude-accounts"

	claudeDesktopRemovedMessage  = "Claude Desktop 已卸载，请先在插件页安装。"
	claudeAccountsRemovedMessage = "Claude 账号管理已卸载，请先在插件页安装。"
)

var claudeComponentNames = []string{claudeDesktopComponent, claudeAccountsComponent}

// claudeComponentState is what claude-components.json in the configuration
// directory holds. A missing or unreadable file means nothing was taken out.
type claudeComponentState struct {
	mu      sync.Mutex
	loaded  bool
	removed []string
}

type claudeComponentFile struct {
	Removed []string `json:"removed"`
}

type claudeComponentView struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
}

type claudeComponentsView struct {
	Components []claudeComponentView `json:"components"`
}

func (s *Server) claudeComponentsPath() string {
	return filepath.Join(s.profile, "claude-components.json")
}

// removedLocked reads the file once; later changes go through set.
func (c *claudeComponentState) removedLocked(path string) []string {
	if !c.loaded {
		c.loaded = true
		var file claudeComponentFile
		if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &file) == nil {
			for _, name := range file.Removed {
				if slices.Contains(claudeComponentNames, name) && !slices.Contains(c.removed, name) {
					c.removed = append(c.removed, name)
				}
			}
		}
	}
	return c.removed
}

func (s *Server) claudeComponentRemoved(name string) bool {
	c := &s.claudeComponents
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Contains(c.removedLocked(s.claudeComponentsPath()), name)
}

func (s *Server) setClaudeComponent(name string, installed bool) error {
	c := &s.claudeComponents
	c.mu.Lock()
	defer c.mu.Unlock()
	removed := slices.Clone(c.removedLocked(s.claudeComponentsPath()))
	if installed == !slices.Contains(removed, name) {
		return nil
	}
	if installed {
		removed = slices.DeleteFunc(removed, func(item string) bool { return item == name })
	} else {
		removed = append(removed, name)
	}
	slices.Sort(removed)
	if removed == nil {
		removed = []string{}
	}
	if err := writePrivate(s.claudeComponentsPath(), claudeComponentFile{Removed: removed}); err != nil {
		return errors.New("设置未保存，请检查配置目录权限和磁盘空间")
	}
	c.removed = removed
	// The sidebar's Desktop list and the open pages follow these revisions.
	s.desktopStatus.invalidate()
	s.desktopCatalogRevision.Add(1)
	return nil
}

func (s *Server) claudeComponentsView() claudeComponentsView {
	view := claudeComponentsView{Components: make([]claudeComponentView, 0, len(claudeComponentNames))}
	for _, name := range claudeComponentNames {
		view.Components = append(view.Components, claudeComponentView{Name: name, Installed: !s.claudeComponentRemoved(name)})
	}
	return view
}

func (s *Server) listClaudeComponents(w http.ResponseWriter, _ *http.Request) {
	jsonReply(w, s.claudeComponentsView())
}

// changeClaudeComponent installs or removes one part. Removing Desktop is a
// job, because it deletes the application from the running environment; the
// other three changes only record the choice and answer with the new list.
func (s *Server) changeClaudeComponent(w http.ResponseWriter, r *http.Request) {
	name, action := r.PathValue("name"), r.PathValue("action")
	if !slices.Contains(claudeComponentNames, name) || action != "install" && action != "remove" {
		http.NotFound(w, r)
		return
	}
	var input struct{}
	if !readJSON(w, r, &input) {
		return
	}
	if name == claudeDesktopComponent && action == "remove" {
		if !s.vmRunning() {
			http.Error(w, "请先启动 Cage 环境", 409)
			return
		}
		s.launchRequest(w, r, "claude-desktop-remove", s.removeClaudeDesktopComponent)
		return
	}
	if err := s.setClaudeComponent(name, action == "install"); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, s.claudeComponentsView())
}

// removeClaudeDesktopComponent records the part as taken out only once the
// application is gone, so a refused or failed removal leaves it listed.
func (s *Server) removeClaudeDesktopComponent() error {
	if err := s.removeClaudeDesktop(); err != nil {
		return err
	}
	return s.setClaudeComponent(claudeDesktopComponent, false)
}

// selectWithoutClaudeAccounts answers selectClaudeAccount while account
// management is taken out. done is false when the request names an account:
// a conversation that belongs to one keeps resuming with it.
func (s *Server) selectWithoutClaudeAccounts(requestedID string, login bool) (selection claudeSelection, done bool, err error) {
	if !s.claudeComponentRemoved(claudeAccountsComponent) {
		return selection, false, nil
	}
	if login {
		return selection, true, errors.New(claudeAccountsRemovedMessage)
	}
	return selection, requestedID == "" || requestedID == "auto", nil
}

// removedClaudePanel is the account list while account management is taken
// out: empty, and read without asking the environment anything.
func removedClaudePanel() claudePanel {
	return claudePanel{DetectionStatus: "offline", Accounts: []claudePanelAccount{}, Scheduling: (claudeScheduling{}).defaults()}
}
