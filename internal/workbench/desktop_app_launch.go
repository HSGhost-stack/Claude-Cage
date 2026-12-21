package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	desktopAppLaunchVersion  = 1
	maxDesktopLaunchArgs     = 16
	maxDesktopLaunchArgBytes = 512
)

var errDesktopAppLaunchNewer = errors.New("桌面应用启动参数文件来自更新版本的 Cage，已保留原样，未作修改。请升级 Cage 后再更改")

type desktopAppLaunchEntry struct {
	Args []string `json:"args,omitempty"`
}

type desktopAppLaunchStore struct {
	Version int                              `json:"version"`
	Apps    map[string]desktopAppLaunchEntry `json:"apps,omitempty"`
	newer   bool
}

func isLoopbackDebugAddress(addr string) bool {
	cleaned := strings.TrimSpace(strings.ToLower(addr))
	cleaned = strings.TrimPrefix(cleaned, "[")
	cleaned = strings.TrimSuffix(cleaned, "]")
	return cleaned == "127.0.0.1" || cleaned == "::1" || cleaned == "localhost"
}

// validateDesktopLaunchArgs checks user-provided arguments appended to a
// plugin desktop application's argv without passing through a shell.
func validateDesktopLaunchArgs(args []string) ([]string, error) {
	if len(args) > maxDesktopLaunchArgs {
		return nil, errors.New("启动参数最多 16 项")
	}
	if len(args) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(args))
	expectDebugAddr := false
	for _, arg := range args {
		if arg == "" {
			return nil, errors.New("启动参数不能为空")
		}
		if len(arg) > maxDesktopLaunchArgBytes {
			return nil, errors.New("单条启动参数过长")
		}
		if strings.ContainsAny(arg, "\x00\r\n") {
			return nil, errors.New("启动参数不能包含控制字符或换行")
		}
		lower := strings.ToLower(arg)
		if expectDebugAddr {
			if !isLoopbackDebugAddress(arg) {
				return nil, errors.New("出于安全限制，调试地址仅允许本机回环（127.0.0.1 / localhost）")
			}
			expectDebugAddr = false
		} else if lower == "--remote-debugging-address" {
			expectDebugAddr = true
		} else if addr, ok := strings.CutPrefix(lower, "--remote-debugging-address="); ok {
			if !isLoopbackDebugAddress(addr) {
				return nil, errors.New("出于安全限制，调试地址仅允许本机回环（127.0.0.1 / localhost）")
			}
		}
		out = append(out, arg)
	}
	if expectDebugAddr {
		return nil, errors.New("出于安全限制，调试地址仅允许本机回环（127.0.0.1 / localhost）")
	}
	return out, nil
}

func (s *Server) desktopAppLaunchPath() string {
	return filepath.Join(s.profile, "desktop-app-launch.json")
}

// loadDesktopAppLaunchLocked reads desktop-app-launch.json. Caller holds desktopAppLaunchMu.
func (s *Server) loadDesktopAppLaunchLocked() (desktopAppLaunchStore, error) {
	data, err := os.ReadFile(s.desktopAppLaunchPath())
	if errors.Is(err, os.ErrNotExist) {
		return desktopAppLaunchStore{Version: desktopAppLaunchVersion, Apps: map[string]desktopAppLaunchEntry{}}, nil
	}
	if err != nil {
		return desktopAppLaunchStore{}, fmt.Errorf("读取桌面应用启动参数失败：%w", err)
	}
	var store desktopAppLaunchStore
	if err := json.Unmarshal(data, &store); err != nil || store.Version < 1 {
		return desktopAppLaunchStore{}, errors.New("桌面应用启动参数文件无法识别，已保留原样，未作修改")
	}
	store.newer = store.Version > desktopAppLaunchVersion
	if store.Apps == nil {
		store.Apps = map[string]desktopAppLaunchEntry{}
	}
	return store, nil
}

// desktopAppLaunchArgs returns the configured user arguments for a desktop app
// key ("<plugin>/<app>"). Corrupt or unreadable files fall back to empty so an
// app can still open.
func (s *Server) desktopAppLaunchArgs(key string) []string {
	if s.profile == "" || key == "" {
		return nil
	}
	s.desktopAppLaunchMu.Lock()
	defer s.desktopAppLaunchMu.Unlock()
	store, err := s.loadDesktopAppLaunchLocked()
	if err != nil {
		return nil
	}
	entry, ok := store.Apps[key]
	if !ok || len(entry.Args) == 0 {
		return nil
	}
	cleaned, err := validateDesktopLaunchArgs(entry.Args)
	if err != nil {
		return nil
	}
	return slices.Clone(cleaned)
}

func (s *Server) setDesktopAppLaunchArgs(key string, args []string) ([]string, error) {
	cleaned, err := validateDesktopLaunchArgs(args)
	if err != nil {
		return nil, err
	}
	s.desktopAppLaunchMu.Lock()
	defer s.desktopAppLaunchMu.Unlock()
	store, err := s.loadDesktopAppLaunchLocked()
	if err != nil {
		return nil, err
	}
	if store.newer {
		return nil, errDesktopAppLaunchNewer
	}
	if len(cleaned) == 0 {
		delete(store.Apps, key)
	} else {
		store.Apps[key] = desktopAppLaunchEntry{Args: slices.Clone(cleaned)}
	}
	store.Version = desktopAppLaunchVersion
	if err := writePrivate(s.desktopAppLaunchPath(), store); err != nil {
		return nil, fmt.Errorf("桌面应用启动参数未保存，请检查配置目录权限和磁盘空间：%w", err)
	}
	return slices.Clone(cleaned), nil
}

// effectiveDesktopAppArgs combines manifest args (account instance), app-level
// user args (default and account instances), and per-account user args.
func (s *Server) effectiveDesktopAppArgs(t desktopAppTarget) []string {
	var out []string
	if t.account != nil && len(t.account.args) > 0 {
		out = append(out, t.account.args...)
	}
	if appArgs := s.desktopAppLaunchArgs(desktopAppTargetKey(t)); len(appArgs) > 0 {
		out = append(out, appArgs...)
	}
	if t.account != nil {
		out = append(out, t.account.userArgs...)
	} else {
		// Direct desktop opens and the joined default account share one
		// physical window. Never apply its flags to a preferred account.
		for _, p := range s.pluginApps() {
			if p.desktop == nil || desktopAppTargetKey(*p.desktop) != desktopAppTargetKey(t) {
				continue
			}
			s.appAccounts.mu.Lock()
			list, err := s.loadAppAccounts(p.app.App)
			s.appAccounts.mu.Unlock()
			if err == nil {
				args, _ := validateDesktopLaunchArgs(list.DefaultLaunchArgs)
				out = append(out, args...)
			}
			break
		}
	}
	return out
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func (s *Server) handleDesktopAppLaunchArgs(w http.ResponseWriter, r *http.Request, target desktopAppTarget) {
	key := desktopAppTargetKey(target)
	if r.Method == http.MethodGet {
		jsonReply(w, map[string]any{"args": nonNilStrings(s.desktopAppLaunchArgs(key))})
		return
	}
	var input struct {
		Args []string `json:"args"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	saved, err := s.setDesktopAppLaunchArgs(key, input.Args)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "args": nonNilStrings(saved)})
}
