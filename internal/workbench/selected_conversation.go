package workbench

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/Lee-xeo/Claude-Cage/internal/conversations"
)

// selectedConversation resolves the same identity as a project history row.
// Re-read the source without the polling cache before a user action: the
// conversation may have started running or been archived since the last poll.
func (s *Server) selectedConversation(ctx context.Context, agent, account, source, workspace, id string) (adapterSummary, error) {
	c, ok := s.conversationApp(agent)
	if !ok {
		return adapterSummary{}, errors.New("会话或账号已不可用，请刷新后重试")
	}
	return s.selectedConversationFrom(ctx, c, account, source, workspace, id)
}

// Use the same provider for both the fresh lookup and the requested action.
func (s *Server) selectedConversationFrom(ctx context.Context, c conversationApp, account, source, workspace, id string) (adapterSummary, error) {
	unavailable := errors.New("会话或账号已不可用，请刷新后重试")
	if workspace == "" || id == "new" || !conversationAccountID.MatchString(account) || !conversationID.MatchString(id) ||
		!slices.ContainsFunc(s.conversationAccounts(c.app.App), func(a conversationAccount) bool { return a.ID == account }) {
		return adapterSummary{}, unavailable
	}
	if _, known := sourceOf(c, source); !known {
		return adapterSummary{}, unavailable
	}
	folders, ok := s.conversationFolders(workspace)
	if !ok {
		return adapterSummary{}, errors.New("项目未授权或已不可用")
	}
	var found struct {
		Conversations []adapterSummary `json:"conversations"`
	}
	if err := s.conversationCall(ctx, c, conversations.ToolList, account, map[string]any{"workspaces": folders}, &found); err != nil {
		return adapterSummary{}, err
	}
	for _, item := range found.Conversations {
		if item.ID == id && item.Source == source && !item.Archived {
			return item, nil
		}
	}
	return adapterSummary{}, unavailable
}

// An older adapter can move only the latest conversation. It cannot opt
// in accidentally by ignoring the new argument and returning a recent ID.
func handoffByIDSupported(p pluginApp) bool {
	return p.problem == "" && p.app.CLI != nil && handoffSupported(p) && p.adapter != nil &&
		p.adapter.OffersRoleStringArgument(accounts.ToolHandoffPrepare, "conversation")
}

func (s *Server) handoffAppAccountByID(ctx context.Context, p pluginApp, input appAccountInput) (map[string]any, error) {
	if !handoffByIDSupported(p) || s.cliDisabled(p.app.App) {
		return nil, errors.New("当前 Agent 无法在其他账号的终端中继续指定会话")
	}
	// Cancel pending calls if the account is locked during the copy.
	epoch, _ := ctx.Value(accountEpochKey{}).(context.Context)
	if epoch == nil {
		return nil, errMobileLocked
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(epoch, cancel)
	defer stop()
	from, to, err := s.handoffAccounts(p, input.ID, input.Target)
	if err != nil {
		return nil, err
	}
	// An unmanaged home can be the source. As a target it must have
	// joined the account list and be known to be signed in.
	if to.ID == appDefaultID {
		return nil, errors.New("请选择已登录的目标账号")
	}
	item, err := s.selectedConversation(ctx, p.app.App, input.ID, input.Source, input.Workspace, input.Conversation)
	if err != nil {
		return nil, err
	}
	if item.Running {
		return nil, errors.New("会话正在运行，请结束当前回复后重试")
	}
	prefs, err := s.conversationPreferences()
	if err != nil {
		return nil, err
	}
	target := to.ID
	if to.isDefault() {
		target = appDefaultID
	}
	if prefs[conversationPrefKey(p.app.App, input.ID, item.ID)].Archived ||
		prefs[conversationPrefKey(p.app.App, target, item.ID)].Archived {
		return nil, errors.New("请先恢复已归档的会话")
	}
	workspace, err := s.projectWorkspace(input.Workspace)
	if err != nil {
		return nil, err
	}
	folder := item.Workspace
	if folder == "" {
		folder = guestPath(workspace)
	}
	moved, err := s.moveConversation(ctx, p, from, to, folder, item.ID)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	session, err := s.startAgentTerminal(ctx, p, agentLaunch{account: to.ID, workspace: workspace, args: moved.Resume,
		conversation: agentTerminalConversation{ID: moved.Conversation, Source: item.Source}})
	if err != nil {
		return nil, err
	}
	s.noteAppSwitch(p.app.App, from.ID, to.ID, "manual")
	return session.summary(), nil
}

// The phone receives only the terminal ID. It can already attach to
// this terminal via /mobile/cli/terminals, subject to the project grant.
func (s *Server) mobileConversationHandoff(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Workspace string `json:"workspace"`
		Source    string `json:"source"`
		Target    string `json:"target"`
		Confirm   bool   `json:"confirm"`
	}
	if !readJSON(w, r, &input) || !s.mobileUnlocked(w, r) {
		return
	}
	if !input.Confirm || input.Target == "" || input.Source == "" || input.Workspace == "" {
		http.Error(w, "请确认本次账号接续并提供当前会话标识", 400)
		return
	}
	agent := r.PathValue("agent")
	p, ok := s.pluginApp(agent)
	if !ok || s.phoneTerminalHidden(agent) {
		http.Error(w, "当前 Agent 无法在其他账号的终端中继续指定会话", 409)
		return
	}
	result, err := s.handoffAppAccountByID(r.Context(), p, appAccountInput{App: agent, ID: r.PathValue("account"), Conversation: r.PathValue("id"), Workspace: input.Workspace, Source: input.Source, Target: input.Target})
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"id": result["id"]})
}

type conversationHandoffTarget struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Source string `json:"source,omitempty"`
}

func (s *Server) conversationHandoffTargets(p pluginApp) []conversationHandoffTarget {
	if !handoffByIDSupported(p) || s.cliDisabled(p.app.App) {
		return nil
	}
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return nil
	}
	var targets []conversationHandoffTarget
	for _, a := range list.Accounts {
		if !a.Enabled || a.Status != "ready" {
			continue
		}
		title := a.Label
		if title == "" {
			title = a.Name
		}
		if title == "" {
			title = a.Email
		}
		target := conversationHandoffTarget{ID: a.ID, Title: title}
		if a.isDefault() {
			target.Source = appDefaultID
		}
		targets = append(targets, target)
	}
	return targets
}
