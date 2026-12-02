// Package accounts holds the app-independent rules of the multi-account
// framework: identity subjects, stable numbers, command names, quota headroom,
// confirmed exhaustion and scheduling. It does no IO.
//
// Every rule here was ported from the Claude account code in
// internal/workbench, which remains the reference: the equivalence tests in
// that package run both on the same synthetic inputs and require the same
// answers. Claude itself keeps using its own code; the framework uses this
// package for the apps that plugins add.
package accounts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cagecmd"
)

// Fresh is how long a quota reading counts as current, as for Claude.
const Fresh = 15 * time.Minute

// Window is one quota reading in the framework's common form: a time window
// ("five_hour") or a model ("gemini-3-pro"), with the percentage left.
type Window struct {
	Key        string  `json:"key"`
	Label      string  `json:"label,omitempty"`
	Kind       string  `json:"kind"` // "window" or "model"
	Remaining  float64 `json:"remaining_percent"`
	ResetsAt   int64   `json:"resets_at"` // 0 = unknown
	ObservedAt int64   `json:"observed_at"`
}

const (
	KindWindow = "window"
	KindModel  = "model"
)

// Valid matches validClaudeWindow, read as a percentage left.
func (w Window) Valid() bool {
	return !math.IsNaN(w.Remaining) && w.Remaining >= 0 && w.Remaining <= 100 && w.ResetsAt >= 0 && (w.Kind == KindWindow || w.Kind == KindModel)
}

// counts reports whether a window limits work in scope: time windows always
// do; a model's window only when that model is the one in use (or no model
// is named).
func (w Window) counts(scope string) bool {
	return w.Kind == KindWindow || scope == "" || w.Key == scope
}

// Headroom is the least remaining percentage among the fresh windows in
// scope (-1 when none is fresh) and whether the account may take new work.
// A fully used window blocks until its actual reset even when its reading is
// stale; a window whose reset has passed, or a malformed one, is ignored. An
// account with no readings at all is unknown but eligible.
func Headroom(windows []Window, scope string, now time.Time) (float64, bool) {
	least := -1.0
	for _, w := range windows {
		if !w.Valid() || !w.counts(scope) || w.ResetsAt > 0 && w.ResetsAt <= now.Unix() {
			continue
		}
		fresh := now.Sub(time.Unix(w.ObservedAt, 0)) <= Fresh
		if w.Remaining <= 0 && (w.ResetsAt > now.Unix() || fresh) {
			return 0, false
		}
		if fresh && (least < 0 || w.Remaining < least) {
			least = w.Remaining
		}
	}
	return least, true
}

// ConfirmedExhausted is true only when a reading proves the account is used
// up for this scope. Stale readings of a window that has reset, missing
// readings, overload and unknown errors never confirm exhaustion.
func ConfirmedExhausted(windows []Window, scope string, now time.Time) bool {
	_, ok := Headroom(windows, scope, now)
	return !ok
}

// NormalizeEmail returns the lower-case address, or "" unless it is a plain
// address that round-trips through the mail parser (as claudeGuestSnapshot).
func NormalizeEmail(email string) string {
	email = strings.ToLower(strings.TrimSpace(email))
	mailbox, err := mail.ParseAddress(email)
	if err != nil || mailbox.Address != email {
		return ""
	}
	return email
}

// Subject identifies one sign-in: the same address in the same organisation.
func Subject(email, organization string) string {
	digest := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email)) + "\n" + strings.TrimSpace(organization)))
	return hex.EncodeToString(digest[:])
}

// AssignNumbers gives every zero entry the next number after last, in order.
// Numbers are never reused. It returns the new last number.
func AssignNumbers(numbers []uint32, last uint32) (uint32, error) {
	seen := make(map[uint32]bool, len(numbers))
	for _, n := range numbers {
		if n == 0 {
			continue
		}
		if seen[n] {
			return last, errors.New("账号编号重复，请检查配置文件")
		}
		seen[n] = true
		last = max(last, n)
	}
	for i := range numbers {
		if numbers[i] == 0 {
			if last == math.MaxUint32 {
				return last, errors.New("账号编号已用尽")
			}
			last++
			numbers[i] = last
		}
	}
	return last, nil
}

