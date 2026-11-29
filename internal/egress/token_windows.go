//go:build windows

package egress

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32                  = windows.NewLazySystemDLL("advapi32.dll")
	procCreateRestrictedToken = advapi32.NewProc("CreateRestrictedToken")
)

const (
	seGroupEnabled   = 0x00000004
	seGroupIntegrity = 0x00000020
	// tokenRestrictedSids is TOKEN_INFORMATION_CLASS TokenRestrictedSids.
	tokenRestrictedSids = 11
)

// MarkedToken is CommandToken(false): the token of a command without
// network access.
func MarkedToken() (windows.Token, error) { return CommandToken(false) }

// CommandToken is a restricted copy of this process's token whose
// restricting SIDs are every group it has enabled, its user, RESTRICTED and
// the markers TokenMarkers names. Files, the registry and the user's saved
// credentials are reached as before, since every SID an object grants to
// is still there; only the markers are new: Cage's folder denies the
// command marker and the egress filters look for the egress marker. A
// program started with it passes it to every program it starts.
func CommandToken(network bool) (windows.Token, error) {
	var own windows.Token
	access := uint32(windows.TOKEN_DUPLICATE | windows.TOKEN_QUERY | windows.TOKEN_ASSIGN_PRIMARY | windows.TOKEN_ADJUST_DEFAULT | windows.TOKEN_ADJUST_SESSIONID)
	if err := windows.OpenProcessToken(windows.CurrentProcess(), access, &own); err != nil {
		return 0, fmt.Errorf("open this process's token: %w", err)
	}
	defer own.Close()
	user, err := own.GetTokenUser()
	if err != nil {
		return 0, err
	}
	groups, err := own.GetTokenGroups()
	if err != nil {
		return 0, err
	}
	var markers []*windows.SID
	for _, text := range TokenMarkers(network) {
		sid, err := windows.StringToSid(text)
		if err != nil {
			return 0, err
		}
		markers = append(markers, sid)
	}
	restricted, err := windows.CreateWellKnownSid(windows.WinRestrictedCodeSid)
	if err != nil {
		return 0, err
	}
	restrict := []windows.SIDAndAttributes{{Sid: user.User.Sid}}
	for _, g := range groups.AllGroups() {
		if g.Attributes&seGroupEnabled != 0 && g.Attributes&seGroupIntegrity == 0 {
			restrict = append(restrict, windows.SIDAndAttributes{Sid: g.Sid})
		}
	}
	restrict = append(restrict, windows.SIDAndAttributes{Sid: restricted})
	for _, sid := range markers {
		restrict = append(restrict, windows.SIDAndAttributes{Sid: sid})
	}
	var token windows.Token
	r, _, callErr := procCreateRestrictedToken.Call(uintptr(own), 0, 0, 0, 0, 0,
		uintptr(len(restrict)), uintptr(unsafe.Pointer(&restrict[0])), uintptr(unsafe.Pointer(&token)))
	if r == 0 {
		return 0, fmt.Errorf("create the restricted token: %w", callErr)
	}
	return token, nil
}

// RestrictingSIDs are token's restricting SIDs, as strings.
func RestrictingSIDs(token windows.Token) ([]string, error) {
	var size uint32
	_ = windows.GetTokenInformation(token, tokenRestrictedSids, nil, 0, &size)
	if size == 0 {
		return nil, nil
	}
	buffer := make([]byte, size)
	if err := windows.GetTokenInformation(token, tokenRestrictedSids, &buffer[0], size, &size); err != nil {
		return nil, err
	}
	groups := (*windows.Tokengroups)(unsafe.Pointer(&buffer[0]))
	var out []string
	for _, g := range groups.AllGroups() {
		out = append(out, g.Sid.String())
	}
	return out, nil
}
