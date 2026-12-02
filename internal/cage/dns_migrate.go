package cage

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// legacyDefaultDNSURL is the guest DoH value DefaultConfig used to write into
// config.json. It stays a valid explicit choice.
const legacyDefaultDNSURL = "https://1.1.1.1/dns-query"

// legacyDNSMigratedFile sits beside config.json. Its presence means this
// profile has already been considered for the #470 default upgrade, so a
// later explicit choice of legacyDefaultDNSURL is kept.
const legacyDNSMigratedFile = "dns-default-migrated"

// previousProfileFile is the settings snapshot restored by the workbench.
const previousProfileFile = "previous-profile.json"

// MigrateLegacyDefaultDNS rewrites a persisted guest DoH value that is still
// the old built-in default. Older versions saved that default into
// config.json, so changing DefaultConfig alone left existing profiles on an
// address whose HTTPS port is often discarded (#470). Each profile is
// upgraded once, including the rollback snapshot, so restoring it does not
// bring the old address back. Other saved endpoints, and any saved
// node-resolver list in dns.json, are left as they are. The path is opened
// the same way as Load, so a symlink is followed.
func MigrateLegacyDefaultDNS(path string) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	f, err := os.Open(target)
	if err != nil {
		return err
	}
	cfg, err := decodeConfig(f)
	f.Close()
	if err != nil {
		return err
	}
	marker := filepath.Join(filepath.Dir(path), legacyDNSMigratedFile)
	done, err := migratedMarker(marker)
	if err != nil {
		return err
	}
	if strings.TrimSpace(cfg.DNSURL) == legacyDefaultDNSURL && !done {
		cfg.DNSURL = DefaultConfig().DNSURL
		if err := host.WritePrivateJSON(target, cfg); err != nil {
			return err
		}
	}
	if done {
		return nil
	}
	if err := migrateLegacySnapshot(filepath.Join(filepath.Dir(path), previousProfileFile)); err != nil {
		return err
	}
	if err := host.CreatePrivateFile(marker, []byte("1\n")); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func migratedMarker(path string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("DNS 默认升级标记无效")
	}
	return true, nil
}

// migrateLegacySnapshot upgrades dns_url inside a rollback snapshot when it
// is still the old built-in default. A missing snapshot is left absent.
func migrateLegacySnapshot(path string) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	b, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(b, &doc) != nil || len(doc["config"]) == 0 {
		return errors.New("invalid cage JSON configuration")
	}
	cfg, err := decodeConfig(bytes.NewReader(doc["config"]))
	if err != nil {
		return err
	}
	if strings.TrimSpace(cfg.DNSURL) != legacyDefaultDNSURL {
		return nil
	}
	cfg.DNSURL = DefaultConfig().DNSURL
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	doc["config"] = raw
	return host.WritePrivateJSON(target, doc)
}
