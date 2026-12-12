package workbench

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"
)

// The terminals of declared agents, for a paired phone. A phone reaches
// Claude's conversations as structured records; another agent has only its
// terminal program, so the phone gets that terminal itself: the list, a
// new one for a chosen agent, its output and its keys.
//
// The device link carries requests and answers only, no stream (see
// internal/mobilelink/operations.go, which also lists these routes), so
// output is read in pieces: each answer says where it ends, and the next
// request waits there until something more was written.

const (
	// mobileTerminalChunk is the most output one answer carries, well
	// under the link's limit once encoded.
	mobileTerminalChunk = 256 << 10
	// mobileTerminalWait is how long a request waits for new output, under
	// the link's own time limit for one request.
	mobileTerminalWait = 20 * time.Second
	// mobileTerminalInput bounds one piece of typed or pasted input.
	mobileTerminalInput = 32 << 10
)

var mobileTerminalID = regexp.MustCompile(`^[0-9a-f]{16}$`)

func (s *Server) mobileAgentRoutes(mux routeRegistrar) {
	s.mobileUIRoutes(mux)
	s.mobileConversationRoutes(mux)
	s.mobileViewRoutes(mux)
	mux.HandleFunc("GET /api/mobile/apps", s.mobileAppsRoute)
	mux.HandleFunc("GET /api/mobile/cli/terminals", s.mobileAgentTerminals)
	mux.HandleFunc("POST /api/mobile/cli/terminals", s.mobileNewAgentTerminal)
	mux.HandleFunc("GET /api/mobile/cli/terminals/{id}", s.mobileAgentTerminalOutput)
	mux.HandleFunc("POST /api/mobile/cli/terminals/{id}/input", s.mobileAgentTerminalInput)
	mux.HandleFunc("POST /api/mobile/cli/terminals/{id}/resize", s.mobileAgentTerminalResize)
	mux.HandleFunc("POST /api/mobile/cli/terminals/{id}/close", s.mobileAgentTerminalClose)
}

// mobileUnlocked answers 423 unless the request comes from a signed-in
// session of the current account, as every phone operation requires.
func (s *Server) mobileUnlocked(w http.ResponseWriter, r *http.Request) bool {
	s.account.mu.Lock()
	ok := s.mobileAuthorized(r.Context())
	s.account.mu.Unlock()
	if !ok {
		http.Error(w, errMobileLocked.Error(), http.StatusLocked)
	}
	return ok
}

// mobileAgentChoice is an agent the phone can start a terminal of, with
// the accounts to start it as.
type mobileAgentChoice struct {
	ID       string               `json:"id"`
	Title    string               `json:"title"`
	Resume   bool                 `json:"resume,omitempty"`
	Accounts []mobileAgentAccount `json:"accounts"`
}

type mobileAgentAccount struct {
	ID     string `json:"id"`
	Number uint32 `json:"number"`
	Title  string `json:"title"`
	Ready  bool   `json:"ready"`
}

// mobileAgentChoices lists the agents with a terminal program that can
// run now, and of each the enabled accounts.
func (s *Server) mobileAgentChoices() []mobileAgentChoice {
	choices := []mobileAgentChoice{}
	for _, p := range s.agentApps() {
		if p.app.CLI == nil || p.problem != "" {
			continue
		}
		choice := mobileAgentChoice{ID: p.app.App, Title: p.app.Title, Resume: len(p.app.CLI.Resume) > 0, Accounts: []mobileAgentAccount{}}
		if !p.accountless {
			s.appAccounts.mu.Lock()
			list, err := s.loadAppAccounts(p.app.App)
			s.appAccounts.mu.Unlock()
			if err == nil {
				for _, a := range list.Accounts {
					if !a.Enabled {
						continue
					}
					title := a.Label
					if title == "" {
						title = a.Name
					}
					if title == "" {
						title = a.Email
					}
					choice.Accounts = append(choice.Accounts, mobileAgentAccount{ID: a.ID, Number: a.Number, Title: title, Ready: a.Status == "ready"})
				}
			}
		}
		choices = append(choices, choice)
	}
	return choices
}

// mobileUnavailableAgent is an agent the phone cannot start a terminal of,
// so the phone's list names every agent the computer has instead of
// leaving some out without a word. Reason is the agent's problem as the
// computer shows it; it is empty for an agent that is a window on the
// computer only (the phone shows agents as terminals), which the phone
// says in its own words.
type mobileUnavailableAgent struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