// NameEntry is one account's input to command-name derivation.
type NameEntry struct {
	Name   string
	Label  string
	Email  string
	Number uint32
}

// DeriveNames keeps every valid unique name. Others take, in turn, a label
// or an email's local part that no other account suggests, and finally
// account-<number>. Numbers must be assigned first. Like the Claude
// registry, a name two accounts would both suggest goes to neither, so saved
// order never decides an identity.
func DeriveNames(entries []NameEntry) []string {
	names := make([]string, len(entries))
	claimed := make(map[string]int, len(entries))
	for i, e := range entries {
		names[i] = e.Name
		if cagecmd.ValidAccountName(e.Name) {
			claimed[cagecmd.AccountNameKey(e.Name)]++
		}
	}
	if len(claimed) == len(entries) {
		return names
	}
	var pending []int
	for i := range entries {
		if names[i] != "" && claimed[cagecmd.AccountNameKey(names[i])] == 1 && cagecmd.ValidAccountName(names[i]) {
			continue
		}
		names[i] = ""
		pending = append(pending, i)
	}
	suggestNames(names, claimed, func(i int) string { return entries[i].Label })
	suggestNames(names, claimed, func(i int) string {
		local, _, _ := strings.Cut(NormalizeEmail(entries[i].Email), "@")
		return local
	})
	for _, i := range pending {
		if names[i] != "" {
			continue
		}
		base := "account-" + strconv.FormatUint(uint64(entries[i].Number), 10)
		name := base
		for suffix := 2; claimed[cagecmd.AccountNameKey(name)] != 0 || !cagecmd.ValidAccountName(name); suffix++ {
			name = base + "-" + strconv.Itoa(suffix)
		}
		names[i] = name
		claimed[cagecmd.AccountNameKey(name)] = 1
	}
	return names
}

func suggestNames(names []string, claimed map[string]int, suggest func(int) string) {
	unique := make(map[string]int)
	for i := range names {
		name := suggest(i)
		if !cagecmd.ValidAccountName(name) {
			continue
		}
		key := cagecmd.AccountNameKey(name)
		claimed[key]++
		if claimed[key] == 1 && names[i] == "" {
			unique[key] = i
		} else {
			delete(unique, key)
		}
	}
	// The key only indexes; the account keeps the suggested spelling.
	for _, i := range unique {
		names[i] = suggest(i)
	}
}

// Candidate is one account as the scheduler sees it.
type Candidate struct {
	ID        string
	Enabled   bool
	Ready     bool
	LoggingIn bool
	Active    int
	Windows   []Window
	Scope     string
}

const (
	ModeBalanced   = "balanced"
	ModeSequential = "sequential"
)

// Pick chooses an account for new work. Sequential mode takes the first
// eligible account in list order. Balanced mode starts after the last pick
// and prefers fewer live sessions, then the larger known headroom; a recent
// project's account wins ties of load when its headroom is comparable (both
// unknown, or within five points or 10%).
func Pick(cands []Candidate, mode, last, preferred string, now time.Time) string {
	usable := func(c Candidate) bool { return c.Enabled && c.Ready && !c.LoggingIn }
	if mode == ModeSequential {
		for _, c := range cands {
			if _, eligible := Headroom(c.Windows, c.Scope, now); usable(c) && eligible {
				return c.ID
			}
		}
		return ""
	}
	start := slices.IndexFunc(cands, func(c Candidate) bool { return c.ID == last }) + 1
	best := ""
	var bestActive int
	var bestRoom float64
	for offset := range cands {
		c := cands[(start+offset)%len(cands)]
		if !usable(c) {
			continue
		}
		room, eligible := Headroom(c.Windows, c.Scope, now)
		if eligible && (best == "" || c.Active < bestActive || c.Active == bestActive && room > bestRoom) {
			best, bestActive, bestRoom = c.ID, c.Active, room
		}
	}
	if i := slices.IndexFunc(cands, func(c Candidate) bool { return c.ID == preferred }); i >= 0 {
		c := cands[i]
		if usable(c) && c.Active == bestActive {
			room, ok := Headroom(c.Windows, c.Scope, now)
			if ok && (room == bestRoom || room >= 0 && bestRoom-room <= min(5, bestRoom*0.1)) {
				return c.ID
			}
		}
	}
	return best
}
