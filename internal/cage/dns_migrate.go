package cage

import (
	"encoding/json"
	"errors"
	"io"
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

// MigrateLegacyDefaultDNS rewrites a persisted guest DoH value that is still
// the old built-in default. Older versions saved that default into
// config.json, so changing DefaultConfig alone left existing profiles on an
// address whose HTTPS port is often discarded (#470). Each profile is
// upgraded once. Other saved endpoints, and any saved node-resolver list in
// dns.json, are left as they are.
func MigrateLegacyDefaultDNS(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("invalid cage JSON configuration")
	}
	cfg, err := decodeConfigFile(path)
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
		if err := writeConfigFile(path, cfg); err != nil {
			return err
		}
	}
	if done {
		return nil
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

func decodeConfigFile(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	var c Config
	d := json.NewDecoder(io.LimitReader(f, 64<<10))
	d.DisallowUnknownFields()
	if err = d.Decode(&c); err != nil {
		return Config{}, errors.New("invalid cage JSON configuration")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return Config{}, errors.New("cage configuration must contain one JSON object")
	}
	return c, nil
}

func writeConfigFile(path string, c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".cage-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = host.ProtectFile(f.Name()); err == nil {
		_, err = f.Write(append(b, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
