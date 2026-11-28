//go:build !windows

package hostbridge

// systemCodec is nil here: macOS and Linux programs write UTF-8, and their
// output is passed on as it is.
func systemCodec() ansiCodec { return nil }
