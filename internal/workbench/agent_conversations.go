package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cliconversation"
	"github.com/Lee-xeo/Claude-Cage/internal/conversations"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// Every agent's conversations, for the phone. Claude's come from Cage's own
// records (mobile_cli_store.go); another agent's come from the plugin that
// declares where they are (contributes.conversations), whose adapter in
// the environment answers the conversations role's tools for one account's
// home at a time. Cage asks it for each home the agent has: the real home,
// and each enabled account's when an accounts plugin keeps several.

// conversationApp is one application whose conversations a running plugin
// reads.
type conversationApp struct {
	plugin  string
	app     hostbridge.ConversationsApp
	adapter *hostbridge.External
	issues  []agentProviderIssue
}

func (s *Server) conversationApp(app string) (conversationApp, bool) {
	for _, c := range s.conversationApps() {
		if c.app.App == app {
			return c, true
		}
	}
	return conversationApp{}, false
}

// conversationAccount is a home of the agent whose conversations are read:
// "default" is the real home.
type conversationAccount struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
}

// conversationAccounts are the homes of an application: the real home, and
// the enabled accounts an accounts plugin keeps for it.
func (s *Server) conversationAccounts(app string) []conversationAccount {
	homes := []conversationAccount{{ID: appDefaultID, Title: "默认账号"}}
	// An independent reader can still read enabled homes when the
	// account adapter is offline and the CLI uses the default home.
	if _, ok := s.pluginApp(app); !ok {
		return homes
	}
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(app)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return homes
	}
	return append(homes, list.enabledConversationAccounts()...)
}

func (list appAccountList) enabledConversationAccounts() []conversationAccount {
	var homes []conversationAccount
	for _, a := range list.Accounts {
		if !a.Enabled || a.isDefault() || a.ID == appDefaultID || a.ID == "" {
			continue
		}
		title := a.Label
		if title == "" {
			title = a.Name
		}
		if title == "" {
			title = a.Email
		}
		homes = append(homes, conversationAccount{ID: a.ID, Title: title})
	}
	return homes
}

// conversationCall calls one of the role's tools for an account's home.
func (s *Server) conversationCall(ctx context.Context, c conversationApp, tool, account string, extra map[string]any, out any) error {
	if c.adapter == nil {
		return errors.New("提供会话记录的插件没有在运行")
	}
	id := account
	if id == appDefaultID {
		id = ""
	}
	arguments, err := s.accountArgument(c.app.App, id)
	if err != nil {
		return err
	}
	maps.Copy(arguments, extra)
	raw, err := json.Marshal(arguments)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, err := c.adapter.CallForRole(ctx, tool, raw)
	if err != nil {
		return err
	}
	return decodeRoleResult(result, out)
}

// conversationSummary is one conversation in a list, as the phone gets it.
type conversationSummary struct {
	Pinned       bool    `json:"pinned,omitempty"`
	Agent        string  `json:"agent"`
	Account      string  `json:"account"`
	AccountTitle string  `json:"account_title,omitempty"`
	ID           string  `json:"id"`
	Source       string  `json:"source"`
	Kind         string  `json:"kind"`
	Also         string  `json:"also,omitempty"`
	Title        string  `json:"title"`
	Workspace    string  `json:"workspace"`
	UpdatedAt    float64 `json:"updated_at"`
	Running      bool    `json:"running,omitempty"`
}

// The adapter's answers.
type adapterSummary struct {
	ID        string  `json:"id"`
	Source    string  `json:"source"`
	Also      string  `json:"also"`
	Title     string  `json:"title"`
	Workspace string  `json:"workspace"`
	UpdatedAt float64 `json:"updated_at"`
	Running   bool    `json:"running"`
	Archived  bool    `json:"archived"`
}

type adapterTurn struct {
	Progress  string                         `json:"progress"`
	ID        string                         `json:"id"`
	Prompt    string                         `json:"prompt"`
	Text      string                         `json:"text"`
	Tools     []cliconversation.ToolActivity `json:"tools"`
	Status    string                         `json:"status"`
	Error     string                         `json:"error"`
	Approval  *mobileApproval                `json:"approval"`
	Truncated bool                           `json:"truncated"`
}

