package workbench

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
)

// Item 7: the framework's rules (internal/accounts) were ported from the
// Claude account code. These differential tests run both on the same
// synthetic inputs and require identical answers, so the framework can be
// used for other apps without changing a line of the Claude code path.

func randomClaudeWindow(r *rand.Rand, now int64) *claudeWindow {
	if r.IntN(4) == 0 {
		return nil
	}
	// Close pairs (55/59.6, 90/90.4, 50/54.9) reach the affinity tolerance:
	// within min(5, 10% of the best headroom).
	values := []float64{0, 30, 55.5, 55, 59.6, 50, 54.9, 90, 90.4, 95, 96, 99.99, 100, 100, 101, -1}
	used := values[r.IntN(len(values))]
	resets := []int64{0, now - 10, now, now + 1, now + 3600, 4102444800, -5}[r.IntN(7)]
	fresh := int64(claudeQuotaFresh / time.Second)
	observed := []int64{0, now - fresh - 1, now - fresh, now - fresh + 1, now - 60, now}[r.IntN(6)]
	return &claudeWindow{UsedPercentage: used, ResetsAt: resets, ObservedAt: observed}
}

func randomClaudeAccount(r *rand.Rand, i int, now int64) claudeAccount {
	a := claudeAccount{ID: fmt.Sprintf("%024x", i+1), Enabled: r.IntN(5) != 0,
		Status: []string{"ready", "ready", "ready", "signed_out", "changed", "duplicate"}[r.IntN(6)]}
	if r.IntN(5) != 0 {
		a.Quota = &claudeQuota{FiveHour: randomClaudeWindow(r, now), SevenDay: randomClaudeWindow(r, now), ObservedAt: now - 30}
	}
	return a
}

func TestFrameworkHeadroomAndPickMatchClaude(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 7))
	now := time.Unix(1_800_000_000, 0)
	for round := range 4000 {
		n := 1 + r.IntN(6)
		list := claudeAccountList{Scheduling: claudeScheduling{Mode: []string{"balanced", "sequential"}[r.IntN(2)]}}
		for i := range n {
			list.Accounts = append(list.Accounts, randomClaudeAccount(r, i, now.Unix()))
		}
		active, logins := map[string]int{}, map[string]bool{}
		var cands []accounts.Candidate
		for _, a := range list.Accounts {
			if r.IntN(3) == 0 {
				active[a.ID] = r.IntN(3)
			}
			if r.IntN(8) == 0 {
				logins[a.ID] = true
			}
			wantRoom, wantOK := a.headroom(now)
			gotRoom, gotOK := accounts.Headroom(claudeWindows(a.Quota), "", now)
			if wantRoom != gotRoom || wantOK != gotOK {
				t.Fatalf("round %d headroom %+v %+v: claude %v %v, framework %v %v", round, a.Quota.FiveHour, a.Quota.SevenDay, wantRoom, wantOK, gotRoom, gotOK)
			}
			if accounts.ConfirmedExhausted(claudeWindows(a.Quota), "", now) == wantOK {
				t.Fatalf("round %d: exhaustion disagrees with headroom", round)
			}
			cands = append(cands, accounts.Candidate{ID: a.ID, Enabled: a.Enabled, Ready: a.Status == "ready",
				LoggingIn: logins[a.ID], Active: active[a.ID], Windows: claudeWindows(a.Quota)})
		}
		pick := func() string { return list.Accounts[r.IntN(n)].ID }
		last, preferred := "", ""
		if r.IntN(2) == 0 {
			last = pick()
		}
		if r.IntN(2) == 0 {
			preferred = pick()
		}
		want := pickClaudeAccount(list, active, logins, last, preferred, now)
		got := accounts.Pick(cands, list.Scheduling.Mode, last, preferred, now)
		if want != got {
			t.Fatalf("round %d pick (%s, last %q, preferred %q): claude %q, framework %q", round, list.Scheduling.Mode, last, preferred, want, got)
		}
	}
}