// mobileUnavailableAgents lists the agents mobileAgentChoices leaves out.
func (s *Server) mobileUnavailableAgents() []mobileUnavailableAgent {
	out := []mobileUnavailableAgent{}
	for _, p := range s.agentApps() {
		if p.app.CLI == nil || p.problem != "" {
			out = append(out, mobileUnavailableAgent{ID: p.app.App, Title: p.app.Title, Reason: p.problem})
		}
	}
	return out
}

// mobileAgentTerminal finds a declared agent's terminal the phone may
// use: one that is listed and whose folder is still an authorized project.
func (s *Server) mobileAgentTerminal(id string) *terminalSession {
	if !mobileTerminalID.MatchString(id) {
		return nil
	}
	session := s.terminals.get(id)
	if session == nil {
		return nil
	}
	session.mu.Lock()
	kind, workspace, dismissed := session.kind, session.workspace, session.dismissed
	session.mu.Unlock()
	if kind != agentTerminalKind || dismissed {
		return nil
	}
	if _, err := s.projectWorkspace(workspace); err != nil {
		return nil
	}
	return session
}

// GET /api/mobile/cli/terminals lists the agents a terminal can be started
// of and the agents' terminals that are open, the desktop's included.
func (s *Server) mobileAgentTerminals(w http.ResponseWriter, r *http.Request) {
	if !s.mobileUnlocked(w, r) {
		return
	}
	terminals := []map[string]any{}
	for _, item := range s.terminals.snapshot() {
		id, _ := item["id"].(string)
		if kind, _ := item["kind"].(string); kind != agentTerminalKind || s.mobileAgentTerminal(id) == nil {
			continue
		}
		terminals = append(terminals, map[string]any{"id": id, "title": item["title"], "workspace": item["workspace"],
			"agent": item["agent"], "agent_account_id": item["agent_account_id"], "closed": item["closed"]})
	}
	jsonReply(w, map[string]any{"agents": s.mobileAgentChoices(), "terminals": terminals, "unavailable_agents": s.mobileUnavailableAgents()})
}

// POST /api/mobile/cli/terminals starts an agent's terminal in a project.
func (s *Server) mobileNewAgentTerminal(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Workspace string `json:"workspace"`
		Agent     string `json:"agent"`
		Account   string `json:"agent_account_id"`
		Resume    bool   `json:"agent_resume"`
	}
	if !readJSON(w, r, &input) || !s.mobileUnlocked(w, r) {
		return
	}
	if input.Workspace == "" || input.Agent == "" {
		http.Error(w, "需要项目和要启动的 Agent", http.StatusBadRequest)
		return
	}
	workspace, err := s.projectWorkspace(input.Workspace)
	if err != nil {
		http.Error(w, "项目未授权或已不可用", http.StatusForbidden)
		return
	}
	if s.phoneTerminalHidden(input.Agent) {
		http.Error(w, "该 CLI 已在手机设置中隐藏，请选择其他来源", http.StatusConflict)
		return
	}
	session, err := s.createTerminal(terminalRequest{Kind: agentTerminalKind, Workspace: workspace, Agent: input.Agent,
		AgentAccountID: input.Account, AgentResume: input.Resume, requestContext: r.Context()})
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	jsonReply(w, session.summary())
}

// mobileTerminalOutput is a piece of a terminal's output. Start and End
// are positions in everything the terminal has written; Reset tells the
// phone to clear its screen first, because the piece does not follow what
// it has (the first read, or output older than the terminal still keeps).
type mobileTerminalOutput struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Closed bool   `json:"closed"`
	Start  uint64 `json:"start"`
	End    uint64 `json:"end"`
	Reset  bool   `json:"reset,omitempty"`
	Data   string `json:"data"`
}

// outputAfter reads what the terminal wrote after position, at most limit
// bytes. Without a position (first), it answers the latest output.
func (t *terminalSession) outputAfter(position uint64, first bool, limit int) mobileTerminalOutput {
	t.mu.Lock()
	defer t.mu.Unlock()
	end := t.outputEnd
	start := end - uint64(len(t.history))
	out := mobileTerminalOutput{ID: t.id, Title: t.title, Closed: t.closed}
	from := position
	switch {
	case first:
		from, out.Reset = start, true
		if len(t.history) > limit {
			from = end - uint64(limit)
			// Start at a character, not inside one.
			for from < end && !utf8.RuneStart(t.history[from-start]) {
				from++
			}
		}
	case position > end || position < start:
		// Another terminal's position, or output that is no longer kept.
		from, out.Reset = start, true
	}
	rest := t.history[from-start:]
	n := min(len(rest), limit)
	// A piece that stops short of the end stops between characters.
	for n > 0 && n < len(rest) && !utf8.RuneStart(rest[n]) {
		n--
	}
	data := rest[:n]
	out.Start, out.End = from, from+uint64(len(data))
	out.Data = base64.StdEncoding.EncodeToString(data)
	return out
}