type adapterTranscript struct {
	Notice  string `json:"notice"`
	CanStop *bool  `json:"can_stop"`
	// ID is the conversation's; a send that started one names it here.
	ID        string        `json:"id"`
	Unchanged bool          `json:"unchanged"`
	Token     string        `json:"token"`
	Title     string        `json:"title"`
	Source    string        `json:"source"`
	Workspace string        `json:"workspace"`
	UpdatedAt float64       `json:"updated_at"`
	Running   bool          `json:"running"`
	Truncated bool          `json:"truncated"`
	Turns     []adapterTurn `json:"turns"`
}

// conversationID is an id an adapter may give a conversation.
var conversationID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
var conversationAccountID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// conversationListCache keeps each home's list for a few seconds: an open
// phone asks every few seconds, and the adapter reads files to answer.
type conversationListCache struct {
	mu      sync.Mutex
	entries map[string]conversationListEntry
}

type conversationListEntry struct {
	at   time.Time
	list []adapterSummary
}

var conversationLists = map[*Server]*conversationListCache{}
var conversationListsMu sync.Mutex

func (s *Server) conversationListCache() *conversationListCache {
	conversationListsMu.Lock()
	defer conversationListsMu.Unlock()
	cache := conversationLists[s]
	if cache == nil {
		cache = &conversationListCache{entries: map[string]conversationListEntry{}}
		conversationLists[s] = cache
	}
	return cache
}

const conversationListReuse = 5 * time.Second

func (s *Server) listConversations(ctx context.Context, c conversationApp, account string, folders []string) ([]adapterSummary, error) {
	key := c.plugin + "\n" + c.app.App + "\n" + account + "\n" + strings.Join(folders, "\n")
	cache := s.conversationListCache()
	cache.mu.Lock()
	if entry, ok := cache.entries[key]; ok && time.Since(entry.at) < conversationListReuse {
		cache.mu.Unlock()
		return entry.list, nil
	}
	cache.mu.Unlock()
	var answer struct {
		Conversations []adapterSummary `json:"conversations"`
	}
	if err := s.conversationCall(ctx, c, conversations.ToolList, account, map[string]any{"workspaces": folders}, &answer); err != nil {
		return nil, err
	}
	cache.mu.Lock()
	if len(cache.entries) > 64 {
		clear(cache.entries)
	}
	cache.entries[key] = conversationListEntry{at: time.Now(), list: answer.Conversations}
	cache.mu.Unlock()
	return answer.Conversations, nil
}

// sourceOf finds a declared source of the application.
func sourceOf(c conversationApp, id string) (hostbridge.ConversationSource, bool) {
	for _, source := range c.app.Sources {
		if source.ID == id {
			return source, true
		}
	}
	return hostbridge.ConversationSource{}, false
}

// mobileAgentSource is a source as the phone sees it.
type mobileAgentSource struct {
	Provider string                          `json:"provider,omitempty"`
	Actions  []hostbridge.ConversationAction `json:"actions,omitempty"`
	ID       string                          `json:"id"`
	Kind     string                          `json:"kind"`
	Title    string                          `json:"title"`
	Send     bool                            `json:"send,omitempty"`
	Terminal bool                            `json:"terminal,omitempty"`
	Desktop  bool                            `json:"desktop,omitempty"`
}

// mobileConversationAgent is an agent whose conversations the phone lists.
type mobileConversationAgent struct {
	HandoffTargets []conversationHandoffTarget `json:"handoff_targets,omitempty"`
	ID             string                      `json:"id"`
	Title          string                      `json:"title"`
	Builtin        bool                        `json:"builtin,omitempty"`
	Sources        []mobileAgentSource         `json:"sources"`
	Accounts       []conversationAccount       `json:"accounts,omitempty"`
	Problem        string                      `json:"problem,omitempty"`
}

