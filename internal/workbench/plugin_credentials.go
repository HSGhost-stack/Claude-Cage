package workbench

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

// What may be read about plugin credentials while Cage is locked: which
// exist, their hosts and rule, their node, and which nodes the user approved
// for each plugin. The values are in the vault (plugin_vault.go).
const (
	pluginCredentialsFile = "plugin-credentials.json"
	pluginVaultUsageFile  = "plugin-vault-usage.jsonl"
	pluginVaultUsageKeep  = 500
	// pluginCredentialsMax bounds what one plugin may keep.
	pluginCredentialsMax = 200
)

// Kinds of credential.
const (
	credentialSecret  = "secret"
	credentialNetwork = "network"
)

type pluginCredential struct {
	Plugin string `json:"plugin"`
	ID     string `json:"id"`
	Label  string `json:"label,omitempty"`
	Kind   string `json:"kind"`
	// Hosts and Inject are a secret's, fixed when it is added. ExtraHosts
	// are those of Hosts outside the plugin's declaration, each approved by
	// the user; the user may withdraw them one at a time.
	Hosts      []string               `json:"hosts,omitempty"`
	ExtraHosts []string               `json:"extra_hosts,omitempty"`
	Inject     *pluginplatform.Inject `json:"inject,omitempty"`
	// Node is the proxy node the credential's traffic goes through; empty
	// follows the environment egress.
	Node string `json:"node,omitempty"`
	// Masked is the end of the value, for the user to tell secrets apart.
	Masked string `json:"masked,omitempty"`
	// Released says the plugin was given the value itself.
	Released bool `json:"released,omitempty"`
	// Recipe is the sign-in of an oauth credential; Expires, when known, is
	// when its access token runs out; Relogin says refreshing failed and the
	// user must sign in again.
	Recipe string `json:"recipe,omitempty"`
	// InlineRecipe is a recipe the plugin sent with the sign-in rather than
	// declared, kept to refresh with.
	InlineRecipe *hostbridge.OAuthRecipe `json:"inline_recipe,omitempty"`
	// ProfileSalt, made with the credential and again when its way out
	// changes, names its browser profile: a credential made again under the
	// same id, or moved to another node, never finds an old sign-in.
	ProfileSalt string `json:"profile_salt,omitempty"`
	// EverReleased says the current value was handed out at least once: a
	// release withdrawn later leaves it set, since the value stays valid at
	// the provider. Replacing the value, which the user does through a
	// window that says so, clears it.
	EverReleased bool `json:"ever_released,omitempty"`
	// ConsoleURL is the provider's page where the user revokes the value,
	// offered to open in the user's own browser.
	ConsoleURL string    `json:"console_url,omitempty"`
	Expires    time.Time `json:"expires,omitempty"`
	Relogin    bool      `json:"relogin,omitempty"`
	Created    time.Time `json:"created"`
	Rotated    time.Time `json:"rotated"`
}

func (c pluginCredential) handle() string { return pluginplatform.Handle(c.Plugin, c.ID) }

// profileKey names the credential's browser profile in the environment.
func (c pluginCredential) profileKey() string {
	sum := sha256.Sum256([]byte("Cage plugin profile\x00" + c.Plugin + "\x00" + c.ID + "\x00" + c.ProfileSalt))
	return hex.EncodeToString(sum[:])[:24]
}

func newProfileSalt() string { return randomToken()[:16] }

type pluginCredentialsData struct {
	Version     int                `json:"version"`
	Credentials []pluginCredential `json:"credentials"`
	// Nodes are, by plugin, the proxy nodes the user allowed it to use.
	Nodes map[string][]string `json:"nodes,omitempty"`
	// OAuth are, by plugin, the sign-in recipes the user approved.
	OAuth map[string][]string `json:"oauth,omitempty"`
	// BrowserHosts are, by plugin, the hosts outside its declaration the
	// user allowed its credentials' browser to open.
	BrowserHosts map[string][]string `json:"browser_hosts,omitempty"`
	// StaleProfiles are browser profiles of removed credentials still to be
	// deleted in the environment.
	StaleProfiles []string `json:"stale_profiles,omitempty"`
}

// carriesValue reports whether the credential has a value to inject: a
// secret, or the access token of a sign-in.
func (c pluginCredential) carriesValue() bool {
	return c.Kind == credentialSecret || c.Kind == credentialOAuth
}

