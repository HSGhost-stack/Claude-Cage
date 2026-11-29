package accounts

import "time"

// Failure signals an adapter may report after a request fails. Only Quota
// can start an automatic switch; the others never do.
const (
	SignalQuota      = "quota"
	SignalOverloaded = "overloaded"
	SignalAuth       = "auth"
	SignalUnknown    = "unknown"
)

// ContinueInput is what the framework knows when it considers moving work to
// another account of the same group after the source account stopped.
type ContinueInput struct {
	Policy      string // the session's switch policy: only "allow" switches by itself
	SourceGroup string // an empty handoff group never crosses accounts
	// Adapters that report failure events must have reported a quota
	// failure. Adapters without events rely on a reading fetched just now.
	EventsSupported bool
	Signal          string
	ReadingPulled   bool
	Source          []Window
	Scope           string
	Now             time.Time
}

// Continue reasons, for notices and tests.
const (
	ContinueAllowed      = ""
	ContinueNoConsent    = "policy"
	ContinueNoGroup      = "no_group"
	ContinueNoSignal     = "no_quota_signal"
	ContinueStale        = "reading_not_fresh"
	ContinueNotExhausted = "not_exhausted"
)

// ShouldContinue applies Claude's standard to every app: switch only when a
// quota reading confirms that the source account is used up. Stale
// readings, overload and unknown errors never count. Choosing the target
// (same group, enabled, ready, with headroom) is Pick's job.
func ShouldContinue(in ContinueInput) (bool, string) {
	switch {
	case in.Policy != "allow":
		return false, ContinueNoConsent
	case in.SourceGroup == "":
		return false, ContinueNoGroup
	case in.EventsSupported && in.Signal != SignalQuota:
		return false, ContinueNoSignal
	case !in.EventsSupported && !in.ReadingPulled:
		return false, ContinueStale
	}
	if !ConfirmedExhausted(in.Source, in.Scope, in.Now) {
		return false, ContinueNotExhausted
	}
	if !in.EventsSupported {
		// Without an event, the used-up window itself must be fresh: an old
		// "0% left" kept from before a reset could still look exhausted.
		for _, w := range in.Source {
			if w.Valid() && w.counts(in.Scope) && w.Remaining <= 0 && in.Now.Sub(time.Unix(w.ObservedAt, 0)) <= Fresh && (w.ResetsAt == 0 || w.ResetsAt > in.Now.Unix()) {
				return true, ContinueAllowed
			}
		}
		return false, ContinueStale
	}
	return true, ContinueAllowed
}
