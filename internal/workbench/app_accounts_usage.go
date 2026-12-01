package workbench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sylvinus/agent-vm/internal/accounts"
	"github.com/sylvinus/agent-vm/internal/diagnostics"
)

// Readings of plugin apps follow Claude's pace: at most once a minute for
// each account, two at a time.
const (
	appQuotaInterval   = time.Minute
	appQuotaConcurrent = 2
	appMonitorInterval = time.Minute
)

// appAccountSwitch is the last move of an app's work to another account.
type appAccountSwitch struct {
	From   string `json:"from"`
	To     string `json:"to"`
	At     int64  `json:"at"`
	Reason string `json:"reason"`
}

// takeRefresh reports whether the account may be read now, and marks it.
func (s *Server) takeRefresh(app, id string, now time.Time) bool {
	m := &s.appAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.refreshed == nil {
		m.refreshed = map[string]int64{}
	}
	key := app + "/" + id
	if last := m.refreshed[key]; last != 0 && now.Unix()-last < int64(appQuotaInterval/time.Second) {
		return false
	}
	m.refreshed[key] = now.Unix()
	return true
}

func (s *Server) refreshSlot(ctx context.Context) (func(), error) {
	m := &s.appAccounts
	m.mu.Lock()
	if m.refreshing == nil {
		m.refreshing = make(chan struct{}, appQuotaConcurrent)
	}
	slots := m.refreshing
	m.mu.Unlock()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// readAppAccount asks the adapter who is signed in and what is left. Only
// a reading taken now is returned: the caller can count it as fresh.
func (s *Server) readAppAccount(ctx context.Context, p pluginApp, id string, now time.Time) (appIdentity, appQuota, error) {
	release, err := s.refreshSlot(ctx)
	if err != nil {
		return appIdentity{}, appQuota{}, err
	}
	defer release()
	var identity appIdentity
	if err := s.callAccountRole(ctx, p, accounts.ToolIdentity, id, &identity); err != nil {
		return appIdentity{}, appQuota{}, err
	}
	identity = checkIdentity(identity)
	reading := appQuota{Status: accounts.StatusNotApplicable}
	if p.app.Quota != nil && identity.LoggedIn {
		if err := s.callAccountRole(ctx, p, accounts.ToolQuota, id, &reading); err != nil {
			reading = appQuota{Status: accounts.StatusError}
		} else {
			reading = checkQuota(reading, p.app.Quota.Kinds, now)
		}
	}
	return identity, reading, nil
}

// refreshAppAccounts reads one account (id) or all, each at most once a
// minute, and records the readings.
func (s *Server) refreshAppAccounts(ctx context.Context, p pluginApp, id string, _ bool) error {
	if p.problem != "" {
		return errors.New(p.problem)
	}
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return err
	}
	var ids []string
	for _, a := range list.Accounts {
		if id == "" || a.ID == id {
			ids = append(ids, a.ID)
		}
	}
	if id != "" && len(ids) == 0 {
		return errors.New("账号不存在，请刷新后重试")
	}
	now := time.Now()
	for _, account := range ids {
		if !s.takeRefresh(p.app.App, account, now) {
			continue
		}
		identity, reading, err := s.readAppAccount(ctx, p, account, now)
		if err != nil {
			diagnostics.Log("warn", "app-accounts", p.app.App+": "+err.Error())
			continue
		}
		if err := s.noteAppReading(p.app.App, account, identity, reading, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) noteAppReading(app, id string, identity appIdentity, reading appQuota, now time.Time) error {
	return s.changeAppAccounts(app, func(list *appAccountList) error {
		list.noteIdentity(id, identity, now.Unix())
		// Readings of another sign-in than the account's are not its own.
		if a := list.find(id); a != nil && a.Status == "ready" {
			a.noteQuota(reading, now.Unix())
		}
		return nil
	})
}

// startAppAccountMonitor watches the running accounts of plugin apps and
// moves their work on when, and only when, an account is confirmed used up.
func (s *Server) startAppAccountMonitor() {
	s.appAccounts.monitor.Do(func() {
		// Counted with the other monitors, so closing the workbench waits
		// for it to stop.
		s.mu.Lock()
		if s.closing {
			s.mu.Unlock()
			return
		}
		ctx := s.lifetimeContextLocked()
		s.monitors.Add(1)
		s.mu.Unlock()
		go func() {
			defer s.monitors.Done()
			ticker := time.NewTicker(appMonitorInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
				if !s.vmRunning() {
					continue
				}
				for _, p := range s.pluginApps() {
					if p.problem == "" && p.desktop != nil {
						s.checkAppContinuation(ctx, p, time.Now())
					}
				}
			}
		}()
	})
}

// activeDesktopUnits are the desktop units running in the environment.
func (s *Server) activeDesktopUnits(ctx context.Context) (map[string]bool, error) {
	if s.appAccounts.units != nil {
		return s.appAccounts.units(ctx)
	}
	if !s.vmRunning() {
		return nil, errors.New("请先启动 Cage 环境")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out, err := s.guestQuick(ctx, "systemctl list-units --state=active --plain --no-legend 'desktop-*.service' 2>/dev/null | cut -d' ' -f1")
	if err != nil {
		return nil, err
	}
	units := map[string]bool{}
	for _, unit := range strings.Fields(string(out)) {
		units[unit] = true
	}
	return units, nil
}

// activeAppInstances are the account instances of an app that are running.
func (s *Server) activeAppInstances(ctx context.Context, p pluginApp, list appAccountList) (map[string]bool, error) {
	units, err := s.activeDesktopUnits(ctx)
	if err != nil {
		return nil, err
	}
	active := map[string]bool{}
	for _, a := range list.Accounts {
		active[a.ID] = units["desktop-"+appAccountInstance(p.desktop.plugin, p.desktop.app.ID, a.ID)+".service"]
	}
	return active, nil
}

// continuation is the decision for one running account.
type continuation struct {
	source, target string
	reason         string
}

// decideAppContinuation applies the unified rule to an account that is
// running: the adapter's quota event, or a reading taken now, must show the
// account used up for the model in use, and the policy, group and a
// candidate must allow a move. It reads only; the caller acts.
func decideAppContinuation(list appAccountList, source string, eventsSupported bool, events []appEvent, fresh *appQuota, active map[string]bool, now time.Time) continuation {
	a := list.find(source)
	if a == nil {
		return continuation{}
	}
	// "ask" is decided like "allow"; the caller then only tells the user.
	policy := list.Scheduling.SwitchPolicy
	if policy == "ask" {
		policy = "allow"
	}
	in := accounts.ContinueInput{Policy: policy, SourceGroup: a.HandoffGroup, EventsSupported: eventsSupported, Scope: a.Scope, Now: now, Source: a.Windows}
	if eventsSupported {
		for _, e := range events {
			if e.At <= now.Unix() && now.Unix()-e.At <= int64(accounts.Fresh/time.Second) && (e.Model == "" || a.Scope == "" || e.Model == a.Scope) {
				switch e.Kind {
				case accounts.SignalQuota:
					in.Signal = accounts.SignalQuota
				case accounts.SignalOverloaded, accounts.SignalAuth, accounts.SignalUnknown:
					if in.Signal == "" {
						in.Signal = e.Kind
					}
				}
			}
		}
	}
	if fresh != nil {
		in.ReadingPulled = true
		in.Source, in.Scope = fresh.Windows, fresh.Scope
	}
	if ok, reason := accounts.ShouldContinue(in); !ok {
		return continuation{source: source, reason: reason}
	}
	var candidates []accounts.Candidate
	for _, c := range list.Accounts {
		if c.ID == source || c.HandoffGroup != a.HandoffGroup {
			continue
		}
		count := 0
		if active[c.ID] {
			count = 1
		}
		candidates = append(candidates, accounts.Candidate{ID: c.ID, Enabled: c.Enabled, Ready: c.Status == "ready", Active: count, Windows: c.Windows, Scope: in.Scope})
	}
	target := accounts.Pick(candidates, list.Scheduling.Mode, list.LastPick, "", now)
	if target == "" {
		return continuation{source: source, reason: "no_candidate"}
	}
	return continuation{source: source, target: target}
}

// checkAppContinuation looks at each running account of an app once.
func (s *Server) checkAppContinuation(ctx context.Context, p pluginApp, now time.Time) {
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil || list.newer || list.Scheduling.SwitchPolicy == "wait" || len(list.Accounts) < 2 {
		return
	}
	active, err := s.activeAppInstances(ctx, p, list)
	if err != nil {
		return
	}
	eventsSupported := p.adapter != nil && p.adapter.OffersRoleTool(accounts.ToolEvents)
	for _, a := range list.Accounts {
		if !active[a.ID] || a.HandoffGroup == "" {
			continue
		}
		var events []appEvent
		if eventsSupported {
			var answer struct {
				Events []appEvent `json:"events"`
			}
			if s.callAccountRole(ctx, p, accounts.ToolEvents, a.ID, &answer) != nil {
				continue
			}
			events = answer.Events
		}
		if eventsSupported && !slices.ContainsFunc(events, func(e appEvent) bool { return e.Kind == accounts.SignalQuota }) {
			continue
		}
		// Confirm with a reading taken now, as Claude confirms before it
		// switches. Without events this reading is the trigger itself.
		if !s.takeRefresh(p.app.App, a.ID, now) {
			continue
		}
		identity, reading, err := s.readAppAccount(ctx, p, a.ID, now)
		if err != nil {
			continue
		}
		_ = s.noteAppReading(p.app.App, a.ID, identity, reading, now)
		s.appAccounts.mu.Lock()
		list, err = s.loadAppAccounts(p.app.App)
		s.appAccounts.mu.Unlock()
		if err != nil {
			return
		}
		decision := decideAppContinuation(list, a.ID, eventsSupported, events, &reading, active, now)
		if decision.target == "" {
			continue
		}
		s.continueAppAccount(ctx, p, list, decision, active)
		return
	}
}

// continueAppAccount opens the target account's instance and, when the
// user chose so, stops the used-up one. With the ask policy it only tells
// the user. The default instance is never stopped: it is not an account.
func (s *Server) continueAppAccount(ctx context.Context, p pluginApp, list appAccountList, d continuation, active map[string]bool) {
	from, to := list.find(d.source), list.find(d.target)
	if from == nil || to == nil {
		return
	}
	title := func(a *appAccountRecord) string {
		if a.Label != "" {
			return a.Label
		}
		return fmt.Sprintf("#%d", a.Number)
	}
	if list.Scheduling.SwitchPolicy != "allow" {
		s.setMessage(fmt.Sprintf("%s 账号 %s 的额度已用完，可以切换到 %s", p.app.Title, title(from), title(to)))
		return
	}
	target, err := s.appAccountDesktopTarget(p, d.target)
	if err != nil {
		return
	}
	if !active[d.target] {
		if _, _, err := s.desktopAppOps.start(s, target, "start", func(ctx context.Context) error {
			return s.runDesktopAppSession(ctx, target, "start")
		}); err != nil {
			diagnostics.Log("warn", "app-accounts", "continue: "+err.Error())
			return
		}
	}
	_ = s.changeAppAccounts(p.app.App, func(l *appAccountList) error {
		l.LastPick = d.target
		l.LastSwitch = &appAccountSwitch{From: d.source, To: d.target, At: time.Now().Unix(), Reason: "quota"}
		return nil
	})
	if list.Scheduling.CloseExhausted {
		if source, err := s.appAccountDesktopTarget(p, d.source); err == nil {
			_, _, _ = s.desktopAppOps.start(s, source, "stop", func(ctx context.Context) error {
				return s.runDesktopAppSession(ctx, source, "stop")
			})
		}
	}
	s.setMessage(fmt.Sprintf("%s 账号 %s 的额度已用完，已打开 %s", p.app.Title, title(from), title(to)))
}
