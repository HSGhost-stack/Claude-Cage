package workbench

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

// The plugin platform API serves plugins that declare contributes.platform:
// the secret vault and per-credential node egress. It listens on loopback
// only. Each plugin gets a token of its own each time its program starts,
// and the token alone says which plugin is calling, so a plugin reaches only
// its own credentials. A plugin on this computer connects to the port; one
// inside the environment connects to a Unix socket there that its own SSH
// session forwards to the port, and which goes away with the program.
//
// Nothing here knows any particular plugin.
const (
	platformEnvURL    = "PLUGIN_PLATFORM_URL"
	platformEnvToken  = "PLUGIN_PLATFORM_TOKEN"
	platformEnvSocket = "PLUGIN_PLATFORM_SOCKET"
	// platformGuestHost is the host a plugin in the environment names; the
	// socket decides where the request goes.
	platformGuestHost = "http://platform.invalid"
	// platformGuestSocketDir is where the forwarded sockets are made, under
	// names that start with platformGuestSocketPrefix and the plugin's folder.
	platformGuestSocketDir    = "/tmp"
	platformGuestSocketPrefix = ".plugin-platform-"

	platformAPIVersion        = 1
	platformMaxConcurrent     = 16
	platformJSONLimit         = 64 << 10
	platformSecretWindowWait  = 10 * time.Minute
	platformApprovalWait      = 2 * time.Minute
	platformSecretValueLimit  = 16 << 10
	platformLabelLimit        = 80
	platformHintLimit         = 300
	platformCheckInterval     = 30 * time.Second
	platformEventKeepAlive    = 15 * time.Second
	platformHealthStaleAfter  = 2 * time.Minute
	platformNodeCheckDeadline = 10 * time.Second
	// platformNodeRetryAfter is how long a node whose namespace could not
	// be prepared is not tried again.
	platformNodeRetryAfter = 30 * time.Second
)

type pluginPlatformState struct {
	// dataMu serializes plugin-credentials.json, usageMu the usage log.
	dataMu  sync.Mutex
	usageMu sync.Mutex

	mu       sync.Mutex
	listener net.Listener
	server   *http.Server
	// clients are the running plugins, by token; tokens the token of each.
	clients map[string]*platformClient
	tokens  map[string]string
	// requests are the questions waiting for the user in the workbench.
	requests map[string]*platformRequest
	// windows are the plugins with an add-secret window open.
	windows     map[string]bool
	subscribers map[*platformSubscriber]struct{}
	health      map[string]platformNodeHealth
	monitoring  bool
	// netnsBusy are the plugins preparing a namespace now, one at a time;
	// nodeFailures are when preparing a node's namespace last failed, so a
	// plugin retrying an offline node does not hold up account networks.
	netnsBusy    map[string]bool
	nodeFailures map[string]time.Time
	// transports are kept per route, so connections are reused.
	transports map[string]*http.Transport
	// refreshing serializes refreshing each sign-in.
	refreshing map[string]*sync.Mutex
	// ops are the sign-ins and page opens under way, by plugin, to end when
	// the plugin is uninstalled or the credential revoked.
	ops map[string]map[*platformOp]struct{}
	// redactions are the values redacted from plugin output, as read from
	// the vault file of redactStamp while Cage was unlocked in redactEpoch.
	redactions  []pluginplatform.Secret
	redactStamp string
	redactEpoch context.Context
	// agentStreams are the agent's requests a plugin tab ends (screens,
	// clipboard, sound, downloads), under their own lock.
	agentStreamsMu sync.Mutex
	agentStreams   map[*agentStream]struct{}
	// pluginOpening counts the plugin tabs the workbench is opening now;
	// pluginTabSeen is when one was last seen open (unix nanoseconds).
	pluginOpening atomic.Int32
	pluginTabSeen atomic.Int64
	// testHooks replace what needs a running environment in tests.
	testHooks *platformTestHooks
}

type platformClient struct {
	plugin   string
	manifest hostbridge.Manifest
	token    string
	active   atomic.Int32
}

type platformNodeHealth struct {
	online  bool
	checked time.Time
}

