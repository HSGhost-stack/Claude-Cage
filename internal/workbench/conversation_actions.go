package workbench

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/conversations"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// Never show a newly installed declaration against an old running adapter.
func offeredConversationActions(c conversationApp, source hostbridge.ConversationSource) []hostbridge.ConversationAction {
	if len(source.Actions) == 0 || c.adapter == nil || !c.adapter.OffersRoleTool(conversations.ToolAction) {
		return nil
	}
	for _, app := range c.adapter.Manifest.Conversations() {
		if app.App == c.app.App {
			for _, active := range app.Sources {
				if active.ID == source.ID && active.Kind == source.Kind && slices.Equal(active.Actions, source.Actions) {
					return source.Actions
				}
			}
		}
	}
	return nil
}

func (s *Server) checkConversationActionTarget(ctx context.Context, c conversationApp, account, source, workspace, id string) error {
	item, err := s.selectedConversationFrom(ctx, c, account, source, workspace, id)
	if err != nil {
		return err
	}
	if item.Running {
		return errors.New("会话正在运行，请结束当前回复后重试")
	}
	prefs, err := s.conversationPreferences()
	if err != nil {
		return err
	}
	if prefs[conversationPrefKey(c.app.App, account, id)].Archived {
		return errors.New("请先恢复已归档的会话")
	}
	return nil
}

type conversationActionRequest struct {
	Workspace string                        `json:"workspace"`
	Source    string                        `json:"source"`
	Provider  string                        `json:"provider"`
	Action    hostbridge.ConversationAction `json:"action"`
	Confirm   bool                          `json:"confirmed"`
	Input     string                        `json:"input,omitempty"`
	RequestID string                        `json:"request_id"`
}

// POST .../conversations/{agent}/{account}/{id}/action. Only the confirmed
// source declaration may be dispatched. The tool name and project grants
// are server-owned, never supplied by the workbench UI.
func (s *Server) runConversationAction(w http.ResponseWriter, r *http.Request) {
	var input conversationActionRequest
	if !readJSON(w, r, &input, 16<<10) {
		return
	}
	c, account, id, ok := s.conversationTarget(w, r)
	if !ok {
		return
	}
	if !input.Confirm || !mobileID(input.RequestID) || id == "new" || input.Workspace == "" {
		http.Error(w, "请确认当前会话操作并提供有效的请求编号", http.StatusBadRequest)
		return
	}
	source, known := sourceOf(c, input.Source)
	if !known || input.Provider != c.plugin || !slices.Contains(offeredConversationActions(c, source), input.Action) {
		http.Error(w, "插件或会话操作已变化，请刷新后重试", http.StatusConflict)
		return
	}
	input.Input = strings.TrimSpace(input.Input)
	if (input.Action.Input == "") != (input.Input == "") || utf8.RuneCountInString(input.Input) > 256 || strings.ContainsAny(input.Input, "\x00\r\n") {
		http.Error(w, "请按提示输入 1 至 256 个字符", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if epoch, ok := ctx.Value(accountEpochKey{}).(context.Context); ok {
		stop := context.AfterFunc(epoch, cancel)
		defer stop()
	}
	if err := s.checkConversationActionTarget(ctx, c, account, source.ID, input.Workspace, id); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	folders, ok := s.conversationFolders(input.Workspace)
	if !ok {
		http.Error(w, "项目未授权或已不可用", http.StatusForbidden)
		return
	}
	if !s.mobileUnlocked(w, r) {
		return
	}
	args := map[string]any{"id": id, "source": source.ID, "action": input.Action.ID, "request_id": input.RequestID, "workspaces": folders}
	if input.Input != "" {
		args["input"] = input.Input
	}
	var result struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	if err := s.conversationCall(ctx, c, conversations.ToolAction, account, args, &result); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if !result.OK {
		http.Error(w, "插件未确认会话操作成功，请核对结果", http.StatusBadGateway)
		return
	}
	cache := s.conversationListCache()
	cache.mu.Lock()
	clear(cache.entries)
	cache.mu.Unlock()
	jsonReply(w, map[string]any{"ok": true, "message": mobileTrim(strings.TrimSpace(result.Message), 500)})
}
