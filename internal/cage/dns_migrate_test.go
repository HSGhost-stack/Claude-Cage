package cage

import (
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func TestDefaultDNSUsesReachableNumericEndpoints(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.DNSURL != "https://223.5.5.5/dns-query" || cfg.DNSURL == legacyDefaultDNSURL {
		t.Fatalf("guest DNS default = %s", cfg.DNSURL)
	}
	if got := cfg.DNSEndpoints(); !reflect.DeepEqual(got, []string{cfg.DNSURL}) {
		t.Fatalf("guest DNS default must stay a single endpoint: %v", got)
	}
	wantBootstrap := []string{
		"https://223.5.5.5/dns-query",
		"https://223.6.6.6/dns-query",
		"https://1.12.12.12/dns-query",
		legacyDefaultDNSURL,
	}
	if got := cfg.BootstrapEndpoints(); !reflect.DeepEqual(got, wantBootstrap) {
		t.Fatalf("node resolver defaults = %v", got)
	}
	for _, raw := range append([]string{cfg.DNSURL}, wantBootstrap...) {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme != "https" || net.ParseIP(parsed.Hostname()) == nil {
			t.Fatalf("default DoH must be numeric HTTPS: %s", raw)
		}
	}
	if !reflect.DeepEqual(managedproxy.BootstrapDNSURLs(), wantBootstrap) || managedproxy.DefaultGuestDNSURL != cfg.DNSURL {
		t.Fatal("host downloads and the proxy core drifted from the guest defaults")
	}
}

func TestLegacyDefaultDNSIsReplacedOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	original := []byte(`{
  "proxy_url": "socks5://127.0.0.1:17896",
  "proxy_revision": "kept-revision",
  "dns_url": "https://1.1.1.1/dns-query",
  "timezone": "Asia/Shanghai",
  "locale": "zh_CN.UTF-8",
  "browser_language": "zh-CN",
  "exit_policy": {"mode": "static", "scope": "country", "ip": "8.8.8.8", "country_code": "JP"}
}
`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	dnsPath := filepath.Join(dir, DNSOptionsFile)
	if err := os.WriteFile(dnsPath, []byte("{\"bootstrap_urls\":[\"https://9.9.9.9/dns-query\"]}\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := MigrateLegacyDefaultDNS(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.DNSURL != DefaultConfig().DNSURL || loaded.Timezone != "Asia/Shanghai" || loaded.ProxyRevision != "kept-revision" || loaded.Locale != "zh_CN.UTF-8" || loaded.BrowserLanguage != "zh-CN" {
		t.Fatalf("migration changed more than the legacy default: %+v", loaded)
	}
	if loaded.ExitPolicy.Mode != "static" || loaded.ExitPolicy.IP != "8.8.8.8" || loaded.ExitPolicy.CountryCode != "JP" {
		t.Fatalf("exit policy changed: %+v", loaded.ExitPolicy)
	}
	if got := loaded.BootstrapEndpoints(); !reflect.DeepEqual(got, []string{"https://9.9.9.9/dns-query"}) {
		t.Fatalf("saved node resolvers changed: %v", got)
	}
	dnsAfter, err := os.ReadFile(dnsPath)
	if err != nil || string(dnsAfter) != "{\"bootstrap_urls\":[\"https://9.9.9.9/dns-query\"]}\n" {
		t.Fatalf("dns.json changed: %s %v", dnsAfter, err)
	}

	// An explicit return to the old address, after the one upgrade, stays.
	rewritten, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	putBack := strings.Replace(string(rewritten), DefaultConfig().DNSURL, legacyDefaultDNSURL, 1)
	if putBack == string(rewritten) {
		t.Fatal("rewritten config did not contain the new default")
	}
	if err := os.WriteFile(path, []byte(putBack), 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateLegacyDefaultDNS(path); err != nil {
		t.Fatal(err)
	}
	kept, err := Load(path)
	if err != nil || kept.DNSURL != legacyDefaultDNSURL {
		t.Fatalf("explicit legacy endpoint was upgraded again: %+v %v", kept.DNSURL, err)
	}

	custom := filepath.Join(t.TempDir(), "config.json")
	body := strings.Replace(string(original), legacyDefaultDNSURL, "https://9.9.9.9/dns-query", 1)
	if err := os.WriteFile(custom, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(custom)
	if err := MigrateLegacyDefaultDNS(custom); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(custom)
	if string(before) != string(after) {
		t.Fatalf("custom endpoint was rewritten:\n%s", after)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(custom), legacyDNSMigratedFile)); err != nil {
		t.Fatal("profile was not marked upgraded", err)
	}

	broken := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(broken, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateLegacyDefaultDNS(broken); err == nil || !strings.Contains(err.Error(), "invalid cage JSON") {
		t.Fatal("broken config was accepted", err)
	}
	if data, _ := os.ReadFile(broken); string(data) != "{" {
		t.Fatalf("broken config was rewritten: %s", data)
	}
	if _, err := os.Lstat(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("unexpected file")
	}
	if err := MigrateLegacyDefaultDNS(filepath.Join(t.TempDir(), "missing.json")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestLegacyDefaultMigrationPreservesARoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg := DefaultConfig()
	cfg.DNSURL = legacyDefaultDNSURL
	cfg.Timezone = "America/New_York"
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateLegacyDefaultDNS(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.DNSURL != DefaultConfig().DNSURL || loaded.Timezone != "America/New_York" || loaded.ProxyURL != cfg.ProxyURL {
		t.Fatalf("round trip: %+v", loaded)
	}
	if _, err := os.Lstat(filepath.Join(dir, legacyDNSMigratedFile)); err != nil {
		t.Fatal(err)
	}
	// Running it again is a no-op once the profile is marked.
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := MigrateLegacyDefaultDNS(path); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(again) {
		t.Fatal("second upgrade rewrote the config", err)
	}
}

func TestLegacyDefaultMigrationFollowsSymlinkAndSnapshot(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.json")
	link := filepath.Join(dir, "config.json")
	body := []byte(`{
  "proxy_url": "socks5://127.0.0.1:17896",
  "dns_url": "https://1.1.1.1/dns-query",
  "timezone": "Etc/UTC",
  "locale": "en_US.UTF-8",
  "browser_language": "en-US",
  "exit_policy": {"mode": "dynamic", "scope": "country"}
}
`)
	if err := os.WriteFile(real, body, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlinks are unavailable:", err)
	}
	snapshot := filepath.Join(dir, previousProfileFile)
	snap := `{"config":{"proxy_url":"socks5://127.0.0.1:17896","dns_url":"https://1.1.1.1/dns-query","timezone":"Etc/UTC","locale":"en_US.UTF-8","browser_language":"en-US","exit_policy":{"mode":"dynamic","scope":"country"}},"preferences":{"keyboard":"mac","kept":true}}`
	if err := os.WriteFile(snapshot, []byte(snap), 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateLegacyDefaultDNS(link); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was replaced: %v", err)
	}
	loaded, err := Load(link)
	if err != nil || loaded.DNSURL != DefaultConfig().DNSURL || loaded.Timezone != "Etc/UTC" {
		t.Fatalf("target not upgraded: %+v %v", loaded, err)
	}
	raw, err := os.ReadFile(snapshot)
	if err != nil || !strings.Contains(string(raw), DefaultConfig().DNSURL) || strings.Contains(string(raw), legacyDefaultDNSURL) || !strings.Contains(string(raw), `"kept": true`) {
		t.Fatalf("snapshot: %s %v", raw, err)
	}
	if err := os.WriteFile(snapshot, []byte(snap), 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateLegacyDefaultDNS(link); err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(snapshot)
	if err != nil || string(again) != snap {
		t.Fatalf("snapshot rewritten after the one upgrade: %s %v", again, err)
	}
}
