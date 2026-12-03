//go:build !windows

package hostbridge

// shortPath is Windows' 8.3 spelling of a path; other systems have none.
func shortPath(string) string { return "" }
