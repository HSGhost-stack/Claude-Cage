package hostbridge

import (
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func testIdentity() HostIdentity {
	mac, _ := net.ParseMAC("8C:16:45:AA:0B:7E")
	return HostIdentity{
		Users:     []string{"alice", "Alice"},
		Computers: []string{"DESKTOP-EXAMPLE", ""},
		Domains:   []string{"CORP", "DESKTOP-EXAMPLE"},
		Homes:     []string{`C:\Users\alice`, `C:\Users\alice\`},
		IPs:       []net.IP{net.ParseIP("10.20.30.4"), net.ParseIP("127.0.0.1"), net.ParseIP("fe80::1c2b:3d4e:5f60:7182")},
		MACs:      []net.HardwareAddr{mac},
	}
}

func TestScrubReplacesIdentity(t *testing.T) {
	s := NewScrubber(testIdentity)
	cases := map[string]string{
		`dir C:\Users\alice\AppData`:            `dir {{HOST_HOME}}\AppData`,
		`c:\users\ALICE\Desktop`:                `{{HOST_HOME}}\Desktop`,
		`C:/Users/alice/x`:                      `{{HOST_HOME}}/x`,
		`{"p":"C:\\Users\\alice\\x"}`:           `{"p":"{{HOST_HOME}}\\x"}`,
		`/c/Users/alice/.bashrc`:                `{{HOST_HOME}}/.bashrc`,
		`owner: alice`:                          `owner: {{HOST_USER}}`,
		`Host Name: DESKTOP-EXAMPLE`:            `Host Name: {{HOST_NAME}}`,
		`CORP\alice logged on`:                  `{{HOST_DOMAIN}}\{{HOST_USER}} logged on`,
		`IPv4 . . : 10.20.30.4`:                 `IPv4 . . : {{HOST_IP_1}}`,
		`link fe80::1c2b:3d4e:5f60:7182%12`:     `link {{HOST_IP_2}}%12`,
		`Physical Address. : 8C-16-45-AA-0B-7E`: `Physical Address. : {{HOST_MAC_1}}`,
		`mac 8c:16:45:aa:0b:7e`:                 `mac {{HOST_MAC_1}}`,
		`用户 alice 的文件`:                          `用户 {{HOST_USER}} 的文件`,
	}
	for in, want := range cases {
		if got := s.Scrub(in); got != want {
			t.Errorf("Scrub(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestScrubKeepsWorkAddressesAndWords(t *testing.T) {
	s := NewScrubber(testIdentity)
	for _, text := range []string{
		"svn://10.20.30.40/repo",              // the SVN server, not this computer
		"10.10.20.30.4",                       // a longer address
		"http://127.0.0.1:18080/mcp",          // loopback stays usable
		"svn.corp.example.com",                // a dotted work host under the domain
		`E:\Work\ExampleGame\src`,             // a project path
		`E:\Work\ExampleGame\Assets\Users\x`,  // a users folder inside a project
		"GET /users/1024 200",                 // a web route, not a home folder
		`C:\Users\Public\Documents`,           // the shared folder
		"malice and alicex",                   // words that only contain the name
		"hash 8c1645aa0b7eff",                 // a longer hex string
		"{{HOST_HOME}} already a placeholder", // nothing to do twice
	} {
		if got := s.Scrub(text); got != text {
			t.Errorf("Scrub(%q) = %q, want it unchanged", text, got)
		}
	}
}

// What ssh -v, ssh's errors and other programs print: the profile folder in
// spellings the profile rules know, and in ones only the users-folder rule
// catches, such as the 8.3 name, percent-encoding, another account's folder,
// or a Unix home named after an account too generic to replace as a word.
func TestScrubCatchesProfileFoldersInAnySpelling(t *testing.T) {
	s := NewScrubber(func() HostIdentity {
		id := testIdentity()
		id.Homes = append(id.Homes, `C:\Users\ALICEW~1`)
		return id
	})
	cases := map[string]string{
		`debug1: Reading configuration data C:\\Users\\alice/.ssh/config`:         `debug1: Reading configuration data {{HOST_HOME}}/.ssh/config`,
		`debug3: Failed to open file:C:/Users/alice/.ssh/config error:2`:          `debug3: Failed to open file:{{HOST_HOME}}/.ssh/config error:2`,
		`identity file C:\Users\ALICEW~1\.ssh\id_ed25519 type -1`:                 `identity file {{HOST_HOME}}\.ssh\id_ed25519 type -1`,
		`file:///C:%5CUsers%5Calice%5C.ssh`:                                       `file:///{{HOST_HOME}}%5C.ssh`,
		`C%3A%2FUsers%2Falice%2F.ssh`:                                             `{{HOST_HOME}}%2F.ssh`,
		`C:\Users\alicebob\x`:                                                     `C:\Users\{{USER_DIR}}\x`,
		`"C:\\\\Users\\\\someone\\\\.ssh"`:                                        `"C:\\\\Users\\\\{{USER_DIR}}\\\\.ssh"`,
		`D:/users/OTHER~1/.ssh/known_hosts`:                                       `D:/users/{{USER_DIR}}/.ssh/known_hosts`,
		`HOME=/c/Users/bo/.ssh`:                                                   `HOME=/c/Users/{{USER_DIR}}/.ssh`,
		`no such file: /home/admin/.ssh/config`:                                   `no such file: /home/{{USER_DIR}}/.ssh/config`,
		`'/Users/admin/.ssh/id_rsa'`:                                              `'/Users/{{USER_DIR}}/.ssh/id_rsa'`,
		`C:\Users\All Users\x and C:\Users\Default User\y and C:\Users\Default\z`: `C:\Users\All Users\x and C:\Users\Default User\y and C:\Users\Default\z`,
	}
	for in, want := range cases {
		if got := s.Scrub(in); got != want {
			t.Errorf("Scrub(%q)\n got %q\nwant %q", in, got, want)
		}
	}
	// The placeholder for other folders is never turned back into a path.
	if got := s.Restore(`type C:\Users\{{USER_DIR}}\x`); got != `type C:\Users\{{USER_DIR}}\x` {
		t.Fatalf("restored %q", got)
	}
}

func TestScrubSkipsShortAndGenericNames(t *testing.T) {
	s := NewScrubber(func() HostIdentity {
		return HostIdentity{Users: []string{"user", "bo"}, Computers: []string{"PC"}, Homes: []string{`C:\Users\bo`}}
	})
	if got := s.Scrub("the user bo wrote to the PC"); got != "the user bo wrote to the PC" {
		t.Fatalf("generic words replaced: %q", got)
	}
	if got := s.Scrub(`C:\Users\bo\Documents`); got != `{{HOST_HOME}}\Documents` {
		t.Fatalf("short name's profile path kept: %q", got)
	}
}

func TestScrubAddressNumbersStayStable(t *testing.T) {
	ips := []net.IP{net.ParseIP("10.0.0.5")}
	s := NewScrubber(func() HostIdentity { return HostIdentity{IPs: ips} })
	if got := s.Scrub("10.0.0.5"); got != "{{HOST_IP_1}}" {
		t.Fatalf("first address = %q", got)
	}
	ips = []net.IP{net.ParseIP("10.0.0.9"), net.ParseIP("10.0.0.5")}
	s.maxAge = -1
	if got := s.Scrub("10.0.0.5 10.0.0.9"); got != "{{HOST_IP_1}} {{HOST_IP_2}}" {
		t.Fatalf("after a reload = %q", got)
	}
}

func TestNilScrubberChangesNothing(t *testing.T) {
	var s *Scrubber
	if s.Scrub("alice") != "alice" || s.Restore("{{HOST_HOME}}\\x") != "{{HOST_HOME}}\\x" {
		t.Fatal("nil scrubber changed text")
	}
	s.ScrubResult(&mcp.CallToolResult{})
}

func TestScrubResultAndError(t *testing.T) {
	s := NewScrubber(testIdentity)
	result := &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: `saved to C:\Users\alice\out.png`},
			&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///C:/Users/alice/a.txt", Text: "by alice"}},
		},
		StructuredContent: map[string]any{"path": `C:\Users\alice\out.png`, "count": 3},
	}
	s.ScrubResult(result)
	if text := result.Content[0].(*mcp.TextContent).Text; text != `saved to {{HOST_HOME}}\out.png` {
		t.Fatalf("text = %q", text)
	}
	resource := result.Content[1].(*mcp.EmbeddedResource).Resource
	if resource.URI != "file:///{{HOST_HOME}}/a.txt" || resource.Text != "by {{HOST_USER}}" {
		t.Fatalf("resource = %+v", resource)
	}
	data, _ := json.Marshal(result.StructuredContent)
	if strings.Contains(string(data), "alice") || !strings.Contains(string(data), `"count":3`) {
		t.Fatalf("structured = %s", data)
	}

	cause := errors.New(`dir is outside the project directories: C:\Users\alice`)
	err := s.ScrubError(cause)
	if err.Error() != "dir is outside the project directories: {{HOST_HOME}}" || !errors.Is(err, cause) {
		t.Fatalf("error = %v", err)
	}
	plain := errors.New("nothing to hide")
	if s.ScrubError(plain) != plain {
		t.Fatal("an error with nothing to hide was wrapped")
	}
}

