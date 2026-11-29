package accounts

import (
	"slices"
	"testing"
	"time"
)

var now = time.Unix(1_800_000_000, 0)

func window(key, kind string, remaining float64, resets, observed int64) Window {
	return Window{Key: key, Kind: kind, Remaining: remaining, ResetsAt: resets, ObservedAt: observed}
}

func TestHeadroomScopesModelWindowsButAlwaysCountsTimeWindows(t *testing.T) {
	fresh, future := now.Unix()-60, now.Unix()+3600
	windows := []Window{
		window("flash", KindModel, 0, future, fresh),
		window("pro", KindModel, 40, future, fresh),
	}
	if _, ok := Headroom(windows, "pro", now); !ok {
		t.Fatal("another model's empty quota blocked the model in use")
	}
	if _, ok := Headroom(windows, "flash", now); ok {
		t.Fatal("the model in use is used up")
	}
	if _, ok := Headroom(windows, "", now); ok {
		t.Fatal("with no model named, every window counts")
	}
	windows = append(windows, window("five_hour", KindWindow, 0, future, fresh))
	if _, ok := Headroom(windows, "pro", now); ok {
		t.Fatal("a used-up time window limits every model")
	}
	if room, ok := Headroom(nil, "", now); !ok || room != -1 {
		t.Fatal("no readings must stay unknown but eligible", room, ok)
	}
	if _, ok := Headroom([]Window{{Key: "x", Kind: "bogus", Remaining: 0, ResetsAt: future, ObservedAt: fresh}}, "", now); !ok {
		t.Fatal("a malformed window must be ignored")
	}
}

func TestShouldContinueOnlyOnConfirmedExhaustion(t *testing.T) {
	fresh, stale, future := now.Unix()-60, now.Unix()-int64(Fresh/time.Second)-60, now.Unix()+3600
	used := []Window{window("five_hour", KindWindow, 0, future, fresh)}
	staleUsed := []Window{window("five_hour", KindWindow, 0, future, stale)}
	staleUnknownReset := []Window{window("five_hour", KindWindow, 0, 0, stale)}
	left := []Window{window("five_hour", KindWindow, 12, future, fresh)}
	base := ContinueInput{Policy: "allow", SourceGroup: "team", EventsSupported: true, Signal: SignalQuota, Source: used, Now: now}
	cases := []struct {
		name   string
		change func(*ContinueInput)
		want   bool
		reason string
	}{
		{"quota event and used up", func(*ContinueInput) {}, true, ContinueAllowed},
		{"ask policy", func(in *ContinueInput) { in.Policy = "ask" }, false, ContinueNoConsent},
		{"wait policy", func(in *ContinueInput) { in.Policy = "wait" }, false, ContinueNoConsent},
		{"no group", func(in *ContinueInput) { in.SourceGroup = "" }, false, ContinueNoGroup},
		{"overloaded", func(in *ContinueInput) { in.Signal = SignalOverloaded }, false, ContinueNoSignal},
		{"unknown error", func(in *ContinueInput) { in.Signal = SignalUnknown }, false, ContinueNoSignal},
		{"auth", func(in *ContinueInput) { in.Signal = SignalAuth }, false, ContinueNoSignal},
		{"quota event but quota left", func(in *ContinueInput) { in.Source = left }, false, ContinueNotExhausted},
		{"quota event, no reading", func(in *ContinueInput) { in.Source = nil }, false, ContinueNotExhausted},
		// As for Claude: with a quota failure, a stale reading still confirms
		// a window that has not reset; an unknown reset must be fresh.
		{"quota event, stale but not reset", func(in *ContinueInput) { in.Source = staleUsed }, true, ContinueAllowed},
		{"quota event, stale unknown reset", func(in *ContinueInput) { in.Source = staleUnknownReset }, false, ContinueNotExhausted},
		{"no events, fresh pull used up", func(in *ContinueInput) { in.EventsSupported, in.Signal, in.ReadingPulled = false, "", true }, true, ContinueAllowed},
		{"no events, cached reading", func(in *ContinueInput) { in.EventsSupported, in.Signal = false, "" }, false, ContinueStale},
		{"no events, pulled but the zero is old", func(in *ContinueInput) {
			in.EventsSupported, in.Signal, in.ReadingPulled, in.Source = false, "", true, staleUsed
		}, false, ContinueStale},
		{"no events, pulled, quota left", func(in *ContinueInput) {
			in.EventsSupported, in.Signal, in.ReadingPulled, in.Source = false, "", true, left
		}, false, ContinueNotExhausted},
	}
	for _, c := range cases {
		in := base
		c.change(&in)
		got, reason := ShouldContinue(in)
		if got != c.want || reason != c.reason {
			t.Errorf("%s: got %v %q, want %v %q", c.name, got, reason, c.want, c.reason)
		}
	}
}

func TestAssignNumbersNeverReuses(t *testing.T) {
	numbers := []uint32{0, 4, 0}
	last, err := AssignNumbers(numbers, 9)
	if err != nil || last != 11 || !slices.Equal(numbers, []uint32{10, 4, 11}) {
		t.Fatal(numbers, last, err)
	}
	if _, err := AssignNumbers([]uint32{2, 2}, 0); err == nil {
		t.Fatal("duplicate numbers accepted")
	}
}

func TestDeriveNamesKeepsValidNamesAndSharesNoSuggestion(t *testing.T) {
	names := DeriveNames([]NameEntry{
		{Name: "work", Number: 1},
		{Label: "备用", Email: "x@example.test", Number: 2},
		{Label: "same", Number: 3},
		{Label: "same", Email: "y@example.test", Number: 4},
		{Label: "login", Number: 5}, // a host command cannot become a name
	})
	want := []string{"work", "备用", "account-3", "y", "account-5"}
	if !slices.Equal(names, want) {
		t.Fatalf("got %q want %q", names, want)
	}
}

func TestSubjectIgnoresCaseAndSpaces(t *testing.T) {
	// The formula itself is checked against claudeIdentityHash in
	// internal/workbench (accounts_equivalence_test.go).
	if got := Subject("a@example.test", "org"); len(got) != 64 || got != Subject(" A@EXAMPLE.TEST", "org ") {
		t.Fatal("case or spaces changed the subject", got)
	}
	if NormalizeEmail("Name <a@example.test>") != "" || NormalizeEmail(" A@Example.test ") != "a@example.test" {
		t.Fatal("email normalisation")
	}
}