// pluginPlatformEnv gives the variables that point a plugin's program at the
// API, and for a plugin inside the environment the forwarding its SSH
// session needs, as remote-socket:local-address. A plugin that does not
// declare platform gets nothing. Each call gives a new token and takes back
// the plugin's previous one.
func (s *Server) pluginPlatformEnv(manifest hostbridge.Manifest) (env []string, forward string, err error) {
	if manifest.PlatformOf() == nil {
		return nil, "", nil
	}
	addr, err := s.ensurePluginPlatform()
	if err != nil {
		return nil, "", err
	}
	token, err := hostbridge.NewToken()
	if err != nil {
		return nil, "", err
	}
	p := &s.pluginPlatform
	p.mu.Lock()
	if old := p.tokens[manifest.Name]; old != "" {
		delete(p.clients, old)
	}
	p.clients[token] = &platformClient{plugin: manifest.Name, manifest: manifest, token: token}
	p.tokens[manifest.Name] = token
	p.mu.Unlock()
	if manifest.Kind != hostbridge.KindGuest {
		return []string{platformEnvURL + "=http://" + addr, platformEnvToken + "=" + token}, "", nil
	}
	// The folder name holds no dot, so "<folder>." names one plugin only.
	socket := platformGuestSocketDir + "/" + platformGuestSocketPrefix + guestPluginFolder(manifest.Name) + "." + randomToken()[:12] + ".sock"
	return []string{platformEnvURL + "=" + platformGuestHost, platformEnvSocket + "=" + socket, platformEnvToken + "=" + token}, socket + ":" + addr, nil
}

// revoke takes back the plugin's token and ends its event streams.
func (p *pluginPlatformState) revoke(plugin string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if token := p.tokens[plugin]; token != "" {
		delete(p.clients, token)
		delete(p.tokens, plugin)
	}
	for sub := range p.subscribers {
		if sub.plugin == plugin {
			sub.close()
			delete(p.subscribers, sub)
		}
	}
}

// revokeAll takes back every token, as when all plugins stop.
func (p *pluginPlatformState) revokeAll() {
	p.mu.Lock()
	plugins := make([]string, 0, len(p.tokens))
	for plugin := range p.tokens {
		plugins = append(plugins, plugin)
	}
	p.mu.Unlock()
	for _, plugin := range plugins {
		p.revoke(plugin)
	}
}

func (s *Server) ensurePluginPlatform() (string, error) {
	p := &s.pluginPlatform
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.listener != nil {
		return p.listener.Addr().String(), nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	p.listener = listener
	if p.clients == nil {
		p.clients, p.tokens = map[string]*platformClient{}, map[string]string{}
	}
	server := &http.Server{Handler: s.pluginPlatformHandler(), ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 128 << 10}
	p.server = server
	go func() { _ = server.Serve(listener) }()
	go func() {
		<-s.lifetimeContext().Done()
		s.closePluginPlatform()
	}()
	return listener.Addr().String(), nil
}

func (s *Server) closePluginPlatform() {
	p := &s.pluginPlatform
	p.mu.Lock()
	server := p.server
	p.server, p.listener = nil, nil
	for sub := range p.subscribers {
		sub.close()
	}
	p.subscribers = nil
	transports := p.transports
	p.transports = nil
	p.mu.Unlock()
	for _, transport := range transports {
		transport.CloseIdleConnections()
	}
	if server != nil {
		_ = server.Close()
	}
}

type platformClientKey struct{}

func platformClientOf(r *http.Request) *platformClient {
	client, _ := r.Context().Value(platformClientKey{}).(*platformClient)
	return client
}

func (s *Server) pluginPlatformHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/capabilities", s.platformCapabilities)
	mux.HandleFunc("GET /v1/nodes", s.platformNodes)
	mux.HandleFunc("GET /v1/credentials", s.platformListCredentials)
	mux.HandleFunc("GET /v1/credentials/{id}", s.platformGetCredential)
	mux.HandleFunc("PUT /v1/credentials/{id}", s.platformPutNetworkCredential)
	mux.HandleFunc("DELETE /v1/credentials/{id}", s.platformDeleteCredential)
	mux.HandleFunc("PUT /v1/credentials/{id}/node", s.platformBindNode)
	mux.HandleFunc("POST /v1/credentials/{id}/netns", s.platformNetns)
	mux.HandleFunc("POST /v1/credentials/{id}/browser", s.platformBrowser)
	mux.HandleFunc("POST /v1/secrets/request", s.platformRequestSecret)
	mux.HandleFunc("POST /v1/oauth/login", s.platformOAuthLogin)
	mux.HandleFunc("POST /v1/secrets/{id}/release", s.platformRelease)
	mux.HandleFunc("POST /v1/http", s.platformSend)
	mux.HandleFunc("GET /v1/events", s.platformEvents)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Pages are never served here, and nothing here is for a browser.
		if r.Header.Get("Origin") != "" {
			pluginplatform.WriteError(w, pluginplatform.Fail(pluginplatform.CodeUnauthorized, "不接受来自网页的请求"))
			return
		}
		presented, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		var client *platformClient
		if ok && len(presented) == 64 {
			p := &s.pluginPlatform
			p.mu.Lock()
			for token, candidate := range p.clients {
				if subtle.ConstantTimeCompare([]byte(presented), []byte(token)) == 1 {
					client = candidate
				}
			}
			p.mu.Unlock()
		}
		if client == nil {
			pluginplatform.WriteError(w, pluginplatform.Fail(pluginplatform.CodeUnauthorized, "令牌无效：插件可能已重新启动"))
			return
		}
		if _, pattern := mux.Handler(r); pattern == "" {
			pluginplatform.WriteError(w, pluginplatform.Fail(pluginplatform.CodeNotSupported, "这个版本的 Cage 没有这个接口"))
			return
		}
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), platformClientKey{}, client)))
	})
}