func TestRestoreHostPathsOnlyRestoresPathStarts(t *testing.T) {
	home := `C:\Users\alice`
	cases := map[string]string{
		`dir {{HOST_HOME}}\AppData`:           `dir C:\Users\alice\AppData`,
		`ls {{HOST_HOME}}/AppData`:            `ls C:/Users/alice/AppData`,
		`{{HOST_HOME}}\x`:                     `C:\Users\alice\x`,
		`cd "{{HOST_HOME}}\a b"`:              `cd "C:\Users\alice\a b"`,
		`-Path:{{HOST_HOME}}\x`:               `-Path:C:\Users\alice\x`,
		`echo {{HOST_HOME}}`:                  `echo {{HOST_HOME}}`,     // not a path
		`x{{HOST_HOME}}\y`:                    `x{{HOST_HOME}}\y`,       // middle of a word
		`D:\{{HOST_HOME}}\y`:                  `D:\{{HOST_HOME}}\y`,     // middle of a path
		`net user {{HOST_USER}}`:              `net user {{HOST_USER}}`, // names are never restored
		`ping {{HOST_IP_1}} {{HOST_MAC_1}}`:   `ping {{HOST_IP_1}} {{HOST_MAC_1}}`,
		`a {{HOST_HOME}}\1 b {{HOST_HOME}}/2`: `a C:\Users\alice\1 b C:/Users/alice/2`,
	}
	for in, want := range cases {
		if got := RestoreHostPaths(in, home); got != want {
			t.Errorf("RestoreHostPaths(%q) = %q, want %q", in, got, want)
		}
	}
	if got := RestoreHostPaths(`{{HOST_HOME}}\x`, ""); got != `{{HOST_HOME}}\x` {
		t.Fatalf("restored without a home: %q", got)
	}
}

