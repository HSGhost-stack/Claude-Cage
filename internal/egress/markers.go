package egress

import "slices"

// Programs Claude starts carry one or two marker SIDs among their
// restricting SIDs; their children inherit them.
//
//   - CommandMarkerSID is on every command and background job, including a
//     run the user approved for network access. Cage's own folder denies it
//     all access (ProtectDir), and the elevated helper refuses a launcher
//     carrying it, so no command can change the rules that govern it.
//   - MarkerSID (the egress marker) is only on runs without network
//     access. The filters match it alone, so an approved run reaches the
//     network while still unable to touch Cage's settings.
//
// Neither names an account.
const (
	MarkerSID        = "S-1-9-1886152306-1650616179-1952539503-1952805748"
	CommandMarkerSID = "S-1-9-1886152306-1650616179-1952539503-1668246884"
)

// TokenMarkers are the marker SIDs a command's token carries: the command
// marker always, the egress marker unless network access was approved.
func TokenMarkers(network bool) []string {
	if network {
		return []string{CommandMarkerSID}
	}
	return []string{CommandMarkerSID, MarkerSID}
}

// ProtectedFromSID is the marker Cage's folder denies.
const ProtectedFromSID = CommandMarkerSID

// RefuseLauncher says the elevated helper must refuse a launcher whose
// token restricts to these SIDs: any program started for Claude, with or
// without network access.
func RefuseLauncher(restricting []string) bool {
	return slices.Contains(restricting, CommandMarkerSID)
}
