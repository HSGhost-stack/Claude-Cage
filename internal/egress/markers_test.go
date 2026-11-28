package egress

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestTokensCarryTheRightMarkers(t *testing.T) {
	approved := TokenMarkers(true)
	if !slices.Equal(approved, []string{CommandMarkerSID}) {
		t.Fatalf("a run approved for network access carries %v, want only the command marker", approved)
	}
	blocked := TokenMarkers(false)
	if !slices.Contains(blocked, CommandMarkerSID) || !slices.Contains(blocked, MarkerSID) || len(blocked) != 2 {
		t.Fatalf("a run without network access carries %v, want both markers", blocked)
	}
}

func TestFiltersMatchOnlyTheEgressMarker(t *testing.T) {
	if !strings.Contains(MarkedSDDL, MarkerSID) || strings.Contains(MarkedSDDL, CommandMarkerSID) {
		t.Fatalf("the filters' condition must name the egress marker alone: %s", MarkedSDDL)
	}
}

func TestHelperRefusesEveryCommand(t *testing.T) {
	cases := []struct {
		sids   []string
		refuse bool
	}{
		{TokenMarkers(true), true},
		{TokenMarkers(false), true},
		{[]string{"S-1-5-21-1-2-3-1001", "S-1-1-0"}, false},
		{nil, false},
	}
	for _, tc := range cases {
		if got := RefuseLauncher(tc.sids); got != tc.refuse {
			t.Errorf("RefuseLauncher(%v) = %v", tc.sids, got)
		}
	}
}

func TestCagesFolderDeniesTheCommandMarker(t *testing.T) {
	if ProtectedFromSID != CommandMarkerSID || ProtectedFromSID == MarkerSID {
		t.Fatalf("ProtectDir must deny the command marker, which runs with network access carry too")
	}
}

func TestMarkersAreDistinctSIDs(t *testing.T) {
	sid := regexp.MustCompile(`^S-1-9(-\d+){4}$`)
	if MarkerSID == CommandMarkerSID || !sid.MatchString(MarkerSID) || !sid.MatchString(CommandMarkerSID) {
		t.Fatalf("%s %s", MarkerSID, CommandMarkerSID)
	}
}
