package cmdclass

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The syntax trees in testdata/ast come from PowerShell's own parser. With
// CAGE_PWSH naming a pwsh or powershell binary, the test writes them again
// from testdata/commands:
//
//	CAGE_PWSH=/path/to/pwsh DOTNET_SYSTEM_GLOBALIZATION_INVARIANT=1 go test ./internal/cmdclass -run TestWriteFixtures
func TestWriteFixtures(t *testing.T) {
	program := os.Getenv("CAGE_PWSH")
	if program == "" {
		t.Skip("CAGE_PWSH is not set")
	}
	parser := &Parser{Program: program}
	defer parser.Close()
	commands, _ := filepath.Glob(filepath.Join("testdata", "commands", "*.ps1"))
	if err := os.MkdirAll(filepath.Join("testdata", "ast"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range commands {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(filepath.Base(path), ".ps1")
		ast, err := parser.Parse(context.Background(), string(text))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join("testdata", "ast", name+".json"), append(ast, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestParserReportsSyntaxErrors(t *testing.T) {
	program := os.Getenv("CAGE_PWSH")
	if program == "" {
		t.Skip("CAGE_PWSH is not set")
	}
	parser := &Parser{Program: program}
	defer parser.Close()
	_, err := parser.Parse(context.Background(), "if ($a { ")
	var parseErr *ParseError
	if err == nil || !asParseError(err, &parseErr) {
		t.Fatalf("err = %v, want a parse error", err)
	}
	// The parser keeps working after a bad command, and never runs one.
	ast, err := parser.Parse(context.Background(), "Remove-Item -Recurse C:\\ ; exit 3")
	if err != nil || len(ast) == 0 {
		t.Fatalf("second parse: %v", err)
	}
}

func asParseError(err error, target **ParseError) bool {
	e, ok := err.(*ParseError)
	if ok {
		*target = e
	}
	return ok
}

func testEnv() Env {
	return Env{Windows: true, Dir: `E:\Work\ExampleGame\trunk`, Roots: []string{`E:\Work\ExampleGame`, `C:\Exchange`}, Ports: []int{18080}, Hosts: []string{"10.20.30.40:3690"}}
}

// verdict is what the default rules make of a result.
func verdict(r Result) string {
	out := "allow"
	for _, c := range r.Capabilities() {
		info, _ := Lookup(c)
		switch {
		case info.RedLine:
			return "deny"
		case info.Default == Ask:
			out = "ask"
		}
	}
	return out
}

func loadFixture(t *testing.T, name string) json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "ast", name+".json"))
	if err != nil {
		t.Fatalf("fixture %s: %v (write fixtures with CAGE_PWSH, see TestWriteFixtures)", name, err)
	}
	return data
}

func TestClassifyPowerShellFixtures(t *testing.T) {
	want := map[string]struct {
		verdict string
		has     []Capability
	}{
		"svn_status":                {"allow", []Capability{VCSSync}},
		"svn_diff":                  {"allow", []Capability{VCSSync}},
		"svn_log":                   {"allow", []Capability{VCSSync}},
		"svn_info":                  {"allow", []Capability{VCSSync}},
		"svn_changelist":            {"allow", []Capability{VCSSync}},
		"svn_commit":                {"allow", []Capability{VCSSync}},
		"svn_update":                {"allow", []Capability{VCSSync}},
		"svn_batch":                 {"allow", []Capability{VCSSync}},
		"svn_quoted_path":           {"allow", []Capability{VCSSync}},
		"local_mcp":                 {"allow", []Capability{LocalDevService, ReadProject}},
		"local_mcp_call":            {"allow", []Capability{LocalDevService, ReadProject}},
		"local_mcp_fixed_port":      {"allow", []Capability{LocalDevService, ReadProject}},
		"multiline":                 {"allow", []Capability{VCSSync}},
		"function_call":             {"allow", []Capability{VCSSync}},
		"patch_sync_prep":           {"allow", []Capability{VCSSync, ReadProject, WriteProject}},
		"patch_sync_prep_checkout":  {"allow", []Capability{VCSSync, ReadProject, WriteProject}},
		"patch_sync_ship":           {"allow", []Capability{VCSSync, ReadProject, WriteProject}},
		"mirror_pack":               {"ask", []Capability{DevTools, DeleteFiles}},
		"deny_env_info":             {"deny", []Capability{HostInfo}},
		"deny_env_var":              {"deny", []Capability{HostInfo}},
		"deny_iex":                  {"deny", []Capability{Unrecognized}},
		"deny_encoded":              {"deny", []Capability{Unrecognized}},
		"deny_computed_name":        {"deny", []Capability{Unrecognized}},
		"ask_egress":                {"ask", []Capability{Egress}},
		"ask_other_local_port":      {"ask", []Capability{Egress}},
		"deny_system":               {"deny", []Capability{SystemChange}},
		"deny_registry":             {"deny", []Capability{HostInfo}},
		"deny_unknown":              {"deny", []Capability{Unrecognized}},
		"deny_mixed":                {"deny", []Capability{VCSSync, HostInfo}},
		"ask_start_url":             {"ask", []Capability{Egress}},
		"deny_add_type":             {"deny", []Capability{Unrecognized}},
		"deny_webclient":            {"deny", []Capability{Egress}},
		"deny_scriptblock_create":   {"deny", []Capability{Unrecognized}},
		"deny_svn_diffcmd":          {"deny", []Capability{Unrecognized}},
		"ask_delete":                {"ask", []Capability{DeleteFiles}},
		"ask_outside":               {"ask", []Capability{OutsideFiles}},
		"ask_outside_write":         {"ask", []Capability{OutsideFiles}},
		"allow_python":              {"allow", []Capability{DevTools}},
		"allow_write_project":       {"allow", []Capability{WriteProject}},
		"allow_pure":                {"allow", nil},
		"deny_reassigned_name":      {"deny", []Capability{Unrecognized}},
		"deny_startinfo_changed":    {"deny", []Capability{Unrecognized}},
		"allow_scriptblock_literal": {"allow", []Capability{VCSSync}},
		"deny_env_drive":            {"deny", []Capability{HostInfo}},
		"allow_env_assign":          {"allow", []Capability{DevTools}},
		"deny_nested_cmd":           {"deny", []Capability{HostInfo}},
		"allow_nested_cmd":          {"allow", []Capability{VCSSync}},
		"deny_nested_pwsh":          {"deny", []Capability{Unrecognized}},
		"ask_copy_outside":          {"ask", []Capability{OutsideFiles}},
		"ask_unc":                   {"ask", []Capability{Egress}},
		"ask_redirect_outside":      {"ask", []Capability{OutsideFiles}},
		"allow_redirect_inside":     {"allow", []Capability{WriteProject}},
		"deny_environment_user":     {"deny", []Capability{HostInfo}},
		"deny_scriptblock_var":      {"deny", []Capability{HostInfo}},
		"deny_runas":                {"deny", []Capability{SystemChange}},
		"ask_delete_joined":         {"ask", []Capability{DeleteFiles}},
		"allow_cd_relative":         {"allow", []Capability{ReadProject}},
		"deny_dot_source":           {"deny", []Capability{Unrecognized}},
		"ask_dynamic_write":         {"ask", []Capability{OutsideFiles}},
		"allow_switch":              {"allow", []Capability{VCSSync}},
		"allow_hashtable":           {"allow", []Capability{VCSSync}},
		"ask_git_clone":             {"ask", []Capability{VCSSync, Egress}},
		"allow_git_pull":            {"allow", []Capability{VCSSync}},
		"allow_svn_lan_checkout":    {"allow", []Capability{VCSSync}},
		"ask_svn_other_server":      {"ask", []Capability{VCSSync, Egress}},
		"ask_npm_install":           {"ask", []Capability{DevTools, Egress}},
		"ask_pip_module":            {"ask", []Capability{DevTools, Egress}},
		"allow_dotnet_build":        {"allow", []Capability{DevTools}},
		"deny_network_with_info":    {"deny", []Capability{Egress, HostInfo}},
		"deny_hashtable_hidden":     {"deny", []Capability{HostInfo}},
		// Programs that print the files they read, and ssh's local files.
		"ask_findstr_ssh_key":   {"ask", []Capability{OutsideFiles}},
		"ask_rg_outside":        {"ask", []Capability{OutsideFiles}},
		"allow_rg_project":      {"allow", []Capability{DevTools, ReadProject}},
		"ask_read_ssh_config":   {"ask", []Capability{OutsideFiles}},
		"ask_ssh_dump_config":   {"ask", []Capability{Egress, OutsideFiles}},
		"deny_ssh_proxycommand": {"deny", []Capability{Unrecognized}},
		"deny_scp_home_key":     {"deny", []Capability{HostInfo}},
	}
	commands, _ := filepath.Glob(filepath.Join("testdata", "commands", "*.ps1"))
	var names []string
	for _, path := range commands {
		names = append(names, strings.TrimSuffix(filepath.Base(path), ".ps1"))
	}
	sort.Strings(names)
	for _, name := range names {
		expect, ok := want[name]
		if !ok {
			t.Errorf("%s: no expectation", name)
			continue
		}
		t.Run(name, func(t *testing.T) {
			result := ClassifyPowerShell(loadFixture(t, name), testEnv())
			if got := verdict(result); got != expect.verdict {
				t.Errorf("verdict = %s, want %s; parts:\n%s", got, expect.verdict, describe(result))
			}
			caps := result.Capabilities()
			for _, c := range expect.has {
				found := false
				for _, got := range caps {
					found = found || got == c
				}
				if !found {
					t.Errorf("missing %s; parts:\n%s", c, describe(result))
				}
			}
		})
	}
}

func describe(r Result) string {
	var lines []string
	for _, p := range r.Parts {
		lines = append(lines, "  "+string(p.Capability)+"  "+p.Text+"  "+p.Note)
	}
	return strings.Join(lines, "\n")
}

func TestClassifyRespectsPortList(t *testing.T) {
	env := testEnv()
	env.Ports = nil
	result := ClassifyPowerShell(loadFixture(t, "local_mcp_fixed_port"), env)
	if verdict(result) != "ask" || !hasCapability(result, Egress) {
		t.Fatalf("a port not on the list is a request for network access:\n%s", describe(result))
	}
	// A port computed when the command runs is left to the egress filter.
	if result := ClassifyPowerShell(loadFixture(t, "local_mcp"), env); verdict(result) != "allow" {
		t.Fatalf("computed loopback port:\n%s", describe(result))
	}
}

func TestClassifyAssignedProgram(t *testing.T) {
	env := testEnv()
	if verdict(ClassifyPowerShell(loadFixture(t, "deny_unknown"), env)) != "deny" {
		t.Fatal("unknown program allowed")
	}
	env.Assigned = map[string]Capability{"frobnicate": DevTools}
	if result := ClassifyPowerShell(loadFixture(t, "deny_unknown"), env); verdict(result) != "allow" {
		t.Fatalf("assigned program:\n%s", describe(result))
	}
}

func TestClassifyOutsideProjectWhenRootsDiffer(t *testing.T) {
	env := testEnv()
	env.Roots = []string{`E:\Work\ExampleGame\trunk`}
	// patch_sync writes its results to the shared exchange folder; outside
	// every project that is asked about.
	if result := ClassifyPowerShell(loadFixture(t, "patch_sync_prep"), env); verdict(result) != "ask" {
		t.Fatalf("writes outside the projects:\n%s", describe(result))
	}
}
