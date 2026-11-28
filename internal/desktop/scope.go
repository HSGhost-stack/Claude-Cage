package desktop

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// Scope is how far the user's answer to AskScope reaches.
type Scope int

const (
	Deny Scope = iota
	Once
	Always
)

// The button labels. Always is remembered by the caller until the user
// takes it back; it is left out for a question that must be confirmed every
// time.
const (
	denyLabel   = "拒绝"
	onceLabel   = "允许一次"
	alwaysLabel = "始终允许"
)

// Question is what an approval dialog asks.
type Question struct {
	Title   string
	Message string
	// NoAlways leaves out "always allow", for a request that must be
	// confirmed every time.
	NoAlways bool
}

// AskScope shows a dialog offering Deny (the default), Once and Always,
// until ctx ends (a refusal). ok is false when no dialog could be shown: the
// scope is then Deny and nobody answered. Text always goes as arguments or
// environment, never as script.
func AskScope(ctx context.Context, title, msg string) (scope Scope, ok bool) {
	return AskQuestion(ctx, Question{Title: title, Message: msg}, nil)
}

// AskScopeShown is AskScope that also calls shown, once, when the dialog
// appears, so the time the user is given can be counted from then rather
// than from when the question was queued. shown may be nil.
func AskScopeShown(ctx context.Context, title, msg string, shown func()) (scope Scope, ok bool) {
	return AskQuestion(ctx, Question{Title: title, Message: msg}, shown)
}

// AskQuestion shows q, calling shown once the dialog is on screen. On
// Windows the dialog is a window of this process (see askWindows); elsewhere
// shown is called once the dialog's program has started. An answer of
// Always to a question with NoAlways is taken as Once.
func AskQuestion(ctx context.Context, q Question, shown func()) (scope Scope, ok bool) {
	if shown == nil {
		shown = func() {}
	}
	scope, ok = askQuestion(ctx, q, shown)
	if q.NoAlways && scope == Always {
		scope = Once
	}
	return scope, ok
}

func askQuestion(ctx context.Context, q Question, shown func()) (scope Scope, ok bool) {
	title, msg := q.Title, q.Message
	switch runtime.GOOS {
	case "darwin":
		buttons := `{"` + denyLabel + `", "` + alwaysLabel + `", "` + onceLabel + `"}`
		if q.NoAlways {
			buttons = `{"` + denyLabel + `", "` + onceLabel + `"}`
		}
		res := runShown(ctx, shown, "osascript", "-e", "on run argv",
			"-e", `display dialog (item 2 of argv) with title (item 1 of argv) buttons `+buttons+` default button "`+denyLabel+`" with icon caution`,
			"-e", "end run", title, msg)
		return macScope(res)
	case "linux":
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return Deny, false
		}
		if _, err := exec.LookPath("zenity"); err == nil {
			args := []string{"--question", "--title", title, "--text", msg, "--ok-label=" + onceLabel, "--cancel-label=" + denyLabel, "--default-cancel", "--no-markup"}
			if !q.NoAlways {
				args = append(args, "--extra-button="+alwaysLabel)
			}
			res := runShown(ctx, shown, "zenity", args...)
			if scope, ok := zenityScope(res); ok {
				return scope, true
			}
		}
		if _, err := exec.LookPath("kdialog"); err == nil {
			if q.NoAlways {
				res := runShown(ctx, shown, "kdialog", "--title", title, "--warningyesno", msg, "--yes-label", onceLabel, "--no-label", denyLabel)
				if scope, ok := kdialogScope(res); ok {
					// Here "no" is the refusal, not "always".
					if scope == Always {
						scope = Deny
					}
					return scope, true
				}
				break
			}
			res := runShown(ctx, shown, "kdialog", "--title", title, "--warningyesnocancel", msg,
				"--yes-label", onceLabel, "--no-label", alwaysLabel, "--cancel-label", denyLabel)
			if scope, ok := kdialogScope(res); ok {
				return scope, true
			}
		}
	case "windows":
		return askWindows(ctx, q, shown)
	}
	return Deny, false
}

func macScope(res result) (Scope, bool) {
	switch {
	case res.err == nil:
		switch {
		case strings.Contains(res.stdout, "button returned:"+onceLabel):
			return Once, true
		case strings.Contains(res.stdout, "button returned:"+alwaysLabel):
			return Always, true
		}
		return Deny, true
	case res.timedOut:
		return Deny, true
	}
	// Closing the dialog is "User canceled. (-128)". Without a graphical
	// session osascript fails with another error.
	return Deny, strings.Contains(res.stderr, "(-128)")
}

// zenity prints the extra button's label and exits 1 when it is chosen; Deny
// and closing the dialog exit 1 with no output.
func zenityScope(res result) (Scope, bool) {
	if res.err == nil {
		return Once, true
	}
	if res.timedOut {
		return Deny, true
	}
	if res.code != 1 {
		return Deny, false
	}
	stderr := strings.ToLower(res.stderr)
	for _, s := range []string{"cannot open display", "failed to open display", "unable to init server"} {
		if strings.Contains(stderr, s) {
			return Deny, false
		}
	}
	if strings.TrimSpace(res.stdout) == alwaysLabel {
		return Always, true
	}
	return Deny, true
}

// kdialog exits 0 for yes, 1 for no and 2 for cancel.
func kdialogScope(res result) (Scope, bool) {
	if res.err == nil {
		return Once, true
	}
	if res.timedOut {
		return Deny, true
	}
	stderr := strings.ToLower(res.stderr)
	for _, s := range []string{"could not connect to display", "cannot connect to x server", "no qt platform plugin"} {
		if strings.Contains(stderr, s) {
			return Deny, false
		}
	}
	switch res.code {
	case 1:
		return Always, true
	case 2:
		return Deny, true
	}
	return Deny, false
}