func platformReply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func platformReadJSON(r *http.Request, v any) error {
	raw, err := readLimitedBody(r, platformJSONLimit)
	if err != nil {
		return pluginplatform.Fail(pluginplatform.CodeBadRequest, "请求内容无效或过长")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil || decoder.More() {
		return pluginplatform.Fail(pluginplatform.CodeBadRequest, "请求内容无效")
	}
	return nil
}

// Features of the API.
const (
	featureSecrets = "secrets"
	featureInject  = "inject"
	featureRelease = "release"
	featureNodes   = "nodes"
	featureEgress  = "egress"
	featureNetns   = "netns"
	featureEvents  = "events"
	// featureExtraHosts: hosts outside platform.secrets.hosts may be asked
	// for, and the user approves each in Cage's window.
	featureExtraHosts = "extra_hosts"
)

// platformFeatures are what this Cage offers the plugin: what it supports
// and the manifest declares.
func (s *Server) platformFeatures(manifest hostbridge.Manifest) []string {
	p := manifest.PlatformOf()
	if p == nil {
		return nil
	}
	var features []string
	if p.Secrets != nil {
		features = append(features, featureSecrets, featureInject)
		if p.Secrets.Release {
			features = append(features, featureRelease)
		}
		// Sign-in recipes may come with the request, so sign-in needs only
		// secrets; so do hosts beyond the declaration, approved by the user.
		features = append(features, featureOAuth, featureExtraHosts)
	}
	if p.Egress {
		features = append(features, featureNodes, featureEgress, featureBrowser)
		if s.platformNetnsSupported() {
			features = append(features, featureNetns)
		}
	}
	return append(features, featureEvents)
}

func (s *Server) requireFeature(client *platformClient, feature string) error {
	if !slices.Contains(s.platformFeatures(client.manifest), feature) {
		return pluginplatform.Fail(pluginplatform.CodeNotSupported, "插件清单没有声明这项能力，或这台电脑上的 Cage 不支持："+feature)
	}
	return nil
}

func (s *Server) platformCapabilities(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	platformReply(w, map[string]any{
		"api":      platformAPIVersion,
		"plugin":   client.plugin,
		"kind":     client.manifest.Kind,
		"features": s.platformFeatures(client.manifest),
		"limits": map[string]int{
			"inject_json_body_bytes":  pluginplatform.MaxJSONBody,
			"request_timeout_seconds": int(pluginplatform.MaxTimeout / time.Second),
			"concurrent_requests":     platformMaxConcurrent,
		},
	})
}

// platformCredentialView is a credential as its plugin sees it.
type platformCredentialView struct {
	Handle       string                 `json:"handle"`
	ID           string                 `json:"id"`
	Label        string                 `json:"label,omitempty"`
	Kind         string                 `json:"kind"`
	Masked       string                 `json:"masked,omitempty"`
	Hosts        []string               `json:"hosts,omitempty"`
	ExtraHosts   []string               `json:"extra_hosts,omitempty"`
	Inject       *pluginplatform.Inject `json:"inject,omitempty"`
	Node         string                 `json:"node"`
	NodeState    string                 `json:"node_state"`
	Released     bool                   `json:"released"`
	EverReleased bool                   `json:"ever_released"`
	ConsoleURL   string                 `json:"console_url,omitempty"`
	Recipe       string                 `json:"recipe,omitempty"`
	Expires      *time.Time             `json:"expires,omitempty"`
	Relogin      bool                   `json:"relogin,omitempty"`
	Created      time.Time              `json:"created"`
	Rotated      time.Time              `json:"rotated"`
}

func credentialView(c pluginCredential, data *pluginCredentialsData) platformCredentialView {
	view := platformCredentialView{Handle: c.handle(), ID: c.ID, Label: c.Label, Kind: c.Kind, Masked: c.Masked, Hosts: c.Hosts, ExtraHosts: c.ExtraHosts,
		Inject: c.Inject, Node: c.Node, Released: c.Released, EverReleased: c.EverReleased, ConsoleURL: c.ConsoleURL, Recipe: c.Recipe, Relogin: c.Relogin, Created: c.Created, Rotated: c.Rotated}
	if !c.Expires.IsZero() {
		expires := c.Expires
		view.Expires = &expires
	}
	switch {
	case c.Node == "":
		view.NodeState = "environment"
	case data.nodeApproved(c.Plugin, c.Node):
		view.NodeState = "approved"
	default:
		view.NodeState = "revoked"
	}
	return view
}

func (s *Server) platformListCredentials(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	if err := s.requireAnyFeature(client, featureSecrets, featureEgress); err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	views := []platformCredentialView{}
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		for _, c := range data.of(client.plugin) {
			views = append(views, credentialView(c, data))
		}
		return nil
	})
	platformReply(w, map[string]any{"credentials": views})
}