// waitOutput returns once the terminal has written past position, has
// ended, or wait has passed.
func (t *terminalSession) waitOutput(ctx context.Context, position uint64, wait time.Duration) {
	t.mu.Lock()
	if t.closed || t.outputEnd != position {
		t.mu.Unlock()
		return
	}
	subscription := t.subscribeLocked(nil)
	t.mu.Unlock()
	defer subscription.Close()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-subscription.Output:
	case <-t.done:
	case <-timer.C:
	case <-ctx.Done():
	}
}

// GET /api/mobile/cli/terminals/{id}[?after=<position>] reads a terminal's
// output: the latest without a position, else what follows it, waiting
// for more when there is none yet.
func (s *Server) mobileAgentTerminalOutput(w http.ResponseWriter, r *http.Request) {
	if !s.mobileUnlocked(w, r) {
		return
	}
	session := s.mobileAgentTerminal(r.PathValue("id"))
	if session == nil {
		http.Error(w, "终端已关闭或不可用", http.StatusNotFound)
		return
	}
	query := r.URL.Query()
	if !query.Has("after") {
		jsonReply(w, session.outputAfter(0, true, mobileTerminalChunk))
		return
	}
	position, err := strconv.ParseUint(query.Get("after"), 10, 64)
	if err != nil {
		http.Error(w, "无效的终端回放位置", http.StatusBadRequest)
		return
	}
	session.waitOutput(r.Context(), position, mobileTerminalWait)
	jsonReply(w, session.outputAfter(position, false, mobileTerminalChunk))
}

// mobileTerminalTarget is the terminal an input request acts on: open,
// and not one the host itself types into.
func (s *Server) mobileTerminalTarget(w http.ResponseWriter, r *http.Request) *terminalSession {
	if !s.mobileUnlocked(w, r) {
		return nil
	}
	session := s.mobileAgentTerminal(r.PathValue("id"))
	if session == nil {
		http.Error(w, "终端已关闭或不可用", http.StatusNotFound)
		return nil
	}
	session.mu.Lock()
	refused := session.closed || session.hostInput
	session.mu.Unlock()
	if refused {
		http.Error(w, "终端已结束，无法输入", http.StatusConflict)
		return nil
	}
	return session
}

// POST /api/mobile/cli/terminals/{id}/input types into a terminal.
func (s *Server) mobileAgentTerminalInput(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Data string `json:"data"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if input.Data == "" || len(input.Data) > mobileTerminalInput {
		http.Error(w, "输入为空或过长", http.StatusBadRequest)
		return
	}
	session := s.mobileTerminalTarget(w, r)
	if session == nil {
		return
	}
	if err := session.enqueueInputWait(r.Context(), input.Data, terminalInputWait); err != nil {
		status := http.StatusConflict
		if errors.Is(err, errTerminalInputFull) {
			status = http.StatusTooManyRequests
		}
		http.Error(w, "终端暂时无法接收输入，请稍后重试", status)
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}

// POST /api/mobile/cli/terminals/{id}/resize fits a terminal to the
// phone's screen. The size is the terminal's own: a desktop window showing
// it is resized with it, as two desktop windows resize each other.
func (s *Server) mobileAgentTerminalResize(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Cols uint16 `json:"cols"`
		Rows uint16 `json:"rows"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if input.Cols <= 1 || input.Cols >= 600 || input.Rows <= 1 || input.Rows >= 400 {
		http.Error(w, "终端尺寸无效", http.StatusBadRequest)
		return
	}
	session := s.mobileTerminalTarget(w, r)
	if session == nil {
		return
	}
	if err := session.file.Resize(input.Cols, input.Rows); err != nil {
		http.Error(w, "终端已结束，无法调整尺寸", http.StatusConflict)
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}

// POST /api/mobile/cli/terminals/{id}/close ends a terminal and takes it
// off the list, as closing its desktop tab does.
func (s *Server) mobileAgentTerminalClose(w http.ResponseWriter, r *http.Request) {
	var input struct{}
	if !readJSON(w, r, &input) || !s.mobileUnlocked(w, r) {
		return
	}
	session := s.mobileAgentTerminal(r.PathValue("id"))
	if session == nil {
		http.Error(w, "终端已关闭或不可用", http.StatusNotFound)
		return
	}
	s.terminals.remove(session.id)
	jsonReply(w, map[string]bool{"ok": true})
}
