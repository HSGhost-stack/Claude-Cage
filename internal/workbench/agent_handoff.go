package workbench

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// Moving a conversation of an agent besides Claude to another account.
// Claude's own program moves Claude's (the transcript is copied between
// its configuration folders); another application's is moved by its
// accounts plugin, which declares the handoff extension and knows where
// that application keeps a conversation.
//
// It takes two role calls. account_handoff_prepare, for the account the
// conversation is in, names the conversation to move: the latest of the
// project folder when one is given. account_handoff_apply, for the account
// it goes to, copies it there and answers how the terminal program
// continues it. The first reads; only the second writes, and only into
// the home of the account it is called for.

// agentHandoff is a conversation moved to another account.
type agentHandoff struct {
	Conversation string `json:"conversation"`
	Title        string `json:"title,omitempty"`
	// Resume are the terminal program's arguments that continue it in the
	// account it went to; none when the application just lists it.
	Resume []string `json:"resume,omitempty"`
}

// handoffSupported reports whether the application's plugin can move a
// conversation.
func handoffSupported(p pluginApp) bool {
	return !p.accountless && slices.Contains(p.app.Extensions, accounts.ExtensionHandoff)
}

// plainHandoffText holds a word the plugin answered to what may be shown
// and passed on: short, one line, no control characters.
func plainHandoffText(v string, limit int) bool {
	return len(v) <= limit && !strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// checkHandoffResume holds the arguments a plugin answered to the bounds
// of the ones a manifest may declare (AccountCLI.Resume).
func checkHandoffResume(args []string) error {
	if len(args) > 8 {
		return errors.New("账号插件返回的续聊参数过多")
	}
	for _, arg := range args {
		if arg == "" || !plainHandoffText(arg, 200) {
			return errors.New("账号插件返回的续聊参数无效")
		}
	}
	return nil
}

// handoffConversation moves the latest conversation of from, in the
// project folder when workspace (its path in the environment) is given,
// to the account to.
func (s *Server) handoffConversation(ctx context.Context, p pluginApp, from, to appAccountRecord, workspace string) (agentHandoff, error) {
	if !handoffSupported(p) {
		return agentHandoff{}, errors.New(p.app.Title + " 不支持把对话交接到另一个账号")
	}
	if p.problem != "" {
		return agentHandoff{}, errors.New(p.problem)
	}
	if from.ID == to.ID || from.roleAccount() == to.roleAccount() {
		return agentHandoff{}, errors.New("请选择另一个账号")
	}
	call := s.callAccountRoleWith
	var prepared struct {
		Conversation string `json:"conversation"`
		Title        string `json:"title"`
	}
	if err := call(ctx, p, accounts.ToolHandoffPrepare, from.roleAccount(), map[string]any{"workspace": workspace}, &prepared); err != nil {
		return agentHandoff{}, err
	}
	if prepared.Conversation == "" {
		return agentHandoff{}, errors.New("这个账号在此项目下没有可交接的对话")
	}
	if !plainHandoffText(prepared.Conversation, 200) {
		return agentHandoff{}, errors.New("账号插件返回的对话标识无效")
	}
	if !plainHandoffText(prepared.Title, 200) {
		prepared.Title = ""
	}
	source, err := s.accountArgument(p.app.App, from.roleAccount())
	if err != nil {
		return agentHandoff{}, err
	}
	var applied struct {
		Resume []string `json:"resume"`
	}
	if err := call(ctx, p, accounts.ToolHandoffApply, to.roleAccount(),
		map[string]any{"source": source["account"], "conversation": prepared.Conversation, "workspace": workspace}, &applied); err != nil {
		return agentHandoff{}, err
	}
	if err := checkHandoffResume(applied.Resume); err != nil {
		return agentHandoff{}, err
	}
	return agentHandoff{Conversation: prepared.Conversation, Title: prepared.Title, Resume: applied.Resume}, nil
}

// handoffAccounts resolves the two accounts of a handoff request: source
// is an account's ID or the default window's sign-in, target an account.
func (s *Server) handoffAccounts(p pluginApp, source, target string) (from, to appAccountRecord, err error) {
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return from, to, err
	}
	find := func(id string) (appAccountRecord, bool) {
		if id == appDefaultID || id == "" {
			if joined := list.defaultAccount(); joined != nil {
				return *joined, true
			}
			return defaultAppRecord(), id == appDefaultID
		}
		if a := list.find(id); a != nil {
			return *a, true
		}
		return appAccountRecord{}, false
	}
	from, ok := find(source)
	if !ok {
		return from, to, errors.New("账号不存在，请刷新后重试")
	}
	to, ok = find(target)
	if !ok || target == "" {
		return from, to, errors.New("请选择要接续的账号")
	}
	if !to.Enabled || to.Status != "ready" {
		return from, to, errors.New("接续的账号需要已启用并已登录")
	}
	return from, to, nil
}

// handoffAppAccount serves the handoff action of the accounts route: it
// moves the conversation, then opens the account it went to where the
// user can continue it: a terminal that resumes it when the application
// has a terminal program, else that account's window.
func (s *Server) handoffAppAccount(ctx context.Context, p pluginApp, source, target, workspace string) (any, error) {
	from, to, err := s.handoffAccounts(p, source, target)
	if err != nil {
		return nil, err
	}
	folder := ""
	if p.app.CLI != nil && workspace != "" {
		// The plugin gets the folder as the environment names it.
		connected, err := s.connectProject(workspace, false)
		if err != nil {
			return nil, err
		}
		if connected != "" {
			folder = guestPath(connected)
		}
	}
	moved, err := s.handoffConversation(ctx, p, from, to, folder)
	if err != nil {
		return nil, err
	}
	s.noteAppSwitch(p.app.App, from.ID, to.ID, "manual")
	if p.app.CLI != nil {
		// A plugin that names no arguments leaves it to the program's own
		// "continue the last conversation", which now finds the one moved
		// in.
		session, err := s.startAgentTerminal(ctx, p, agentLaunch{account: to.ID, workspace: workspace,
			resume: len(moved.Resume) == 0 && len(p.app.CLI.Resume) > 0, args: moved.Resume})
		if err != nil {
			return nil, err
		}
		return session.summary(), nil
	}
	if p.desktop == nil {
		return map[string]any{"ok": true, "conversation": moved.Conversation}, nil
	}
	desktop, err := s.appAccountDesktopTarget(p, to.ID)
	if err != nil {
		return nil, err
	}
	reply, _, err := s.desktopAppOps.start(s, desktop, "start", func(ctx context.Context) error {
		return s.runDesktopAppSession(ctx, desktop, "start")
	})
	return reply, err
}

// noteAppSwitch records the last move of an application's work, for the
// accounts panel.
func (s *Server) noteAppSwitch(app, from, to, reason string) {
	_ = s.changeAppAccounts(app, func(l *appAccountList) error {
		l.LastSwitch = &appAccountSwitch{From: from, To: to, At: time.Now().Unix(), Reason: reason}
		return nil
	})
}

// handoffOnSwitch moves the conversation along when the monitor moves an
// application's work on to another account. A handoff that fails is only
// noted: the account still switches, as it did before the plugin offered
// the extension.
func (s *Server) handoffOnSwitch(ctx context.Context, p pluginApp, from, to appAccountRecord) {
	if !handoffSupported(p) {
		return
	}
	if _, err := s.handoffConversation(ctx, p, from, to, ""); err != nil {
		diagnostics.Log("warn", "app-accounts", p.app.App+" handoff: "+err.Error())
	}
}