func (s *Server) requireAnyFeature(client *platformClient, features ...string) error {
	for _, feature := range features {
		if s.requireFeature(client, feature) == nil {
			return nil
		}
	}
	return s.requireFeature(client, features[0])
}

// platformCredentialID reads the id in the path.
func platformCredentialID(r *http.Request) (string, error) {
	id := r.PathValue("id")
	if !pluginplatform.ValidID(id) {
		return "", pluginplatform.Fail(pluginplatform.CodeBadRequest, "凭据 id 无效")
	}
	return id, nil
}

func (s *Server) platformGetCredential(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	id, err := platformCredentialID(r)
	if err == nil {
		err = s.requireAnyFeature(client, featureSecrets, featureEgress)
	}
	if err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	var view *platformCredentialView
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		if c := data.find(client.plugin, id); c != nil {
			v := credentialView(*c, data)
			view = &v
		}
		return nil
	})
	if view == nil {
		pluginplatform.WriteError(w, pluginplatform.Fail(pluginplatform.CodeNotFound, "没有这个凭据"))
		return
	}
	platformReply(w, view)
}

func (s *Server) platformPutNetworkCredential(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	var input struct {
		Label string `json:"label"`
	}
	id, err := platformCredentialID(r)
	if err == nil {
		err = s.requireFeature(client, featureEgress)
	}
	if err == nil {
		err = platformReadJSON(r, &input)
	}
	if err == nil && (len([]rune(input.Label)) > platformLabelLimit || !printableText(input.Label)) {
		err = pluginplatform.Fail(pluginplatform.CodeBadRequest, "名称过长或含有控制字符")
	}
	var view platformCredentialView
	if err == nil {
		err = s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
			c := data.find(client.plugin, id)
			switch {
			case c != nil && c.Kind != credentialNetwork:
				return pluginplatform.Fail(pluginplatform.CodeConflict, "这个 id 已经是一个密钥")
			case c == nil && len(data.of(client.plugin)) >= pluginCredentialsMax:
				return pluginplatform.Fail(pluginplatform.CodeTooLarge, "凭据过多")
			case c == nil:
				now := time.Now().UTC()
				data.Credentials = append(data.Credentials, pluginCredential{Plugin: client.plugin, ID: id, Label: input.Label, Kind: credentialNetwork, Created: now, Rotated: now, ProfileSalt: newProfileSalt()})
				c = data.find(client.plugin, id)
			default:
				c.Label = input.Label
			}
			view = credentialView(*c, data)
			return nil
		})
	}
	if err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	platformReply(w, view)
}

func (s *Server) platformDeleteCredential(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	id, err := platformCredentialID(r)
	if err == nil {
		err = s.requireAnyFeature(client, featureSecrets, featureEgress)
	}
	if err == nil {
		err = s.removePluginCredential(client.plugin, id)
	}
	if err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	platformReply(w, map[string]bool{"ok": true})
}

// removePluginCredential forgets a credential and its value, and cuts its
// namespace's uplink.
func (s *Server) removePluginCredential(plugin, id string) error {
	var kind, profile string
	// What it is doing ends first.
	s.cancelPlatformOps(plugin, id)
	err := s.updatePluginCredentials(true, func(data *pluginCredentialsData) error {
		c := data.find(plugin, id)
		if c == nil {
			return pluginplatform.Fail(pluginplatform.CodeNotFound, "没有这个凭据")
		}
		kind, profile = c.Kind, c.profileKey()
		data.remove(plugin, id)
		return nil
	}, func() {
		if kind != credentialSecret && kind != credentialOAuth {
			return
		}
		// Under the credentials' lock, as values are stored: a credential
		// added again under the id meanwhile keeps its new value. Only once
		// the credential is gone from the file: a file that cannot be
		// written leaves it listed with its value, and the error says so.
		// Locked, the value stays sealed, unused without its credential,
		// until the vault is next written.
		_ = s.account.withPluginVault(true, func(values *pluginVaultValues) error {
			delete(values.Secrets, pluginplatform.Handle(plugin, id))
			delete(values.OAuth, pluginplatform.Handle(plugin, id))
			return nil
		})
	})
	if err != nil {
		return err
	}
	s.stopAccountNetworkLink(pluginRouteID(plugin, id))
	s.forgetCredentialBrowser(profile)
	s.publishPlatformEvent(plugin, "credential", map[string]string{"handle": pluginplatform.Handle(plugin, id), "change": "revoked"})
	return nil
}

