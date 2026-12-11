package workbench

import (
	"context"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
)

// claudeAppAdapter is Claude's built-in adapter: a facade over the existing
// Claude account code. It reads the registry through the same function and
// lock as `cage account list`, converts for display only, and writes
// nothing. The Claude routes, files, CLI and panel are unchanged.
type claudeAppAdapter struct{ s *Server }

func (claudeAppAdapter) info() appAccountInfo {
	return appAccountInfo{App: "claude", Title: "Claude", Builtin: true, Panel: "claude-accounts",
		Login: []string{"terminal", "desktop"}, Extensions: []string{"handoff", "token_stats"}, Egress: true}
}

func (a claudeAppAdapter) snapshot(context.Context) (appAccountsEntry, error) {
	list, err := a.s.cliAccountRoster()
	if err != nil {
		return appAccountsEntry{}, err
	}
	entry := appAccountsEntry{appAccountInfo: a.info(), Accounts: make([]appAccountView, len(list.Accounts)),
		Scheduling:    appAccountScheduling{Mode: list.Scheduling.Mode, SwitchPolicy: list.Scheduling.SwitchPolicy},
		UnknownFields: list.unknownFields()}
	for i, c := range list.Accounts {
		status := c.Status
		if c.CodeUnlinked {
			status = "signed_out" // as loadClaudeAccounts reports it
		}
		entry.Accounts[i] = appAccountView{ID: c.ID, Number: c.Number, Name: c.Name, Label: c.Label, Enabled: c.Enabled,
			Status: status, Email: c.Email, Organization: c.Organization, Plan: c.Plan, HandoffGroup: c.HandoffGroup,
			Windows: claudeWindows(c.Quota), UsageStatus: c.UsageStatus, UsageCheckedAt: c.UsageCheckedAt,
			DesktopInstanceID: c.DesktopInstanceID, ProxyNodeID: c.ProxyNodeID}
	}
	return entry, nil
}

// claudeWindows converts Claude's stored readings (used percentage, fixed
// 5h and 7d windows) to the common form (percentage left). View only:
// nothing converted is ever written back.
func claudeWindows(q *claudeQuota) []accounts.Window {
	out := []accounts.Window{}
	if q == nil {
		return out
	}
	for _, w := range []struct {
		key    string
		window *claudeWindow
	}{{"five_hour", q.FiveHour}, {"seven_day", q.SevenDay}} {
		if w.window != nil {
			out = append(out, accounts.Window{Key: w.key, Kind: accounts.KindWindow, Remaining: 100 - w.window.UsedPercentage,
				ResetsAt: w.window.ResetsAt, ObservedAt: w.window.ObservedAt})
		}
	}
	return out
}