func (d *pluginCredentialsData) find(plugin, id string) *pluginCredential {
	for i := range d.Credentials {
		if d.Credentials[i].Plugin == plugin && d.Credentials[i].ID == id {
			return &d.Credentials[i]
		}
	}
	return nil
}

func (d *pluginCredentialsData) of(plugin string) []pluginCredential {
	var mine []pluginCredential
	for _, c := range d.Credentials {
		if c.Plugin == plugin {
			mine = append(mine, c)
		}
	}
	return mine
}

func (d *pluginCredentialsData) remove(plugin, id string) {
	d.Credentials = slices.DeleteFunc(d.Credentials, func(c pluginCredential) bool { return c.Plugin == plugin && c.ID == id })
}

func (d *pluginCredentialsData) nodeApproved(plugin, node string) bool {
	return slices.Contains(d.Nodes[plugin], node)
}

func (d *pluginCredentialsData) approveNode(plugin, node string) {
	if d.Nodes == nil {
		d.Nodes = map[string][]string{}
	}
	if !slices.Contains(d.Nodes[plugin], node) {
		d.Nodes[plugin] = append(d.Nodes[plugin], node)
	}
}

// maskSecret shows the last four characters of a long value, and nothing of
// a short one.
func maskSecret(value string) string {
	runes := []rune(value)
	if len(runes) < 12 {
		return "••••"
	}
	return "••••" + string(runes[len(runes)-4:])
}

func (s *Server) readPluginCredentials() pluginCredentialsData {
	data := pluginCredentialsData{Version: 1}
	raw, err := os.ReadFile(filepath.Join(s.profile, pluginCredentialsFile))
	if err != nil {
		return data
	}
	// A file that cannot be read gives no credentials: nothing is sent, and
	// the user sees an empty page rather than wrong hosts.
	if json.Unmarshal(raw, &data) != nil {
		return pluginCredentialsData{Version: 1}
	}
	return data
}

func (s *Server) writePluginCredentials(data pluginCredentialsData) error {
	if hooks := s.pluginPlatform.testHooks; hooks != nil && hooks.writeCredentials != nil {
		if err := hooks.writeCredentials(); err != nil {
			return err
		}
	}
	data.Version = 1
	return writePrivate(filepath.Join(s.profile, pluginCredentialsFile), data)
}

// withPluginCredentials reads, and with mutate writes back, the metadata.
func (s *Server) withPluginCredentials(mutate bool, fn func(*pluginCredentialsData) error) error {
	return s.updatePluginCredentials(mutate, fn, nil)
}

// updatePluginCredentials is withPluginCredentials with a step run once the
// file is written, still under the lock: what must not outlive the
// credentials (their values) goes only after they are gone from the file.
func (s *Server) updatePluginCredentials(mutate bool, fn func(*pluginCredentialsData) error, written func()) error {
	s.pluginPlatform.dataMu.Lock()
	defer s.pluginPlatform.dataMu.Unlock()
	data := s.readPluginCredentials()
	if err := fn(&data); err != nil || !mutate {
		return err
	}
	if err := s.writePluginCredentials(data); err != nil {
		return errors.New("插件凭据未能保存，请检查磁盘空间与权限")
	}
	if written != nil {
		written()
	}
	return nil
}

// forgetPluginCredentials removes everything kept for a plugin that is
// uninstalled: credentials, node approvals, and values. Values stay sealed
// while Cage is locked and are dropped the next time the vault is written,
// since a value without a credential is never used.
func (s *Server) forgetPluginCredentials(name string) {
	// Its windows close unanswered, so nothing it asked for is saved later.
	s.cancelPlatformRequests(name)
	// Sign-ins and pages it is opening end now.
	s.cancelPlatformOps(name, "")
	var routes, profiles []string
	_ = s.updatePluginCredentials(true, func(data *pluginCredentialsData) error {
		for _, c := range data.of(name) {
			routes = append(routes, pluginRouteID(name, c.ID))
			profiles = append(profiles, c.profileKey())
		}
		delete(data.BrowserHosts, name)
		data.Credentials = slices.DeleteFunc(data.Credentials, func(c pluginCredential) bool { return c.Plugin == name })
		delete(data.Nodes, name)
		delete(data.OAuth, name)
		return nil
	}, func() {
		// Under the credentials' lock, as values are stored, and once the
		// credentials are gone from the file.
		_ = s.account.withPluginVault(true, func(values *pluginVaultValues) error {
			for handle := range values.Secrets {
				if strings.HasPrefix(handle, name+"/") {
					delete(values.Secrets, handle)
				}
			}
			for handle := range values.OAuth {
				if strings.HasPrefix(handle, name+"/") {
					delete(values.OAuth, handle)
				}
			}
			return nil
		})
	})
	s.pluginPlatform.revoke(name)
	// Programs it left in its namespaces lose their way out.
	for _, route := range routes {
		s.stopAccountNetworkLink(route)
	}
	// And its sign-ins in the browser, with any left from before.
	for _, key := range profiles {
		s.forgetCredentialBrowser(key)
	}
	s.forgetStaleProfiles(context.Background())
}