func printableText(text string) bool {
	for _, r := range text {
		if r < 0x20 || r == 0x7f || r >= 0x200b && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return false
		}
	}
	return true
}

// platformSecretInput is what a plugin asks for when it asks the user to
// add or rotate a secret.
type platformSecretInput struct {
	ID     string                 `json:"id"`
	Label  string                 `json:"label"`
	Hint   string                 `json:"hint"`
	Hosts  []string               `json:"hosts"`
	Inject *pluginplatform.Inject `json:"inject"`
	Node   *string                `json:"node"`
	// ConsoleURL is the provider's page where the user manages the key.
	ConsoleURL string `json:"console_url"`
}

func (s *Server) platformRequestSecret(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	var input platformSecretInput
	err := s.requireFeature(client, featureSecrets)
	if err == nil {
		err = platformReadJSON(r, &input)
	}
	var result map[string]any
	if err == nil {
		result, err = s.requestPluginSecret(r.Context(), client.plugin, client.manifest, input)
	}
	if err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	platformReply(w, result)
}

// requestPluginSecret opens the add or rotate window in the workbench and
// waits for the user, then keeps what they entered. It is also how a
// plugin's page asks, through ui/requestSecret.
func (s *Server) requestPluginSecret(ctx context.Context, plugin string, manifest hostbridge.Manifest, input platformSecretInput) (map[string]any, error) {
	return s.requestPluginSecretWith(ctx, plugin, manifest, input, s.askPlatform)
}

// requestPluginSecretWith is requestPluginSecret asking the user with ask.
func (s *Server) requestPluginSecretWith(ctx context.Context, plugin string, manifest hostbridge.Manifest, input platformSecretInput,
	ask func(context.Context, *platformRequest, time.Duration) (platformAnswer, error)) (map[string]any, error) {
	p := manifest.PlatformOf()
	if p == nil || p.Secrets == nil {
		return nil, pluginplatform.Fail(pluginplatform.CodeNotSupported, "插件清单没有声明密钥能力")
	}
	if len([]rune(input.Label)) > platformLabelLimit || len([]rune(input.Hint)) > platformHintLimit || !printableText(input.Label) || !printableText(input.Hint) {
		return nil, pluginplatform.Fail(pluginplatform.CodeBadRequest, "名称或说明过长，或含有控制字符")
	}
	if input.ID != "" && !pluginplatform.ValidID(input.ID) {
		return nil, pluginplatform.Fail(pluginplatform.CodeBadRequest, "凭据 id 无效")
	}
	var existing *pluginCredential
	var nodeApproved bool
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		if input.ID == "" {
			input.ID = nextCredentialID(data, plugin, input.Label)
		}
		if c := data.find(plugin, input.ID); c != nil {
			copied := *c
			existing = &copied
		}
		if input.Node != nil && *input.Node != "" {
			nodeApproved = data.nodeApproved(plugin, *input.Node)
		}
		return nil
	})
	consoleURL, err := checkConsoleURL(input.ConsoleURL)
	if err != nil {
		return nil, err
	}
	request := &platformRequest{Kind: platformRequestSecret, Plugin: plugin, CredentialID: input.ID, Label: input.Label, Hint: input.Hint, GuestVisible: manifest.Kind == hostbridge.KindGuest}
	switch {
	case existing != nil && existing.Kind != credentialSecret:
		return nil, pluginplatform.Fail(pluginplatform.CodeConflict, "这个 id 已经用于别的凭据")
	case existing != nil:
		// Rotation: only a new value. What it may reach stays as the user
		// agreed.
		if input.Hosts != nil && !slices.Equal(input.Hosts, existing.Hosts) || input.Inject != nil && *input.Inject != *existing.Inject ||
			input.Node != nil && *input.Node != existing.Node {
			return nil, pluginplatform.Fail(pluginplatform.CodeBadRequest, "更换密钥时不能修改可发送的网站、注入方式或节点")
		}
		request.Rotate, request.Hosts, request.Inject = true, existing.Hosts, existing.Inject
		// The old value was handed out: the window reminds the user that it
		// stays valid at the provider until revoked there.
		request.EverReleased, request.ConsoleURL = existing.EverReleased, existing.ConsoleURL
		if consoleURL != "" {
			request.ConsoleURL = consoleURL
		}
		if request.Label == "" {
			request.Label = existing.Label
		}
	default:
		hosts, extra, err := platformRequestedHosts(p, input.Hosts)
		if err != nil {
			return nil, err
		}
		if input.Inject == nil {
			return nil, pluginplatform.Fail(pluginplatform.CodeBadRequest, "缺少 inject")
		}
		if err := input.Inject.Check(); err != nil {
			return nil, err
		}
		request.Hosts, request.ExtraHosts, request.Inject = hosts, extra, input.Inject
		if input.Node != nil && *input.Node != "" {
			if !p.Egress {
				return nil, pluginplatform.Fail(pluginplatform.CodeNotSupported, "插件清单没有声明节点出口能力")
			}
			name, err := s.platformNodeName(*input.Node)
			if err != nil {
				return nil, err
			}
			request.Node, request.NodeName, request.NodeNeedsApproval = *input.Node, name, !nodeApproved
		}
	}
	if count := 0; existing == nil {
		_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error { count = len(data.of(plugin)); return nil })
		if count >= pluginCredentialsMax {
			return nil, pluginplatform.Fail(pluginplatform.CodeTooLarge, "凭据过多")
		}
	}
	st := &s.pluginPlatform
	st.mu.Lock()
	if st.windows == nil {
		st.windows = map[string]bool{}
	}
	if st.windows[plugin] {
		st.mu.Unlock()
		return nil, pluginplatform.Fail(pluginplatform.CodeBusy, "这个插件已经打开了一个添加密钥的窗口")
	}
	st.windows[plugin] = true
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		delete(st.windows, plugin)
		st.mu.Unlock()
	}()
	answer, err := ask(ctx, request, platformSecretWindowWait)
	if err != nil {
		return nil, err
	}
	if !answer.Allow {
		return nil, pluginplatform.Fail(pluginplatform.CodeUserCancelled, "用户取消了添加密钥")
	}
	if err := request.checkAccepted(answer); err != nil {
		return nil, err
	}
	saved := pluginCredential{Plugin: plugin, ID: input.ID, Label: answer.Label, Kind: credentialSecret, Hosts: request.Hosts, ExtraHosts: request.ExtraHosts, Inject: request.Inject, Node: request.Node, ConsoleURL: consoleURL}
	if request.NodeNeedsApproval {
		// The user allowed the node in this window.
		_ = s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
			data.approveNode(plugin, saved.Node)
			return nil
		})
	}
	if err := s.storePluginSecret(saved, answer.Value); err != nil {
		return nil, err
	}
	if existing == nil {
		s.logExtraHosts(saved, "extra_host_approved", saved.ExtraHosts)
	}
	return map[string]any{"handle": saved.handle(), "created": existing == nil}, nil
}

