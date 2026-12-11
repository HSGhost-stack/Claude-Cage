package workbench

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"time"
)

// Removing Claude Desktop is this fork's addition: upstream installs,
// updates, opens and closes it. The script mirrors what removing a plugin's
// desktop application does (linux-app-remove.sh).
//
//go:embed claude-desktop-remove.sh
var claudeDesktopRemove string

// Said before anything is removed, and again by the script itself, which
// looks at every window when it runs.
const claudeDesktopRemoveWhileOpen = "请先保存工作并关闭所有 Claude Desktop 窗口，再卸载。"

// removeClaudeDesktop removes the application's files from the environment.
// Nothing is closed for the user: an open window may hold unsaved work, so a
// running Desktop, the default one or an account's, refuses the removal.
func (s *Server) removeClaudeDesktop() error {
	ctx := s.operationContext()
	s.setMessage("正在卸载 Claude Desktop…")
	defer func() { s.desktopStatus.invalidate(); s.desktopCatalogRevision.Add(1) }()
	if s.claudeDesktopHooks != nil && s.claudeDesktopHooks.maintenance != nil {
		return s.claudeDesktopHooks.maintenance(ctx, claudeDesktopRemove)
	}
	// A plain refusal reads better than a failed script. A state that
	// cannot be read is left to the script's own check.
	checkCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	out, err := s.guestQuick(checkCtx, claudeDesktopSnapshot)
	cancel()
	var state claudeDesktopState
	if err == nil && json.Unmarshal(out, &state) == nil && (state.Running || state.AnyRunning) {
		return errors.New(claudeDesktopRemoveWhileOpen)
	}
	return s.runDesktopScript(claudeDesktopRemove, 5*time.Minute)
}