func sourceTitle(source hostbridge.ConversationSource) string {
	if source.Title != "" {
		return source.Title
	}
	if source.Kind == conversations.KindDesktop {
		return "桌面版"
	}
	return "CLI"
}

// mobileConversationAgents lists Claude, whose conversations the phone
// reads from /api/mobile/cli/sessions, then every agent a plugin reads.
func (s *Server) mobileConversationAgents() []mobileConversationAgent {
	native := claudeAgentInfo()
	agents := []mobileConversationAgent{{ID: native.ID, Title: native.Title, Builtin: native.Builtin, Sources: []mobileAgentSource{
		{ID: conversations.KindCLI, Kind: conversations.KindCLI, Title: "CLI", Send: true, Terminal: true},
		{ID: conversations.KindDesktop, Kind: conversations.KindDesktop, Title: "桌面版", Terminal: true, Desktop: true},
	}}}
	for _, c := range s.conversationApps() {
		agent := mobileConversationAgent{ID: c.app.App, Title: c.app.App, Sources: []mobileAgentSource{}, Accounts: s.conversationAccounts(c.app.App)}
		canResume := false
		if p, ok := s.agentApp(c.app.App); ok {
			agent.Title = p.app.Title
			if c.adapter != nil {
				canResume = p.app.CLI != nil && p.problem == ""
				agent.HandoffTargets = s.conversationHandoffTargets(p)
			}
		}
		for _, source := range c.app.Sources {
			view := mobileAgentSource{ID: source.ID, Kind: source.Kind, Title: sourceTitle(source), Provider: c.plugin,
				Actions: offeredConversationActions(c, source)}
			if source.Continue != nil {
				view.Send, view.Terminal, view.Desktop = source.Continue.Send, canResume && source.Continue.ExactTerminal(), source.Continue.Desktop
			}
			agent.Sources = append(agent.Sources, view)
		}
		if c.adapter == nil {
			agent.Problem = "提供会话记录的插件没有在运行"
		}
		agents = append(agents, agent)
	}
	return agents
}

// GET /api/mobile/agents lists the agents whose conversations the phone
// shows, with their sources and homes, and the sources the user keeps out
// of the phone's project list ("agent:source").
func (s *Server) mobileConversationAgentsRoute(w http.ResponseWriter, r *http.Request) {
	if !s.mobileUnlocked(w, r) {
		return
	}
	jsonReply(w, map[string]any{"agents": s.mobileConversationAgents(), "management": true, "capabilities": mobileConversationCapabilities, "hidden": s.hiddenSources(), "cli": s.cliPreferences()})
}