// platformRequestedHosts reads the hosts a plugin asks a credential may be
// sent to: the same rules for all, and those outside the declaration
// listed apart for the user to approve one by one.
func platformRequestedHosts(p *hostbridge.Platform, requested []string) (hosts, extra []string, err error) {
	patterns, ok := pluginplatform.ParsePatterns(requested, pluginplatform.MaxSecretHosts)
	if !ok {
		return nil, nil, pluginplatform.Fail(pluginplatform.CodeBadRequest, fmt.Sprintf("hosts 必须是 1 到 %d 个不重复的域名规则；不能是 IP 地址、本地名称或公共后缀", pluginplatform.MaxSecretHosts))
	}
	outside, err := pluginplatform.ExtraHosts(p.SecretHosts(), patterns)
	if err != nil {
		return nil, nil, err
	}
	return pluginplatform.PatternStrings(patterns), pluginplatform.PatternStrings(outside), nil
}

// logExtraHosts records hosts beyond the declaration the user approved or
// withdrew.
func (s *Server) logExtraHosts(c pluginCredential, action string, hosts []string) {
	for _, host := range hosts {
		s.logPluginVaultUsage(pluginVaultUsage{Plugin: c.Plugin, Handle: c.handle(), Action: action, Host: host})
	}
}

// storePluginSecret keeps a secret the user entered: a new one with its
// hosts, rule and node, or a new value for one that exists, which takes back
// a release. It never records a node approval.
func (s *Server) storePluginSecret(c pluginCredential, value string) error {
	if value == "" || len(value) > platformSecretValueLimit || strings.ContainsAny(value, "\x00\r\n") {
		return pluginplatform.Fail(pluginplatform.CodeBadRequest, "密钥不能为空、不能超过 16 KiB，也不能含有换行")
	}
	if _, installed := s.platformManifestOf(c.Plugin); !installed {
		return pluginplatform.Fail(pluginplatform.CodeNotFound, "插件已卸载，密钥没有保存")
	}
	handle := c.handle()
	rotated := false
	// Checked and stored under the credentials' lock: a sign-in or network
	// credential that took the id meanwhile keeps its value.
	err := s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
		now := time.Now().UTC()
		existing := data.find(c.Plugin, c.ID)
		if existing != nil && existing.Kind != credentialSecret {
			return pluginplatform.Fail(pluginplatform.CodeConflict, "这个 id 已经用于别的凭据，密钥没有保存")
		}
		err := s.account.withPluginVault(true, func(values *pluginVaultValues) error {
			values.Secrets[handle] = value
			return nil
		})
		if errors.Is(err, errPluginSecretsLocked) {
			return pluginplatform.Fail(pluginplatform.CodeVaultLocked, "Cage 已锁定，解锁后才能保存密钥")
		}
		if err != nil {
			return err
		}
		if existing != nil {
			// A new value: neither released nor ever handed out.
			existing.Masked, existing.Rotated, existing.Released, existing.EverReleased = maskSecret(value), now, false, false
			if c.ConsoleURL != "" {
				existing.ConsoleURL = c.ConsoleURL
			}
			if c.Label != "" {
				existing.Label = c.Label
			}
			rotated = true
			return nil
		}
		c.Masked, c.Created, c.Rotated, c.ProfileSalt = maskSecret(value), now, now, newProfileSalt()
		data.Credentials = append(data.Credentials, c)
		return nil
	})
	if err != nil {
		return err
	}
	if rotated {
		s.publishPlatformEvent(c.Plugin, "credential", map[string]string{"handle": handle, "change": "rotated"})
	}
	return nil
}

