package desktopreview

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestParseDesktopGrants(t *testing.T) {
	grant := Grant{Plugin: "example-app", App: "app", Digest: strings.Repeat("1", 64), Hosts: []string{"dl.example.org"}}
	other := grant
	other.Digest = strings.Repeat("2", 64)
	other.Hosts = []string{"new.example.org"}
	otherApp := grant
	otherApp.App = "second"
	otherApp.Hosts = []string{"second.example.org"}
	test := func(wantOK bool, grants ...Grant) Document {
		t.Helper()
		data, err := json.Marshal(Document{Kind: Kind, Revision: 1, Grants: grants})
		if err != nil {
			t.Fatal(err)
		}
		doc, err := Parse(data)
		if (err == nil) != wantOK {
			t.Fatalf("wanted ok=%v, got %v on %s", wantOK, err, data)
		}
		return doc
	}
	test(false)
	test(false, grant, grant)
	d := test(true, grant, other, otherApp)
	for _, g := range d.Grants {
		if got := d.Hosts(g.Plugin, g.App, g.Digest); !slices.Equal(got, g.Hosts) {
			t.Fatalf("incorrect hosts: %v", got)
		}
	}
	if d.Hosts("another", grant.App, grant.Digest) != nil {
		t.Fatal("different plugin received a grant")
	}
	for _, host := range []string{"*.example.org", "localhost", "127.0.0.1", "foo.example.org:443", "https://example.org", "a..example.org", "foo.example.org/"} {
		bad := grant
		bad.Hosts = []string{host}
		test(false, bad)
	}
	for _, data := range []string{`{"kind":"cage.desktop-review.v1","revision":2}`, `{"kind":"other","revision":2,"grants":[]}`, `{"kind":"cage.desktop-review.v1","revision":2,"grants":[]}{}`} {
		if _, err := Parse([]byte(data)); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
}