// allowsHost reports whether a request to host:port may carry this
// credential's value: the host matches its hosts, and is within the
// plugin's declaration or one the user approved beyond it.
func (c pluginCredential) allowsHost(ceiling []pluginplatform.Pattern, host string, port int) bool {
	hosts, _ := pluginplatform.ParsePatterns(c.Hosts, pluginplatform.MaxSecretHosts)
	if !pluginplatform.AnyMatches(hosts, host, port) {
		return false
	}
	if pluginplatform.AnyMatches(ceiling, host, port) {
		return true
	}
	extra, _ := pluginplatform.ParsePatterns(c.ExtraHosts, pluginplatform.MaxSecretHosts)
	return pluginplatform.AnyMatches(extra, host, port)
}

// extraHostCount is how many hosts beyond its declaration the user
// approved for the plugin, over all its credentials.
func (s *Server) extraHostCount(plugin string) int {
	count := 0
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		for _, c := range data.of(plugin) {
			count += len(c.ExtraHosts)
		}
		return nil
	})
	return count
}

// pluginVaultUsage is one line of the usage log. It never holds a value, a
// path, a query or a body.
type pluginVaultUsage struct {
	Time   time.Time `json:"time"`
	Plugin string    `json:"plugin"`
	Handle string    `json:"handle"`
	Action string    `json:"action"`
	Method string    `json:"method,omitempty"`
	Host   string    `json:"host,omitempty"`
	Node   string    `json:"node,omitempty"`
	Code   string    `json:"code,omitempty"`
	Status int       `json:"status,omitempty"`
}

func (s *Server) logPluginVaultUsage(entry pluginVaultUsage) {
	entry.Time = time.Now().UTC()
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	s.pluginPlatform.usageMu.Lock()
	defer s.pluginPlatform.usageMu.Unlock()
	path := filepath.Join(s.profile, pluginVaultUsageFile)
	_, missing := os.Stat(path)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	if os.IsNotExist(missing) {
		_ = host.ProtectFile(path)
	}
	_, _ = file.Write(append(line, '\n'))
	info, statErr := file.Stat()
	_ = file.Close()
	// Keep the file short: rewrite it with the newest entries when it has
	// grown to about twice what is shown.
	if statErr == nil && info.Size() > 512<<10 {
		entries := readPluginVaultUsageFile(path, pluginVaultUsageKeep)
		var out []byte
		for _, e := range entries {
			data, _ := json.Marshal(e)
			out = append(append(out, data...), '\n')
		}
		_ = writePrivateBytes(path, out)
	}
}

func readPluginVaultUsageFile(path string, keep int) []pluginVaultUsage {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	var entries []pluginVaultUsage
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 4096), 64<<10)
	for scanner.Scan() {
		var entry pluginVaultUsage
		if json.Unmarshal(scanner.Bytes(), &entry) == nil {
			entries = append(entries, entry)
			if len(entries) > keep*2 {
				entries = slices.Clone(entries[len(entries)-keep:])
			}
		}
	}
	if len(entries) > keep {
		entries = entries[len(entries)-keep:]
	}
	return entries
}

// pluginVaultUsageLog is the newest entries, newest first.
func (s *Server) pluginVaultUsageLog() []pluginVaultUsage {
	s.pluginPlatform.usageMu.Lock()
	defer s.pluginPlatform.usageMu.Unlock()
	entries := readPluginVaultUsageFile(filepath.Join(s.profile, pluginVaultUsageFile), pluginVaultUsageKeep)
	slices.Reverse(entries)
	return entries
}