// The sources kept out of the phone's project list are this computer's
// setting, so that every phone paired with it shows the same list.
var hiddenSource = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}:[a-z0-9][a-z0-9-]{0,39}$`)

func (s *Server) hiddenSourcesPath() string {
	return filepath.Join(s.profile, "mobile-hidden-sources.json")
}

func (s *Server) hiddenSources() []string {
	hidden := []string{}
	data, err := os.ReadFile(s.hiddenSourcesPath())
	if err != nil {
		return hidden
	}
	var saved struct {
		Hidden []string `json:"hidden"`
	}
	if json.Unmarshal(data, &saved) != nil {
		return hidden
	}
	for _, entry := range saved.Hidden {
		if hiddenSource.MatchString(entry) && !slices.Contains(hidden, entry) {
			hidden = append(hidden, entry)
		}
	}
	return hidden
}

// POST /api/mobile/agents/hidden replaces the sources kept out of the
// phone's project list.
func (s *Server) mobileHiddenSources(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Hidden []string `json:"hidden"`
	}
	if !readJSON(w, r, &input) || !s.mobileUnlocked(w, r) {
		return
	}
	if len(input.Hidden) > 64 {
		http.Error(w, "隐藏的来源太多", http.StatusBadRequest)
		return
	}
	hidden := []string{}
	for _, entry := range input.Hidden {
		if !hiddenSource.MatchString(entry) {
			http.Error(w, "来源名称无效", http.StatusBadRequest)
			return
		}
		if !slices.Contains(hidden, entry) {
			hidden = append(hidden, entry)
		}
	}
	if err := writePrivate(s.hiddenSourcesPath(), map[string]any{"hidden": hidden}); err != nil {
		http.Error(w, "设置未保存，请检查配置目录权限和磁盘空间", http.StatusInternalServerError)
		return
	}
	jsonReply(w, map[string]any{"hidden": hidden})
}

// projectFolders are the folders of the project whose workspace path is
// given, in the environment's terms.
func (s *Server) conversationFolders(workspace string) ([]string, bool) {
	groups, err := s.projectGroups()
	if err != nil {
		return nil, false
	}
	for _, group := range groups {
		if group.Workspace != workspace {
			continue
		}
		folders := group.Folders
		if len(folders) == 0 {
			folders = []string{group.Workspace}
		}
		var guest []string
		for _, folder := range folders {
			guest = append(guest, guestPath(folder))
		}
		return guest, true
	}
	return nil, false
}

// GET /api/mobile/conversations?workspace=<project> lists, for the project,
// every plugin-read agent's conversations of every home, newest first.
// Problems (a plugin not running, a home that cannot be read) come with
// the list instead of failing it.
func (s *Server) mobileConversations(w http.ResponseWriter, r *http.Request) {
	if !s.mobileUnlocked(w, r) {
		return
	}
	workspace := r.URL.Query().Get("workspace")
	folders, ok := s.conversationFolders(workspace)
	if !ok {
		http.Error(w, "项目未授权或已不可用", http.StatusForbidden)
		return
	}
	prefs, err := s.conversationPreferences()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	list := []conversationSummary{}
	problems := []map[string]string{}
	for _, c := range s.conversationApps() {
		if c.adapter == nil {
			problems = append(problems, map[string]string{"agent": c.app.App, "message": "提供会话记录的插件没有在运行"})
			continue
		}
		for _, account := range s.conversationAccounts(c.app.App) {
			found, err := s.listConversations(r.Context(), c, account.ID, folders)
			if err != nil {
				problems = append(problems, map[string]string{"agent": c.app.App, "account": account.ID, "message": "读取会话记录失败：" + err.Error()})
				continue
			}
			for _, item := range found {
				source, known := sourceOf(c, item.Source)
				if !known || item.Archived || !conversationID.MatchString(item.ID) {
					continue
				}
				pref := prefs[conversationPrefKey(c.app.App, account.ID, item.ID)]
				if pref.Archived {
					continue
				}
				if pref.Title != "" {
					item.Title = pref.Title
				}
				also := ""
				if _, ok := sourceOf(c, item.Also); ok && item.Also != item.Source {
					also = item.Also
				}
				list = append(list, conversationSummary{Pinned: pref.Pinned, Agent: c.app.App, Account: account.ID, AccountTitle: account.Title, ID: item.ID,
					Source: source.ID, Kind: source.Kind, Also: also, Title: mobileTrim(strings.TrimSpace(item.Title), 200), Workspace: workspace,
					UpdatedAt: item.UpdatedAt, Running: item.Running})
			}
		}
	}
	slices.SortStableFunc(list, func(a, b conversationSummary) int {
		switch {
		case a.Pinned && !b.Pinned:
			return -1
		case !a.Pinned && b.Pinned:
			return 1
		case a.UpdatedAt > b.UpdatedAt:
			return -1
		case a.UpdatedAt < b.UpdatedAt:
			return 1
		}
		return 0
	})
	jsonReply(w, map[string]any{"conversations": list, "problems": problems})
}

// conversationTarget resolves the agent, home and id of a conversation
// route.
func (s *Server) conversationTarget(w http.ResponseWriter, r *http.Request) (conversationApp, string, string, bool) {
	if !s.mobileUnlocked(w, r) {
		return conversationApp{}, "", "", false
	}
	agent, account, id := r.PathValue("agent"), r.PathValue("account"), r.PathValue("id")
	c, ok := s.conversationApp(agent)
	if !ok || !conversationAccountID.MatchString(account) || !conversationID.MatchString(id) ||
		!slices.ContainsFunc(s.conversationAccounts(agent), func(a conversationAccount) bool { return a.ID == account }) {
		http.Error(w, "没有这个会话，或它所在的账号已不可用", http.StatusNotFound)
		return conversationApp{}, "", "", false
	}
	return c, account, id, true
}

// mobileTranscript is a conversation as the phone's chat page reads it:
// the fields of a Claude session it uses.
type mobileTranscript struct {
	Notice           string       `json:"notice,omitempty"`
	CanStop          *bool        `json:"can_stop,omitempty"`
	Agent            string       `json:"agent"`
	Account          string       `json:"account"`
	ID               string       `json:"id"`
	Source           string       `json:"source"`
	Kind             string       `json:"kind"`
	Title            string       `json:"title"`
	Workspace        string       `json:"workspace"`
	UpdatedAt        float64      `json:"updated_at"`
	Running          bool         `json:"running"`
	Active           bool         `json:"active"`
	CanSend          bool         `json:"can_send"`
	HistoryTruncated bool         `json:"history_truncated,omitempty"`
	Token            string       `json:"token,omitempty"`
	Turns            []mobileTurn `json:"turns"`
}

var turnStatuses = []string{"completed", "running", "queued", "stopped", "failed", "interrupted"}

// transcriptView checks an adapter's transcript and bounds it as Claude's
// are bounded.
func transcriptView(c conversationApp, account, id string, t adapterTranscript) mobileTranscript {
	view := mobileTranscript{Notice: mobileTrim(t.Notice, 500), CanStop: t.CanStop,
		Agent: c.app.App, Account: account, ID: id, Source: t.Source, Title: mobileTrim(strings.TrimSpace(t.Title), 200),
		Workspace: t.Workspace, UpdatedAt: t.UpdatedAt, Running: t.Running, Token: mobileTrim(t.Token, 200), HistoryTruncated: t.Truncated, Turns: []mobileTurn{}}
	source, ok := sourceOf(c, t.Source)
	if !ok && len(c.app.Sources) > 0 {
		source = c.app.Sources[0]
	}
	view.Source, view.Kind = source.ID, source.Kind
	for i, turn := range t.Turns {
		status := turn.Status
		if !slices.Contains(turnStatuses, status) {
			status = "completed"
		}
		next := mobileTurn{Progress: mobileTrim(turn.Progress, mobilePromptLimit),
			ID: mobileTrim(turn.ID, 128), Prompt: mobileTrim(turn.Prompt, mobilePromptLimit), Text: mobileTrim(turn.Text, mobileReplyLimit),
			Status: status, Error: mobileTrim(turn.Error, 2000), Truncated: turn.Truncated || len(turn.Progress) > mobilePromptLimit || len(turn.Text) > mobileReplyLimit}
		if next.ID == "" {
			next.ID = "turn-" + strconv.Itoa(i)
		}
		for j, tool := range turn.Tools {
			if j >= 200 {
				break
			}
			tool.Name, tool.Detail = mobileTrim(tool.Name, 120), mobileTrim(tool.Detail, 2000)
			next.Tools = append(next.Tools, tool)
		}
		if turn.Approval != nil && i == len(t.Turns)-1 {
			next.Approval = turn.Approval
		}
		view.Turns = append(view.Turns, next)
	}
	// The whole history stays under what one answer may carry.
	for len(view.Turns) > 1 {
		data, _ := json.Marshal(view.Turns)
		if len(data) <= mobileHistoryLimit {
			break
		}
		view.Turns = view.Turns[1:]
		view.HistoryTruncated = true
	}
	if n := len(view.Turns); n > 0 {
		last := view.Turns[n-1].Status
		view.Active = last == "running" || last == "queued"
	}
	view.CanSend = source.Continue != nil && source.Continue.Send && !view.Running && view.Notice == ""
	return view
}

// GET /api/mobile/conversations/{agent}/{account}/{id}[?known=<token>]
// reads one conversation; 204 when it has not changed since token.
func (s *Server) mobileConversation(w http.ResponseWriter, r *http.Request) {
	c, account, id, ok := s.conversationTarget(w, r)
	if !ok {
		return
	}
	extra := map[string]any{"id": id}
	known := r.URL.Query().Get("known")
	if known != "" {
		extra["known"] = known
	}
	var t adapterTranscript
	if err := s.conversationCall(r.Context(), c, conversations.ToolRead, account, extra, &t); err != nil {
		http.Error(w, "读取会话失败："+err.Error(), http.StatusBadGateway)
		return
	}
	if t.Unchanged && known != "" && t.Token == known {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	view := transcriptView(c, account, id, t)
	if prefs, err := s.conversationPreferences(); err == nil {
		if title := prefs[conversationPrefKey(c.app.App, account, id)].Title; title != "" {
			view.Title = title
		}
	}
	jsonReply(w, view)
}

// POST /api/mobile/conversations/{agent}/{account}/{id}/{action}: send,
// stop or respond, for a source whose plugin continues conversations. The
// id "new" with send starts one in the body's workspace.
func (s *Server) mobileConversationAction(w http.ResponseWriter, r *http.Request) {
	switch r.PathValue("action") {
	case "action":
		s.runConversationAction(w, r)
		return
	case "metadata", "archive", "restore":
		s.manageConversation(w, r)
		return
	}
	var input struct {
		RequestID string `json:"request_id"`
		Text      string `json:"text"`
		Workspace string `json:"workspace"`
		Source    string `json:"source"`
		Approval  string `json:"approval_id"`
		Allow     bool   `json:"allow"`
	}
	if !readJSON(w, r, &input, 72<<10) {
		return
	}
	c, account, id, ok := s.conversationTarget(w, r)
	if !ok {
		return
	}
	tools := map[string]string{"send": conversations.ToolSend, "stop": conversations.ToolStop, "respond": conversations.ToolRespond}
	tool, known := tools[r.PathValue("action")]
	sendable := slices.ContainsFunc(c.app.Sources, func(source hostbridge.ConversationSource) bool {
		return source.Continue != nil && source.Continue.Send
	})
	if !known || !sendable {
		http.Error(w, "这个 Agent 不支持直接继续对话", http.StatusConflict)
		return
	}
	extra := map[string]any{"id": id, "request_id": input.RequestID}
	switch tool {
	case conversations.ToolSend:
		if strings.TrimSpace(input.Text) == "" || len(input.Text) > mobilePromptLimit || !mobileID(input.RequestID) {
			http.Error(w, "需要有效的发送编号和 32 KiB 以内的消息", http.StatusBadRequest)
			return
		}
		extra["text"] = input.Text
		if id == "new" {
			source, ok := sourceOf(c, input.Source)
			if !ok || source.Continue == nil || !source.Continue.Send {
				http.Error(w, "请选择可新建对话的来源", http.StatusBadRequest)
				return
			}
			if (source.Kind == conversations.KindCLI && s.cliDisabled(c.app.App)) ||
				(strings.HasPrefix(r.URL.Path, "/api/mobile/") && slices.Contains(s.hiddenSources(), c.app.App+":"+source.ID)) {
				http.Error(w, "该会话来源已停用，请选择其他来源", http.StatusConflict)
				return
			}
			folders, ok := s.conversationFolders(input.Workspace)
			if !ok {
				http.Error(w, "项目未授权或已不可用", http.StatusForbidden)
				return
			}
			extra["id"], extra["workspace"], extra["source"] = "", folders[0], input.Source
		}
	case conversations.ToolRespond:
		if !conversationID.MatchString(input.Approval) {
			http.Error(w, "审批编号无效", http.StatusBadRequest)
			return
		}
		extra["approval"], extra["allow"] = input.Approval, input.Allow
	}
	var t adapterTranscript
	if err := s.conversationCall(r.Context(), c, tool, account, extra, &t); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	cache := s.conversationListCache()
	cache.mu.Lock()
	clear(cache.entries)
	cache.mu.Unlock()
	answered := id
	if id == "new" {
		if !conversationID.MatchString(t.ID) {
			http.Error(w, "插件没有说明新对话的编号", http.StatusBadGateway)
			return
		}
		answered = t.ID
	}
	jsonReply(w, transcriptView(c, account, answered, t))
}

// POST /api/mobile/conversations/{agent}/{account}/{id}/terminal opens the
// agent's terminal program on the conversation, as the account it belongs
// to, in the project: the arguments are those its source declares to
// resume one ({id} the conversation). The phone then shows the terminal.
func (s *Server) mobileConversationTerminal(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Workspace string `json:"workspace"`
		Source    string `json:"source"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	c, account, id, ok := s.conversationTarget(w, r)
	if !ok {
		return
	}
	source, known := sourceOf(c, input.Source)
	if !known || !source.Continue.ExactTerminal() {
		http.Error(w, "这类对话不能在终端里继续", http.StatusConflict)
		return
	}
	p, ok := s.agentApp(c.app.App)
	if !ok || p.app.CLI == nil {
		http.Error(w, "这个 Agent 没有终端程序", http.StatusConflict)
		return
	}
	workspace, err := s.projectWorkspace(input.Workspace)
	if err != nil {
		http.Error(w, "项目未授权或已不可用", http.StatusForbidden)
		return
	}
	if err := s.checkConversationActionTarget(r.Context(), c, account, source.ID, input.Workspace, id); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if !s.mobileUnlocked(w, r) {
		return
	}
	args := slices.Clone(source.Continue.Terminal)
	args[slices.Index(args, "{id}")] = id
	session, err := s.startAgentTerminal(r.Context(), p, agentLaunch{account: account, workspace: workspace, args: args,
		conversation: agentTerminalConversation{ID: id, Source: source.ID}})
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	jsonReply(w, session.summary())
}