func TestRestoreJSONKeepsEscaping(t *testing.T) {
	s := NewScrubber(testIdentity)
	raw := json.RawMessage(`{"path":"{{HOST_HOME}}\\Desktop\\a.txt","n":12345678901234567890}`)
	got := s.RestoreJSON(raw)
	var decoded map[string]any
	d := json.NewDecoder(strings.NewReader(string(got)))
	d.UseNumber()
	if err := d.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["path"] != `C:\Users\alice\Desktop\a.txt` || decoded["n"].(json.Number).String() != "12345678901234567890" {
		t.Fatalf("restored = %s", got)
	}
	plain := json.RawMessage(`{"a": 1}`)
	if string(s.RestoreJSON(plain)) != `{"a": 1}` {
		t.Fatal("arguments without placeholders were rewritten")
	}
}

func TestPlaceholdersAvoidReservedWords(t *testing.T) {
	for _, p := range []string{PlaceholderHome, PlaceholderUser, PlaceholderName, PlaceholderDomain, "{{HOST_IP_1}}", "{{HOST_MAC_1}}"} {
		if word, found := CheckTextWording(p); found {
			t.Fatalf("%s contains %q", p, word)
		}
	}
}

func TestScrubPrompt(t *testing.T) {
	s := NewScrubber(testIdentity)
	result := &mcp.GetPromptResult{Description: "for alice", Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: `open C:\Users\alice\x`}}}}
	s.scrubPrompt(result)
	if result.Description != "for {{HOST_USER}}" || result.Messages[0].Content.(*mcp.TextContent).Text != `open {{HOST_HOME}}\x` {
		t.Fatalf("prompt %+v", result)
	}
	var none *Scrubber
	none.scrubPrompt(result)
}
