//go:build windows

package hostbridge

import "syscall"

// shortPath is the 8.3 spelling Windows keeps for path, or "" when it has
// none or it is the same as path.
func shortPath(path string) string {
	if len(path) < 4 {
		return ""
	}
	long, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	buf := make([]uint16, 260)
	for {
		n, err := syscall.GetShortPathName(long, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 {
			return ""
		}
		// On success n leaves out the terminating zero; a buffer too small
		// gets the size needed, zero included.
		if int(n) < len(buf) {
			short := syscall.UTF16ToString(buf[:n])
			if short == path {
				return ""
			}
			return short
		}
		buf = make([]uint16, n)
	}
}
