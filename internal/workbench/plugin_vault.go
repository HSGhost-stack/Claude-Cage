package workbench

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// The plugin vault holds every secret value plugins use: the secrets they
// keep for the platform API, by handle, and the secret settings of
// contributes.settings, by plugin and setting id. Values are sealed with a
// key derived from the account key, so they can be read only while Cage is
// unlocked; on Windows the sealed bytes are in addition protected with
// DPAPI for the current user. What may be read while Cage is locked (which
// credentials exist, their hosts, nodes and approvals) is kept apart, in
// plugin-credentials.json.
const (
	pluginVaultFile   = "plugin-vault.json"
	pluginVaultDomain = "Cage plugin vault v1"
	pluginVaultLimit  = 4 << 20
)

// pluginVaultValues is the sealed content of the vault.
type pluginVaultValues struct {
	// Settings are the secret settings of plugins, by plugin and setting id.
	Settings map[string]map[string]string `json:"settings,omitempty"`
	// Secrets are the platform secrets, by handle, and the access tokens of
	// sign-ins.
	Secrets map[string]string `json:"secrets,omitempty"`
	// OAuth keeps the refresh tokens of sign-ins, by handle. They never
	// leave this computer.
	OAuth map[string]pluginOAuthTokens `json:"oauth,omitempty"`
}

type pluginVaultEnvelope struct {
	Version int `json:"version"`
	// Protection is "dpapi" when Data was protected for the Windows user
	// after sealing.
	Protection string `json:"protection,omitempty"`
	Nonce      []byte `json:"nonce"`
	Data       []byte `json:"data"`
}

func (a *localAccount) pluginAEAD(domain string) (cipher.AEAD, error) {
	mac := hmac.New(sha256.New, a.key)
	mac.Write([]byte(domain))
	key := mac.Sum(nil)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// openLegacyPluginSecrets reads plugin-secrets.json, the secret settings as
// Cage kept them before the vault. It returns nil when there is none.
func openLegacyPluginSecrets(path string, aead cipher.AEAD) (map[string]map[string]string, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("无法读取插件密钥")
	}
	if host.CheckPrivateFile(path) != nil {
		return nil, errors.New("插件密钥文件权限不安全")
	}
	var sealed vaultEnvelope
	if len(raw) > pluginSecretsLimit*2 || json.Unmarshal(raw, &sealed) != nil || sealed.Version != 1 || len(sealed.Nonce) != aead.NonceSize() {
		return nil, errors.New("插件密钥文件损坏；现有文件未修改")
	}
	plain, err := aead.Open(nil, sealed.Nonce, sealed.Data, []byte(pluginSecretsDomain))
	if err != nil {
		return nil, errors.New("插件密钥无法解密；现有文件未修改")
	}
	defer clear(plain)
	secrets := map[string]map[string]string{}
	if len(plain) > pluginSecretsLimit || json.Unmarshal(plain, &secrets) != nil {
		return nil, errors.New("插件密钥内容无效；现有文件未修改")
	}
	if secrets == nil {
		secrets = map[string]map[string]string{}
	}
	return secrets, nil
}

// withPluginVault reads, and with mutate writes back, the vault. The first
// time it runs after an upgrade it takes over the secret settings kept in
// plugin-secrets.json, so plugins keep receiving the same values. The old
// file is left untouched for a downgrade, and never read again while the
// vault exists.
func (a *localAccount) withPluginVault(mutate bool, fn func(*pluginVaultValues) error) error {
	if a == nil {
		return errPluginSecretsLocked
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.key) != 32 {
		return errPluginSecretsLocked
	}
	aead, err := a.pluginAEAD(pluginVaultDomain)
	if err != nil {
		return err
	}
	dir := filepath.Dir(a.path)
	path := filepath.Join(dir, pluginVaultFile)
	values := &pluginVaultValues{}
	migrated := false
	raw, err := os.ReadFile(path)
	switch {
	case os.IsNotExist(err):
		legacyAEAD, err := a.pluginAEAD(pluginSecretsDomain)
		if err != nil {
			return err
		}
		legacy, err := openLegacyPluginSecrets(filepath.Join(dir, pluginSecretsFile), legacyAEAD)
		if err != nil {
			return err
		}
		if legacy != nil {
			values.Settings, migrated = legacy, true
		}
	case err != nil:
		return errors.New("无法读取插件密钥库")
	default:
		if host.CheckPrivateFile(path) != nil {
			return errors.New("插件密钥库文件权限不安全")
		}
		var sealed pluginVaultEnvelope
		if len(raw) > pluginVaultLimit*2 || json.Unmarshal(raw, &sealed) != nil || sealed.Version != 1 || len(sealed.Nonce) != aead.NonceSize() {
			return errors.New("插件密钥库文件损坏；现有文件未修改")
		}
		data := sealed.Data
		if sealed.Protection != "" {
			if sealed.Protection != host.LocalProtection {
				return errors.New("插件密钥库来自其他系统，无法打开；现有文件未修改")
			}
			if data, err = host.UnprotectLocal(sealed.Data); err != nil {
				return errors.New("插件密钥库无法在这台电脑的这个用户下打开；现有文件未修改")
			}
		}
		plain, err := aead.Open(nil, sealed.Nonce, data, []byte(pluginVaultDomain))
		if err != nil {
			return errors.New("插件密钥库无法解密；现有文件未修改")
		}
		defer clear(plain)
		if len(plain) > pluginVaultLimit || json.Unmarshal(plain, values) != nil {
			return errors.New("插件密钥库内容无效；现有文件未修改")
		}
	}
	if values.Settings == nil {
		values.Settings = map[string]map[string]string{}
	}
	if values.Secrets == nil {
		values.Secrets = map[string]string{}
	}
	if values.OAuth == nil {
		values.OAuth = map[string]pluginOAuthTokens{}
	}
	if err = fn(values); err != nil || !mutate && !migrated {
		return err
	}
	plain, err := json.Marshal(values)
	if err != nil {
		return err
	}
	defer clear(plain)
	if len(plain) > pluginVaultLimit {
		return errors.New("插件密钥过多，请删除不再使用的密钥")
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	envelope := pluginVaultEnvelope{Version: 1, Nonce: nonce, Data: aead.Seal(nil, nonce, plain, []byte(pluginVaultDomain))}
	if host.LocalProtection != "" {
		if envelope.Data, err = host.ProtectLocal(envelope.Data); err != nil {
			return errors.New("插件密钥未能保存：系统数据保护不可用")
		}
		envelope.Protection = host.LocalProtection
	}
	if err = writePrivate(path, envelope); err != nil {
		return errors.New("插件密钥未能保存，请检查磁盘空间与权限")
	}
	return nil
}

// removeLegacyPluginSecrets deletes plugin-secrets.json once the vault holds
// its values. The file is left as it was by the migration, so that Cage
// 0.2.4 and earlier still read it after a downgrade; once the vault exists
// nothing here reads or writes it again. Removing it is the user's choice.
func (s *Server) removeLegacyPluginSecrets() error {
	if _, err := os.Stat(filepath.Join(s.profile, pluginVaultFile)); err != nil {
		return errors.New("密钥还没有迁移到新的密钥库，旧文件仍在使用，不能清理；请先解锁 Cage")
	}
	err := os.Remove(filepath.Join(s.profile, pluginSecretsFile))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// legacyPluginSecretsExist reports whether plugin-secrets.json is still there.
func (s *Server) legacyPluginSecretsExist() bool {
	_, err := os.Stat(filepath.Join(s.profile, pluginSecretsFile))
	return err == nil
}
