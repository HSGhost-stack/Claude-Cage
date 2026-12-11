package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// Token counts of the agents besides Claude. Claude's are read by Cage's
// own program (token_usage.go); another application's are read by its
// accounts plugin, which declares the token_stats extension and answers
// account_token_stats for one account at a time. Cage asks, checks what
// comes back as it checks Claude's, and keeps the daily counts, so the
// same page shows them and they outlive the application's own logs.

// agentTokenUsageFile holds every application's saved counts.
const agentTokenUsageFile = "agent-token-usage.json"

// agentTokenUsageInterval is how often one application is read at most,
// whoever asks.
const agentTokenUsageInterval = time.Minute

// agentTokenRows bounds what one application may keep: more than ten
// years of days for a dozen models and accounts.
const agentTokenRows = 200_000

type agentTokenUsageManager struct {
	mu   sync.Mutex
	last map[string]time.Time
}

type agentTokenUsageStore struct {
	Apps map[string]tokenUsageState `json:"apps"`
}

func (s *Server) loadAgentTokenUsage() (agentTokenUsageStore, error) {
	store := agentTokenUsageStore{Apps: map[string]tokenUsageState{}}
	data, err := os.ReadFile(filepath.Join(s.profile, agentTokenUsageFile))
	if os.IsNotExist(err) {
		return store, nil
	}
	if err != nil {
		return store, errors.New("无法读取本地用量统计")
	}
	if json.Unmarshal(data, &store) != nil || store.Apps == nil {
		return store, errors.New("本地用量统计格式无效，原文件已保留")
	}
	return store, nil
}

// agentTokenState is one application's saved state; statistics are on
// until the user pauses them, as Claude's are.
func (store agentTokenUsageStore) state(app string) tokenUsageState {
	state, ok := store.Apps[app]
	if !ok {
		state = tokenUsageState{Enabled: true}
	}
	if state.Snapshot.Days == nil {
		state.Snapshot = tokenUsageSnapshot{Version: 1, Days: []tokenUsageDay{}}
	}
	return state
}

// tokenStatsApp finds the application whose counts a request names: one
// with accounts whose plugin declares the extension.
func (s *Server) tokenStatsApp(name string) (pluginApp, bool) {
	p, ok := s.pluginApp(name)
	return p, ok && slices.Contains(p.app.Extensions, accounts.ExtensionTokenStats)
}

// agentTokenUsageView is a state as the page reads Claude's: with whether
// it can be refreshed now and how each source, an account, is named.
func (s *Server) agentTokenUsageView(p pluginApp, state tokenUsageState) any {
	sources := map[string]string{appDefaultID: p.app.Title}
	s.appAccounts.mu.Lock()
	list, _ := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	for _, a := range list.Accounts {
		if a.isDefault() {
			continue
		}
		label := a.Label
		if label == "" {
			label = a.Name
		}
		if label == "" {
			label = a.Email
		}
		sources[a.ID] = fmt.Sprintf("#%d %s", a.Number, label)
	}
	for _, day := range state.Snapshot.Days {
		if _, ok := sources[day.Source]; !ok {
			sources[day.Source] = "已移除的账号配置"
		}
	}
	return struct {
		tokenUsageState
		Available bool              `json:"available"`
		Sources   map[string]string `json:"sources"`
	}{state, s.tokenUsageAvailable() && p.problem == "", sources}
}

