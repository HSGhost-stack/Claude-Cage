//go:build !windows

package egress

// HelperMain and CanaryMain exist only on Windows.
func HelperMain([]string) int { return 2 }

func CanaryMain([]string) int { return 2 }

const (
	HelperCommand = "egress-helper"
	CanaryCommand = "egress-canary"
)

// ProtectDir does nothing where there is no marker.
func ProtectDir(string) error { return nil }