func (s *Server) mobileConversationRoutes(mux routeRegistrar) {
	// Like /api/cli/sessions, desktop requests follow the selected host.
	// Reuse the same unlock, account and workspace checks, but keep the
	// paired phone's hidden sources out of the desktop catalog.
	mux.HandleFunc("GET /api/conversation-agents", func(w http.ResponseWriter, r *http.Request) {
		if s.mobileUnlocked(w, r) {
			jsonReply(w, map[string]any{"agents": s.mobileConversationAgents(), "management": true})
		}
	})
	mux.HandleFunc("GET /api/conversations", s.mobileConversations)
	mux.HandleFunc("GET /api/conversations/{agent}/{account}/{id}", s.mobileConversation)
	mux.HandleFunc("POST /api/conversations/{agent}/{account}/{id}/terminal", s.mobileConversationTerminal)
	mux.HandleFunc("POST /api/conversations/{agent}/{account}/{id}/{action}", s.mobileConversationAction)

	mux.HandleFunc("POST /api/mobile/conversations/{agent}/{account}/{id}/handoff", mobileConversationRoute(s.mobileConversationHandoff))
	mux.HandleFunc("POST /api/mobile/conversations/{agent}/{account}/{id}/terminal", mobileConversationRoute(s.mobileConversationTerminal))
	mux.HandleFunc("GET /api/mobile/agents", s.mobileConversationAgentsRoute)
	mux.HandleFunc("POST /api/mobile/agents/hidden", s.mobileHiddenSources)
	mux.HandleFunc("GET /api/mobile/conversations", s.mobileConversations)
	mux.HandleFunc("GET /api/mobile/conversations/{agent}/{account}/{id}", mobileConversationRoute(s.mobileConversation))
	mux.HandleFunc("POST /api/mobile/conversations/{agent}/{account}/{id}/{action}", mobileConversationRoute(s.mobileConversationAction))
}
