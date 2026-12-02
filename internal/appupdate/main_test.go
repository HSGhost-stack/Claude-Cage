package appupdate

import (
	"os"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/appupdate/catalog"
)

// The selection, checksum and download tests use unsigned release fixtures,
// so they run without the built-in update key. TestUpdateKeySignsTheChecksumList
// sets a key of its own to test signed releases, and catalog's tests check the
// built-in key itself.
func TestMain(m *testing.M) {
	catalog.UpdateKey = ""
	os.Exit(m.Run())
}
