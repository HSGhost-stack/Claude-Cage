//go:build !windows

package host

// LocalProtection names what ProtectLocal adds on this system: nothing
// here, where the files are already private to the user.
const LocalProtection = ""

// ProtectLocal returns data unchanged outside Windows.
func ProtectLocal(data []byte) ([]byte, error) { return data, nil }

// UnprotectLocal returns data unchanged outside Windows.
func UnprotectLocal(data []byte) ([]byte, error) { return data, nil }