// checkConsoleURL reads the provider's console address a plugin offers:
// https to a public name, without user information. It is only ever opened
// in the user's own browser, by the user.
func checkConsoleURL(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	u, _, _, err := pluginplatform.CheckURL(raw)
	if err != nil {
		return "", pluginplatform.Fail(pluginplatform.CodeBadRequest, "console_url 必须是公开域名的 https 地址，不能带用户名或密码")
	}
	return u.String(), nil
}

// nextCredentialID is a free id made from the label.
func nextCredentialID(data *pluginCredentialsData, plugin, label string) string {
	var slug []rune
	for _, r := range strings.ToLower(label) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			slug = append(slug, r)
		case len(slug) > 0 && slug[len(slug)-1] != '-':
			slug = append(slug, '-')
		}
	}
	base := strings.Trim(string(slug), "-")
	if len(base) > 40 {
		base = strings.Trim(base[:40], "-")
	}
	if base == "" {
		base = "secret"
	}
	for n := 1; ; n++ {
		id := fmt.Sprintf("%s-%d", base, n)
		if data.find(plugin, id) == nil {
			return id
		}
	}
}

func (s *Server) platformRelease(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	id, err := platformCredentialID(r)
	if err == nil {
		err = s.requireFeature(client, featureRelease)
	}
	var value string
	if err == nil {
		value, err = s.releasePluginSecret(r.Context(), client, id)
	}
	if err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	platformReply(w, map[string]string{"handle": pluginplatform.Handle(client.plugin, id), "value": value})
}

func (s *Server) releasePluginSecret(ctx context.Context, client *platformClient, id string) (string, error) {
	var c *pluginCredential
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		if found := data.find(client.plugin, id); found != nil && found.carriesValue() {
			copied := *found
			c = &copied
		}
		return nil
	})
	if c == nil {
		return "", pluginplatform.Fail(pluginplatform.CodeNotFound, "没有这个密钥")
	}
	handle := c.handle()
	// A sign-in gives its access token only, refreshed when due; its
	// refresh token stays here.
	current := func() (string, error) {
		if c.Kind == credentialOAuth {
			return s.oauthAccessToken(ctx, client.manifest, *c, false, "")
		}
		return s.pluginSecretValue(handle)
	}
	value, err := current()
	if err != nil {
		return "", err
	}
	if !c.Released {
		answer, err := s.askPlatform(ctx, &platformRequest{Kind: platformRequestRelease, Plugin: client.plugin, CredentialID: id, Label: c.Label,
			Hosts: c.Hosts, GuestVisible: client.manifest.Kind == hostbridge.KindGuest}, platformApprovalWait)
		if err != nil {
			return "", err
		}
		if !answer.Allow {
			s.logPluginVaultUsage(pluginVaultUsage{Plugin: client.plugin, Handle: handle, Action: "release", Code: pluginplatform.CodeUserDenied})
			return "", pluginplatform.Fail(pluginplatform.CodeUserDenied, "用户拒绝交出这个密钥")
		}
		err = s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
			found := data.find(client.plugin, id)
			if found == nil {
				return pluginplatform.Fail(pluginplatform.CodeNotFound, "没有这个密钥")
			}
			found.Released, found.EverReleased = true, true
			return nil
		})
		if err != nil {
			return "", err
		}
		s.publishPlatformEvent(client.plugin, "credential", map[string]string{"handle": handle, "change": "released"})
		// The value may have been rotated while the user decided.
		if value, err = current(); err != nil {
			return "", err
		}
	}
	s.logPluginVaultUsage(pluginVaultUsage{Plugin: client.plugin, Handle: handle, Action: "release"})
	return value, nil
}