// GET /api/agents/{agent}/token-usage reads an agent's saved counts.
// Claude's own route answers for Claude, so the page asks every agent the
// same way.
func (s *Server) getAgentTokenUsage(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("agent") == claudeAgentID {
		s.getTokenUsage(w, r)
		return
	}
	p, ok := s.tokenStatsApp(r.PathValue("agent"))
	if !ok {
		http.Error(w, "这个 Agent 没有本地用量统计", http.StatusNotFound)
		return
	}
	s.agentTokenUsage.mu.Lock()
	store, err := s.loadAgentTokenUsage()
	s.agentTokenUsage.mu.Unlock()
	if err != nil {
		requestError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	jsonReply(w, s.agentTokenUsageView(p, store.state(p.app.App)))
}

// POST /api/agents/{agent}/token-usage refreshes, pauses or clears an
// agent's counts, with the actions of Claude's route.
func (s *Server) mutateAgentTokenUsage(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("agent") == claudeAgentID {
		s.mutateTokenUsage(w, r)
		return
	}
	p, ok := s.tokenStatsApp(r.PathValue("agent"))
	if !ok {
		http.Error(w, "这个 Agent 没有本地用量统计", http.StatusNotFound)
		return
	}
	var input struct {
		Action  string `json:"action"`
		Enabled *bool  `json:"enabled"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	s.agentTokenUsage.mu.Lock()
	defer s.agentTokenUsage.mu.Unlock()
	store, err := s.loadAgentTokenUsage()
	if err != nil {
		requestError(w, err)
		return
	}
	state := store.state(p.app.App)
	switch input.Action {
	case "refresh":
		if !state.Enabled {
			requestError(w, errors.New("本地用量统计已暂停"))
			return
		}
		// The page refreshes whenever it opens: within the interval it is
		// answered from what was just read.
		if last := s.agentTokenUsage.last[p.app.App]; time.Since(last) >= agentTokenUsageInterval {
			if err = s.collectAgentTokenUsage(r.Context(), p, &state, time.Now()); err != nil {
				requestError(w, err)
				return
			}
		}
	case "configure":
		if input.Enabled == nil {
			requestError(w, errors.New("请选择是否启用本地统计"))
			return
		}
		state.Enabled = *input.Enabled
	case "clear":
		// From now on only: what the application still keeps of earlier
		// days is not read back in.
		state.Cutoff = float64(time.Now().UnixMilli()) / 1000
		state.Snapshot = tokenUsageSnapshot{Version: 1, Days: []tokenUsageDay{}}
		delete(s.agentTokenUsage.last, p.app.App)
	default:
		http.Error(w, "未知用量统计操作", http.StatusBadRequest)
		return
	}
	store.Apps[p.app.App] = state
	if err = writePrivate(filepath.Join(s.profile, agentTokenUsageFile), store); err != nil {
		requestError(w, errors.New("用量统计尚未保存，请重试"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	jsonReply(w, s.agentTokenUsageView(p, state))
}

// collectAgentTokenUsage asks the plugin for every account of the
// application, the default window's sign-in included, and merges the
// answers into state. One account that cannot be read keeps its saved
// days; when none can, the refresh fails and nothing changes.
func (s *Server) collectAgentTokenUsage(ctx context.Context, p pluginApp, state *tokenUsageState, now time.Time) error {
	if !s.tokenUsageAvailable() {
		return errors.New("请先启动环境并完成组件更新，再刷新统计")
	}
	if p.problem != "" {
		return errors.New(p.problem)
	}
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return err
	}
	// The default window's sign-in is read once, as itself: an account it
	// joined as is that same home.
	sources := []string{appDefaultID}
	for _, a := range list.Accounts {
		if !a.isDefault() {
			sources = append(sources, a.ID)
		}
	}
	days, readAny, invalid := slices.Clone(state.Snapshot.Days), false, int64(0)
	for _, source := range sources {
		account := source
		if source == appDefaultID {
			account = ""
		}
		reported, err := s.readAgentTokenStats(ctx, p, account, state.Cutoff)
		if err != nil {
			diagnostics.Log("warn", "token-usage", p.app.App+": "+err.Error())
			continue
		}
		readAny = true
		checked, dropped := checkAgentTokenDays(reported, source, state.Cutoff, now)
		invalid += dropped
		days = mergeAgentTokenDays(days, checked, source)
	}
	if !readAny {
		return errors.New("暂时无法读取 " + p.app.Title + " 的用量，已保存的统计仍然保留")
	}
	if len(days) > agentTokenRows {
		return errors.New("用量记录过多，已保存的统计仍然保留")
	}
	state.Snapshot = tokenUsageSnapshot{Version: 1, UpdatedAt: now.Unix(), Today: now.Format("2006-01-02"), Cutoff: state.Cutoff, Invalid: invalid, Days: days}
	if s.agentTokenUsage.last == nil {
		s.agentTokenUsage.last = map[string]time.Time{}
	}
	s.agentTokenUsage.last[p.app.App] = now
	return nil
}

// agentTokenAnswer is account_token_stats' answer. A day is written as
// Claude's statistics write theirs; the short names are accepted too, as
// the first description of the extension used them.
type agentTokenAnswer struct {
	Days []struct {
		Date        string `json:"date"`
		Day         string `json:"day"`
		Model       string `json:"model"`
		Input       *int64 `json:"input_tokens"`
		Output      *int64 `json:"output_tokens"`
		Read        *int64 `json:"cache_read_input_tokens"`
		Write       *int64 `json:"cache_creation_input_tokens"`
		ShortInput  *int64 `json:"input"`
		ShortOutput *int64 `json:"output"`
		ShortRead   *int64 `json:"cache_read"`
		ShortWrite  *int64 `json:"cache_write"`
		Requests    int64  `json:"requests"`
	} `json:"days"`
}

// readAgentTokenStats makes the role call for one account ("" is the
// default window's sign-in). since is the moment statistics were last
// cleared, for a plugin that can leave earlier requests out itself.
func (s *Server) readAgentTokenStats(ctx context.Context, p pluginApp, account string, since float64) ([]tokenUsageDay, error) {
	var answer agentTokenAnswer
	if err := s.callAccountRoleWith(ctx, p, accounts.ToolTokenStats, account, map[string]any{"since": int64(since)}, &answer); err != nil {
		return nil, err
	}
	first := func(values ...*int64) int64 {
		for _, v := range values {
			if v != nil {
				return *v
			}
		}
		return 0
	}
	days := make([]tokenUsageDay, 0, len(answer.Days))
	for _, d := range answer.Days {
		date := d.Date
		if date == "" {
			date = d.Day
		}
		days = append(days, tokenUsageDay{Date: date, Model: d.Model, Input: first(d.Input, d.ShortInput), Output: first(d.Output, d.ShortOutput),
			Read: first(d.Read, d.ShortRead), Write: first(d.Write, d.ShortWrite), Requests: d.Requests})
	}
	return days, nil
}

var agentTokenModel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)

// checkAgentTokenDays holds a plugin's days to what Claude's must be: a
// real date no later than tomorrow (the environment's clock may be ahead)
// and not before the day statistics were cleared, counts that can be
// true, a model name that is one. Days that fail are dropped and counted;
// days of one date and model are added up.
func checkAgentTokenDays(days []tokenUsageDay, source string, cutoff float64, now time.Time) (checked []tokenUsageDay, dropped int64) {
	const limit = int64(1e15)
	latest := now.AddDate(0, 0, 1).Format("2006-01-02")
	earliest := ""
	if cutoff > 0 {
		earliest = time.Unix(int64(cutoff), 0).In(now.Location()).Format("2006-01-02")
	}
	totals := map[[2]string]*tokenUsageDay{}
	for _, d := range days {
		if _, err := time.Parse("2006-01-02", d.Date); err != nil || d.Date > latest ||
			d.Input < 0 || d.Output < 0 || d.Read < 0 || d.Write < 0 || d.Requests < 0 ||
			d.Input > limit || d.Output > limit || d.Read > limit || d.Write > limit || d.Requests > limit {
			dropped++
			continue
		}
		if d.Date < earliest {
			continue
		}
		if !agentTokenModel.MatchString(d.Model) {
			d.Model = "unknown"
		}
		key := [2]string{d.Date, d.Model}
		if total := totals[key]; total != nil {
			total.Input, total.Output, total.Read, total.Write, total.Requests =
				total.Input+d.Input, total.Output+d.Output, total.Read+d.Read, total.Write+d.Write, total.Requests+d.Requests
			continue
		}
		d.Source, d.Client = source, ""
		totals[key] = &d
	}
	for _, d := range totals {
		checked = append(checked, *d)
	}
	sortAgentTokenDays(checked)
	return checked, dropped
}

// mergeAgentTokenDays puts one source's fresh days into the saved ones.
// The plugin reads what the application still keeps, so its answer stands
// from its earliest day on; the saved days before that, whose logs may be
// gone, stay. An empty answer changes nothing.
func mergeAgentTokenDays(saved, fresh []tokenUsageDay, source string) []tokenUsageDay {
	if len(fresh) == 0 {
		return saved
	}
	from := fresh[0].Date
	for _, d := range fresh {
		from = min(from, d.Date)
	}
	merged := slices.DeleteFunc(slices.Clone(saved), func(d tokenUsageDay) bool { return d.Source == source && d.Date >= from })
	merged = append(merged, fresh...)
	sortAgentTokenDays(merged)
	return merged
}

func sortAgentTokenDays(days []tokenUsageDay) {
	sort.Slice(days, func(i, j int) bool {
		a, b := days[i], days[j]
		if a.Date != b.Date {
			return a.Date < b.Date
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.Source < b.Source
	})
}

// callAccountRoleWith is callAccountRole with arguments besides the
// account, for the extensions' tools.
func (s *Server) callAccountRoleWith(ctx context.Context, p pluginApp, tool, account string, extra map[string]any, out any) error {
	if s.appAccounts.roleCall != nil {
		return s.appAccounts.roleCall(ctx, p, tool, account, extra, out)
	}
	adapter, done, err := s.accountAdapter(ctx, p, account)
	if err != nil {
		return err
	}
	defer done()
	arguments, err := s.accountArgument(p.app.App, account)
	if err != nil {
		return err
	}
	for name, value := range extra {
		arguments[name] = value
	}
	raw, err := json.Marshal(arguments)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, err := adapter.CallForRole(ctx, tool, raw)
	if err != nil {
		return err
	}
	return decodeRoleResult(result, out)
}
