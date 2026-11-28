//go:build !windows

package desktop

import "context"

// askWindows is only reached on Windows.
func askWindows(context.Context, Question, func()) (Scope, bool) { return Deny, false }