func TestFrameworkNumbersNamesAndSubjectsMatchClaude(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 3))
	names := []string{"", "", "sarah", "Sarah", "work", "login", "auto", "123", "a.b", "-x", "备用", "account-2", strings.Repeat("a", 24), "x y"}
	labels := []string{"", "", "work", "工作", "same", "same", "login", "42", "home", "account-3", "Sarah"}
	emails := []string{"", "sarah@example.test", "SARAH@example.test", "bob@example.test", "work@example.test",
		"login@example.test", "Name <n@example.test>", "not-an-email", "x.y@example.test", "account-2@example.test"}
	for round := range 4000 {
		n := 1 + r.IntN(6)
		list := claudeAccountList{LastNumber: uint32(r.IntN(4))}
		used := map[uint32]bool{}
		for i := range n {
			a := claudeAccount{ID: fmt.Sprintf("%024x", i+1), Name: names[r.IntN(len(names))], Label: labels[r.IntN(len(labels))], Email: emails[r.IntN(len(emails))]}
			if number := uint32(r.IntN(9)); number > 0 && !used[number] && r.IntN(2) == 0 {
				a.Number, used[number] = number, true
			}
			list.Accounts = append(list.Accounts, a)
		}
		numbers := make([]uint32, n)
		for i, a := range list.Accounts {
			numbers[i] = a.Number
		}
		last, err := accounts.AssignNumbers(numbers, list.LastNumber)
		want := list
		want.Accounts = slices.Clone(list.Accounts)
		wantErr := want.prepareCLIAccounts()
		if (err != nil) != (wantErr != nil) || last != want.LastNumber {
			t.Fatalf("round %d numbers: claude %d %v, framework %d %v", round, want.LastNumber, wantErr, last, err)
		}
		entries := make([]accounts.NameEntry, n)
		for i, a := range list.Accounts {
			entries[i] = accounts.NameEntry{Name: a.Name, Label: a.Label, Email: a.Email, Number: numbers[i]}
			if numbers[i] != want.Accounts[i].Number {
				t.Fatalf("round %d number %d: claude %d, framework %d", round, i, want.Accounts[i].Number, numbers[i])
			}
		}
		got := accounts.DeriveNames(entries)
		for i := range got {
			if got[i] != want.Accounts[i].Name {
				t.Fatalf("round %d name %d (%+v): claude %q, framework %q", round, i, entries, want.Accounts[i].Name, got[i])
			}
		}
		for _, email := range emails {
			for _, org := range []string{"", "org-1", " org-1 "} {
				if accounts.Subject(email, org) != claudeIdentityHash(email, org) {
					t.Fatalf("subject %q %q", email, org)
				}
				reading := claudeGuestSnapshot{LoggedIn: true, Email: email, Organization: org}
				if accounts.NormalizeEmail(email) != reading.email() {
					t.Fatalf("email %q: claude %q framework %q", email, reading.email(), accounts.NormalizeEmail(email))
				}
			}
		}
	}
}

// Project affinity keeps the recent account only within min(5, 10% of the
// best headroom). Random inputs rarely land on that edge, so walk a grid.
func TestFrameworkAffinityToleranceMatchesClaude(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	account := func(id string, used float64) claudeAccount {
		return claudeAccount{ID: id, Enabled: true, Status: "ready", Quota: &claudeQuota{
			FiveHour: &claudeWindow{UsedPercentage: used, ResetsAt: now.Unix() + 3600, ObservedAt: now.Unix() - 60}, ObservedAt: now.Unix() - 60}}
	}
	for first := 0.0; first <= 100; first += 0.5 {
		for second := 0.0; second <= 100; second += 0.5 {
			list := claudeAccountList{Scheduling: claudeScheduling{Mode: "balanced"},
				Accounts: []claudeAccount{account(strings.Repeat("1", 24), first), account(strings.Repeat("2", 24), second)}}
			var cands []accounts.Candidate
			for _, a := range list.Accounts {
				cands = append(cands, accounts.Candidate{ID: a.ID, Enabled: true, Ready: true, Windows: claudeWindows(a.Quota)})
			}
			for _, preferred := range []string{list.Accounts[0].ID, list.Accounts[1].ID} {
				want := pickClaudeAccount(list, nil, nil, "", preferred, now)
				if got := accounts.Pick(cands, "balanced", "", preferred, now); got != want {
					t.Fatalf("used %v/%v preferred %s: claude %q framework %q", first, second, preferred, want, got)
				}
			}
		}
	}
}