// pluginSecretValue reads one value from the vault.
func (s *Server) pluginSecretValue(handle string) (string, error) {
	var value string
	err := s.account.withPluginVault(false, func(values *pluginVaultValues) error {
		value = values.Secrets[handle]
		return nil
	})
	if errors.Is(err, errPluginSecretsLocked) {
		return "", pluginplatform.Fail(pluginplatform.CodeVaultLocked, "Cage 已锁定，解锁后才能使用密钥")
	}
	if err != nil {
		diagnostics.Log("warn", "plugin-platform", "vault read failed")
		return "", pluginplatform.Fail(pluginplatform.CodeInternal, "无法读取密钥库")
	}
	if value == "" {
		return "", pluginplatform.Fail(pluginplatform.CodeNotFound, "这个密钥没有值，请重新添加")
	}
	return value, nil
}

// pluginRedactions are every platform and settings secret, for redacting
// what plugins return. Nothing is read while Cage is locked, and then
// nothing can have been sent either; values a plugin was given earlier may
// still be returned, which the lock cannot help.
func (s *Server) pluginRedactions() []pluginplatform.Secret {
	var secrets []pluginplatform.Secret
	_ = s.account.withPluginVault(false, func(values *pluginVaultValues) error {
		for handle, value := range values.Secrets {
			secrets = append(secrets, pluginplatform.Secret{Value: value, Placeholder: pluginplatform.Placeholder(handle)})
		}
		for handle, tokens := range values.OAuth {
			if tokens.Refresh != "" {
				secrets = append(secrets, pluginplatform.Secret{Value: tokens.Refresh, Placeholder: pluginplatform.Placeholder(handle + "#refresh")})
			}
		}
		for plugin, settings := range values.Settings {
			for id, value := range settings {
				secrets = append(secrets, pluginplatform.Secret{Value: value, Placeholder: pluginplatform.Placeholder(plugin + "/setting." + id)})
			}
		}
		return nil
	})
	return pluginplatform.Redactions(secrets)
}

// redactPluginOutput replaces vault values in text a plugin returned. The
// list is read again whenever the vault file changes, so a secret added a
// moment ago is covered; while Cage is locked nothing is kept in memory and
// nothing is redacted (nothing can have been sent meanwhile either).
func (s *Server) redactPluginOutput(text string) string {
	if len(text) < pluginplatform.MinRedacted {
		return text
	}
	return pluginplatform.RedactPrepared(text, s.cachedPluginRedactions())
}

func (s *Server) cachedPluginRedactions() []pluginplatform.Secret {
	epoch, unlocked := s.account.access()
	if !unlocked {
		return nil
	}
	info, err := os.Stat(filepath.Join(s.profile, pluginVaultFile))
	if err != nil {
		return nil
	}
	stamp := fmt.Sprintf("%d/%d", info.ModTime().UnixNano(), info.Size())
	p := &s.pluginPlatform
	p.mu.Lock()
	if p.redactStamp == stamp && p.redactEpoch == epoch {
		secrets := p.redactions
		p.mu.Unlock()
		return secrets
	}
	p.mu.Unlock()
	secrets := s.pluginRedactions()
	p.mu.Lock()
	p.redactStamp, p.redactEpoch, p.redactions = stamp, epoch, secrets
	p.mu.Unlock()
	// Forgotten as soon as Cage locks.
	if epoch != nil {
		context.AfterFunc(epoch, func() {
			p.mu.Lock()
			if p.redactEpoch == epoch {
				p.redactions, p.redactStamp, p.redactEpoch = nil, "", nil
			}
			p.mu.Unlock()
		})
	}
	return secrets
}

// guestPluginForwardFlags are the extra SSH options of a plugin's session
// that forwards the platform socket.
func guestPluginForwardFlags(forward string) []string {
	if forward == "" {
		return nil
	}
	return []string{"-o", "ExitOnForwardFailure=yes", "-R", forward}
}

// guestPluginSocketGlob matches the sockets earlier runs of the plugin left.
func guestPluginSocketGlob(name string) string {
	return path.Join(platformGuestSocketDir, platformGuestSocketPrefix+guestPluginFolder(name)+".")
}
