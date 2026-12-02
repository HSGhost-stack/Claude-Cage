package workbench

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

// Sign-in to a provider's subscription, run by Cage: the plugin declares the
// OAuth recipe as data, Cage opens the authorize page in the credential's
// own profile of the browser in the environment (through the credential's
// namespace when it is bound to a node), takes the redirect on the recipe's
// loopback port there, exchanges the code on this computer with the PKCE
// verifier that never leaves it, and keeps the access and refresh tokens in
// the vault. The plugin
// gets a handle and uses the token through inject-send; the refresh token
// never leaves this computer, and the access token reaches the environment
// only through an approved release.
const (
	credentialOAuth        = "oauth"
	platformRequestOAuth   = "oauth"
	featureOAuth           = "oauth"
	platformLoginWait      = 10 * time.Minute
	oauthRefreshAhead      = 60 * time.Second
	oauthTokenLimit        = 1 << 20
	oauthRetryBodyLimit    = 16 << 20
	codeReloginRequired    = pluginplatform.CodeReloginRequired
	oauthCallbackPageTitle = "登录完成"
)

// pluginOAuthTokens is what the vault keeps of a sign-in beside the access
// token, which is in Secrets like any secret.
type pluginOAuthTokens struct {
	Refresh string `json:"refresh,omitempty"`
}

type oauthLoginInput struct {
	Recipe string `json:"recipe"`
	// InlineRecipe is a recipe sent with the request instead of declared:
	// the same fields and rules as platform.oauth, with its hosts shown to
	// the user as outside the declaration.
	InlineRecipe *hostbridge.OAuthRecipe `json:"inline_recipe"`
	// ConsoleURL is the provider's page where the user manages the sign-in.
	ConsoleURL string                 `json:"console_url"`
	ID         string                 `json:"id"`
	Label      string                 `json:"label"`
	Hosts      []string               `json:"hosts"`
	Inject     *pluginplatform.Inject `json:"inject"`
	Node       *string                `json:"node"`
}

// oauthState is a sign-in started for a plugin, its PKCE verifier and the
// state that must come back.
type oauthState struct {
	verifier string
	state    string
	redirect string
}

func randomURLToken(size int) string {
	raw := make([]byte, size)
	_, _ = rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// oauthAuthorizeURL is the page the user signs in on.
func oauthAuthorizeURL(recipe hostbridge.OAuthRecipe, flow oauthState) string {
	u, _ := url.Parse(recipe.AuthorizeURL)
	q := u.Query()
	for name, value := range recipe.AuthorizeParams {
		q.Set(name, value)
	}
	q.Set("response_type", "code")
	q.Set("client_id", recipe.ClientID)
	q.Set("redirect_uri", flow.redirect)
	q.Set("state", flow.state)
	if len(recipe.Scopes) > 0 {
		q.Set("scope", strings.Join(recipe.Scopes, " "))
	}
	if recipe.UsesPKCE() {
		sum := sha256.Sum256([]byte(flow.verifier))
		q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
		q.Set("code_challenge_method", "S256")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// oauthRecipeKey names a recipe as the user approved it: a changed recipe
// is shown again.
func oauthRecipeKey(recipe hostbridge.OAuthRecipe) string {
	data, _ := json.Marshal(recipe)
	sum := sha256.Sum256(data)
	return recipe.ID + "@" + hex.EncodeToString(sum[:])[:12]
}

func oauthVendorHosts(recipe hostbridge.OAuthRecipe) []string {
	var hosts []string
	for _, raw := range []string{recipe.AuthorizeURL, recipe.TokenURL} {
		if _, host, _, err := pluginplatform.CheckURL(raw); err == nil && !containsString(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func (s *Server) platformOAuthLogin(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	var input oauthLoginInput
	err := s.requireFeature(client, featureOAuth)
	if err == nil {
		err = platformReadJSON(r, &input)
	}
	var result map[string]any
	if err == nil {
		result, err = s.oauthLogin(r.Context(), client, input)
	}
	if err != nil {
		pluginplatform.WriteError(w, err)
		return
	}
	platformReply(w, result)
}

func (s *Server) oauthLogin(ctx context.Context, client *platformClient, input oauthLoginInput) (map[string]any, error) {
	p := client.manifest.PlatformOf()
	recipe, inline, err := s.loginRecipe(client, input)
	if err != nil {
		return nil, err
	}
	if input.ID != "" && !pluginplatform.ValidID(input.ID) {
		return nil, pluginplatform.Fail(pluginplatform.CodeBadRequest, "凭据 id 无效")
	}
	if len([]rune(input.Label)) > platformLabelLimit || !printableText(input.Label) {
		return nil, pluginplatform.Fail(pluginplatform.CodeBadRequest, "名称过长或含有控制字符")
	}
	plugin := client.plugin
	var existing *pluginCredential
	var nodeApproved, recipeKnown bool
	key := oauthRecipeKey(recipe)
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		if input.ID == "" {
			label := input.Label
			if label == "" {
				label = recipe.ID
			}
			input.ID = nextCredentialID(data, plugin, label)
		}
		if c := data.find(plugin, input.ID); c != nil {
			copied := *c
			existing = &copied
		}
		node := ""
		if input.Node != nil {
			node = *input.Node
		} else if existing != nil {
			node = existing.Node
		}
		nodeApproved = node == "" || data.nodeApproved(plugin, node)
		recipeKnown = containsString(data.OAuth[plugin], key)
		return nil
	})
	// Ends when the plugin is uninstalled, the credential revoked, or bound
	// to another way out.
	ctx, done := s.trackPlatformOp(ctx, plugin, input.ID)
	defer done()
	request := &platformRequest{Kind: platformRequestOAuth, Plugin: plugin, CredentialID: input.ID, Label: input.Label,
		Recipe: recipe.Title, VendorHosts: oauthVendorHosts(recipe), FirstLogin: !recipeKnown, VendorOutside: inline}
	if inline {
		request.ClientID = recipe.ClientID
	}
	consoleURL, err := checkConsoleURL(input.ConsoleURL)
	if err != nil {
		return nil, err
	}
	request.GuestVisible = client.manifest.Kind == hostbridge.KindGuest
	saved := pluginCredential{Plugin: plugin, ID: input.ID, Label: input.Label, Kind: credentialOAuth, Recipe: recipe.ID, ConsoleURL: consoleURL}
	if inline {
		copied := recipe
		saved.InlineRecipe = &copied
	}
	switch {
	case existing != nil && (existing.Kind != credentialOAuth || existing.Recipe != recipe.ID || (existing.InlineRecipe != nil) != inline):
		return nil, pluginplatform.Fail(pluginplatform.CodeConflict, "这个 id 已经用于别的凭据")
	case existing != nil:
		// Signing in again: what the tokens may reach stays as agreed.
		if input.Hosts != nil && !equalStrings(input.Hosts, existing.Hosts) || input.Inject != nil && *input.Inject != *existing.Inject ||
			input.Node != nil && *input.Node != existing.Node {
			return nil, pluginplatform.Fail(pluginplatform.CodeBadRequest, "重新登录时不能修改可发送的网站、注入方式或节点")
		}
		saved.Hosts, saved.ExtraHosts, saved.Inject, saved.Node, saved.ProfileSalt, request.Rotate = existing.Hosts, existing.ExtraHosts, existing.Inject, existing.Node, existing.ProfileSalt, true
		request.EverReleased, request.ConsoleURL = existing.EverReleased, existing.ConsoleURL
		if consoleURL != "" {
			request.ConsoleURL = consoleURL
		}
		if saved.ProfileSalt == "" {
			// A credential from before profiles were salted: the profile kept
			// under its old name goes.
			saved.ProfileSalt = newProfileSalt()
			s.forgetCredentialBrowser(pluginRouteID(plugin, saved.ID))
		}
		if saved.Label == "" {
			saved.Label = existing.Label
		}
	default:
		hosts, extra, err := platformRequestedHosts(p, input.Hosts)
		if err != nil {
			return nil, err
		}
		inject := input.Inject
		if inject == nil {
			inject = &pluginplatform.Inject{Type: pluginplatform.InjectHeader, Name: "Authorization", Prefix: "Bearer "}
		}
		if err := inject.Check(); err != nil {
			return nil, err
		}
		saved.Hosts, saved.ExtraHosts, saved.Inject, saved.ProfileSalt = hosts, extra, inject, newProfileSalt()
		request.ExtraHosts = extra
		if input.Node != nil {
			saved.Node = *input.Node
		}
	}
	request.Hosts, request.Inject = saved.Hosts, saved.Inject
	if saved.Node != "" {
		if !p.Egress {
			return nil, pluginplatform.Fail(pluginplatform.CodeNotSupported, "插件清单没有声明节点出口能力")
		}
		name, err := s.platformNodeName(saved.Node)
		if err != nil {
			return nil, err
		}
		request.Node, request.NodeName, request.NodeNeedsApproval = saved.Node, name, !nodeApproved
	}
	st := &s.pluginPlatform
	st.mu.Lock()
	if st.windows == nil {
		st.windows = map[string]bool{}
	}
	if st.windows[plugin] {
		st.mu.Unlock()
		return nil, pluginplatform.Fail(pluginplatform.CodeBusy, "这个插件已经打开了一个添加密钥或登录的窗口")
	}
	st.windows[plugin] = true
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		delete(st.windows, plugin)
		st.mu.Unlock()
	}()
	usage := pluginVaultUsage{Plugin: plugin, Handle: saved.handle(), Action: "oauth_login", Node: saved.Node}
	answer, err := s.askPlatform(ctx, request, platformApprovalWait)
	if err != nil {
		return nil, err
	}
	if !answer.Allow {
		return nil, pluginplatform.Fail(pluginplatform.CodeUserCancelled, "用户取消了登录")
	}
	if err := request.checkAccepted(answer); err != nil {
		return nil, err
	}
	if answer.Label != "" {
		saved.Label = answer.Label
	}
	if request.NodeNeedsApproval {
		// The user allowed the node in this window; the sign-in uses it next.
		_ = s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
			data.approveNode(plugin, saved.Node)
			return nil
		})
	} else if err := s.requireNodeApproved(plugin, saved.Node); err != nil {
		// The node was taken back while the window was open.
		return nil, err
	}
	tokens, err := s.runOAuthFlow(ctx, recipe, plugin, saved)
	if err != nil {
		usage.Code = pluginplatform.AsError(err).Code
		s.logPluginVaultUsage(usage)
		return nil, err
	}
	if err := s.storeOAuthTokens(saved, tokens, key, existing != nil); err != nil {
		return nil, err
	}
	s.logPluginVaultUsage(usage)
	if existing == nil {
		s.logExtraHosts(saved, "extra_host_approved", saved.ExtraHosts)
	}
	return map[string]any{"handle": saved.handle(), "created": existing == nil}, nil
}

// loginRecipe is the recipe a sign-in uses: one the manifest declares, or
// one sent with the request, which must pass the same checks and may not
// take a declared recipe's id. inline says it was sent.
func (s *Server) loginRecipe(client *platformClient, input oauthLoginInput) (hostbridge.OAuthRecipe, bool, error) {
	p := client.manifest.PlatformOf()
	if input.InlineRecipe == nil {
		recipe, ok := p.OAuthRecipe(input.Recipe)
		if !ok {
			// Signing in again with a recipe sent the first time.
			var stored *hostbridge.OAuthRecipe
			if input.ID != "" {
				_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
					if c := data.find(client.plugin, input.ID); c != nil && c.InlineRecipe != nil && c.Recipe == input.Recipe {
						copied := *c.InlineRecipe
						stored = &copied
					}
					return nil
				})
			}
			if stored == nil {
				return hostbridge.OAuthRecipe{}, false, pluginplatform.Fail(pluginplatform.CodeNotFound, "插件清单里没有这个登录方式，请求里也没有带上")
			}
			return *stored, true, nil
		}
		return recipe, false, nil
	}
	recipe := *input.InlineRecipe
	if input.Recipe != "" && input.Recipe != recipe.ID {
		return hostbridge.OAuthRecipe{}, false, pluginplatform.Fail(pluginplatform.CodeBadRequest, "recipe 与 inline_recipe.id 不一致")
	}
	if _, declared := p.OAuthRecipe(recipe.ID); declared {
		return hostbridge.OAuthRecipe{}, false, pluginplatform.Fail(pluginplatform.CodeConflict, "插件清单里已有同名的登录方式")
	}
	if err := hostbridge.CheckOAuthRecipe(recipe); err != nil {
		return hostbridge.OAuthRecipe{}, false, pluginplatform.Fail(pluginplatform.CodeBadRequest, err.Error())
	}
	return recipe, true, nil
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// oauthTokenReply is the token endpoint's answer.
type oauthTokenReply struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    any    `json:"expires_in"`
	TokenType    string `json:"token_type"`
}

func (t oauthTokenReply) expiry(now time.Time) time.Time {
	var seconds float64
	switch v := t.ExpiresIn.(type) {
	case float64:
		seconds = v
	case string:
		seconds, _ = strconv.ParseFloat(v, 64)
	}
	if seconds <= 0 || seconds > 10*365*24*3600 {
		return time.Time{}
	}
	return now.Add(time.Duration(seconds) * time.Second).UTC()
}

// runOAuthFlow opens the sign-in page in the credential's browser in the
// environment, waits there for the redirect, and exchanges the code here,
// through the credential's route. A bound credential does all of it inside
// its namespace; there is no other way.
func (s *Server) runOAuthFlow(ctx context.Context, recipe hostbridge.OAuthRecipe, plugin string, c pluginCredential) (oauthTokenReply, error) {
	route := ""
	if c.Node != "" {
		route = pluginRouteID(plugin, c.ID)
		if err := s.prepareCredentialRoute(ctx, plugin, route, c.Node); err != nil {
			return oauthTokenReply{}, err
		}
	}
	flow := oauthState{verifier: randomURLToken(48), state: randomURLToken(24)}
	wait, cancel := context.WithTimeout(ctx, platformLoginWait)
	defer cancel()
	port, callbacks, err := s.startOAuthCallback(wait, route, recipe, stateHash(flow.state))
	if err != nil {
		return oauthTokenReply{}, err
	}
	flow.redirect = "http://" + recipe.Redirect.Host + ":" + strconv.Itoa(port) + recipe.Redirect.Path
	if err := s.openCredentialBrowser(ctx, plugin, c, oauthAuthorizeURL(recipe, flow)); err != nil {
		return oauthTokenReply{}, err
	}
	var callback oauthCallback
	select {
	case got, ok := <-callbacks:
		if !ok {
			return oauthTokenReply{}, pluginplatform.Fail(pluginplatform.CodeApprovalTimeout, "等待登录超时")
		}
		callback = got
	case <-wait.Done():
		if ctx.Err() != nil {
			return oauthTokenReply{}, pluginplatform.Fail(pluginplatform.CodeApprovalTimeout, "登录已取消")
		}
		return oauthTokenReply{}, pluginplatform.Fail(pluginplatform.CodeApprovalTimeout, "等待登录超时")
	}
	// The listener keeps only the matching state; this computer checks it
	// again before the code is used.
	if !sameState(callback.State, flow.state) {
		return oauthTokenReply{}, pluginplatform.Fail(pluginplatform.CodeUserDenied, "登录回调的状态不匹配，请重新登录")
	}
	if callback.Error != "" || callback.Code == "" {
		return oauthTokenReply{}, pluginplatform.Fail(pluginplatform.CodeUserDenied, "登录没有完成："+truncateText(callback.Error, 80))
	}
	// The node may have been taken back while the user signed in: then the
	// code is not exchanged at all.
	if err := s.requireNodeApproved(plugin, c.Node); err != nil {
		return oauthTokenReply{}, err
	}
	if !recipe.UsesPKCE() {
		return oauthTokenReply{}, pluginplatform.Fail(pluginplatform.CodeBadRequest, "登录方式必须使用 PKCE")
	}
	fields := map[string]string{"grant_type": "authorization_code", "code": callback.Code, "redirect_uri": flow.redirect, "client_id": recipe.ClientID}
	if recipe.UsesPKCE() {
		fields["code_verifier"] = flow.verifier
	}
	if recipe.TokenFormat == "json" {
		fields["state"] = flow.state
	}
	reply, status, err := s.oauthTokenRequest(ctx, recipe, c.Node, fields)
	if err != nil {
		return oauthTokenReply{}, err
	}
	if status/100 != 2 || reply.AccessToken == "" {
		return oauthTokenReply{}, pluginplatform.Fail(pluginplatform.CodeUserDenied, fmt.Sprintf("服务商没有发放令牌（HTTP %d），请重新登录", status))
	}
	return reply, nil
}

func truncateText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}

// oauthTokenRequest posts to the token endpoint through the credential's
// route, never another way out.
func (s *Server) oauthTokenRequest(ctx context.Context, recipe hostbridge.OAuthRecipe, node string, fields map[string]string) (oauthTokenReply, int, error) {
	if recipe.ClientSecret != "" {
		fields["client_secret"] = recipe.ClientSecret
	}
	var body []byte
	contentType := "application/x-www-form-urlencoded"
	if recipe.TokenFormat == "json" {
		body, _ = json.Marshal(fields)
		contentType = "application/json"
	} else {
		form := url.Values{}
		for name, value := range fields {
			form.Set(name, value)
		}
		body = []byte(form.Encode())
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	route, err := s.platformRouteFor(ctx, node)
	if err != nil {
		s.recordPlatformNodeHealth(node, false)
		return oauthTokenReply{}, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, recipe.TokenURL, bytes.NewReader(body))
	if err != nil {
		return oauthTokenReply{}, 0, pluginplatform.Fail(pluginplatform.CodeInternal, "令牌地址无效")
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	resp, err := s.platformTransport(route).RoundTrip(req)
	if err != nil {
		if failure, ok := errors.AsType[*pluginplatform.Error](err); ok {
			return oauthTokenReply{}, 0, failure
		}
		return oauthTokenReply{}, 0, pluginplatform.Fail(pluginplatform.CodeUpstreamUnreachable, "无法连接到登录服务")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, oauthTokenLimit))
	var reply oauthTokenReply
	if err != nil || (resp.StatusCode/100 == 2 && json.Unmarshal(data, &reply) != nil) {
		return oauthTokenReply{}, resp.StatusCode, pluginplatform.Fail(pluginplatform.CodeUpstreamUnreachable, "登录服务的回应无效")
	}
	if len(reply.AccessToken) > platformSecretValueLimit || strings.ContainsAny(reply.AccessToken+reply.RefreshToken, "\x00\r\n") || len(reply.RefreshToken) > platformSecretValueLimit {
		return oauthTokenReply{}, resp.StatusCode, pluginplatform.Fail(pluginplatform.CodeUpstreamUnreachable, "登录服务发放的令牌无效")
	}
	return reply, resp.StatusCode, nil
}

// storeOAuthTokens keeps a sign-in: the access token as the credential's
// value, the refresh token beside it, the expiry in the metadata.
// Storing never records a node approval: that is the user's answer in a
// window, recorded when given.
func (s *Server) storeOAuthTokens(c pluginCredential, tokens oauthTokenReply, recipeKey string, expectExisting bool) error {
	handle := c.handle()
	if _, installed := s.platformManifestOf(c.Plugin); !installed {
		return pluginplatform.Fail(pluginplatform.CodeNotFound, "插件已卸载，登录没有保存")
	}
	now := time.Now().UTC()
	rotated := false
	// Checked and stored under the credentials' lock, so a revoke, a
	// withdrawn node or a rebind meanwhile discards the tokens instead.
	err := s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
		existing := data.find(c.Plugin, c.ID)
		switch {
		case expectExisting && existing == nil:
			return pluginplatform.Fail(pluginplatform.CodeNotFound, "凭据已被撤销，登录没有保存")
		case existing != nil && (existing.Kind != credentialOAuth || existing.Recipe != c.Recipe):
			// Another flow took the id meanwhile, as a secret request: the
			// value the user entered there is never overwritten.
			return pluginplatform.Fail(pluginplatform.CodeConflict, "这个 id 已经用于别的凭据，登录没有保存")
		case existing != nil && existing.Node != c.Node:
			return pluginplatform.Fail(pluginplatform.CodeNodeNotApproved, "凭据改绑了出口，经原出口得到的登录没有保存")
		case c.Node != "" && !data.nodeApproved(c.Plugin, c.Node):
			return pluginplatform.Fail(pluginplatform.CodeNodeNotApproved, "用户收回了这个节点，登录没有保存")
		}
		err := s.account.withPluginVault(true, func(values *pluginVaultValues) error {
			values.Secrets[handle] = tokens.AccessToken
			previous := values.OAuth[handle]
			if tokens.RefreshToken != "" {
				previous.Refresh = tokens.RefreshToken
			}
			values.OAuth[handle] = previous
			return nil
		})
		if errors.Is(err, errPluginSecretsLocked) {
			return pluginplatform.Fail(pluginplatform.CodeVaultLocked, "Cage 已锁定，解锁后才能保存登录")
		}
		if err != nil {
			return err
		}
		if existing != nil {
			existing.Masked, existing.Rotated, existing.Expires, existing.Released, existing.Relogin = maskSecret(tokens.AccessToken), now, tokens.expiry(now), false, false
			// Signing in again replaces what was handed out, through a window
			// that reminded the user; a refresh does not, as the access token
			// handed out may still be valid.
			if recipeKey != "" {
				existing.EverReleased = false
			}
			if c.InlineRecipe != nil {
				existing.InlineRecipe = c.InlineRecipe
			}
			if existing.ProfileSalt == "" {
				existing.ProfileSalt = c.ProfileSalt
			}
			if c.ConsoleURL != "" {
				existing.ConsoleURL = c.ConsoleURL
			}
			if c.Label != "" {
				existing.Label = c.Label
			}
			rotated = true
		} else {
			c.Masked, c.Created, c.Rotated, c.Expires = maskSecret(tokens.AccessToken), now, now, tokens.expiry(now)
			// The profile the sign-in just used.
			if c.ProfileSalt == "" {
				c.ProfileSalt = newProfileSalt()
			}
			data.Credentials = append(data.Credentials, c)
		}
		if recipeKey != "" {
			if data.OAuth == nil {
				data.OAuth = map[string][]string{}
			}
			if !containsString(data.OAuth[c.Plugin], recipeKey) {
				data.OAuth[c.Plugin] = append(data.OAuth[c.Plugin], recipeKey)
			}
		}
		return nil
	})
	if err == nil && rotated {
		s.publishPlatformEvent(c.Plugin, "credential", map[string]string{"handle": handle, "change": "rotated"})
	}
	return err
}

func (p *pluginPlatformState) refreshLock(handle string) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refreshing == nil {
		p.refreshing = map[string]*sync.Mutex{}
	}
	lock := p.refreshing[handle]
	if lock == nil {
		lock = &sync.Mutex{}
		p.refreshing[handle] = lock
	}
	return lock
}

// oauthAccessToken is a usable access token of a sign-in: the one kept, or
// a fresh one when it is about to expire, or when force says the provider
// refused it. Refreshing happens here, through the credential's route.
func (s *Server) oauthAccessToken(ctx context.Context, manifest hostbridge.Manifest, c pluginCredential, force bool, seen string) (string, error) {
	handle := c.handle()
	lock := s.pluginPlatform.refreshLock(handle)
	lock.Lock()
	defer lock.Unlock()
	// Another call may have refreshed while this one waited.
	var current pluginCredential
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		if found := data.find(c.Plugin, c.ID); found != nil {
			current = *found
		}
		return nil
	})
	if current.ID == "" {
		return "", pluginplatform.Fail(pluginplatform.CodeNotFound, "没有这个凭据")
	}
	// Every use of the credential's route needs the node allowed, as for
	// inject-send: a refresh, and a release that may refresh.
	if err := s.requireNodeApproved(current.Plugin, current.Node); err != nil {
		return "", err
	}
	value, err := s.pluginSecretValue(handle)
	if err != nil {
		return "", err
	}
	due := !current.Expires.IsZero() && time.Until(current.Expires) < oauthRefreshAhead
	if !due && !(force && value == seen) {
		return value, nil
	}
	recipe, ok := manifest.PlatformOf().OAuthRecipe(current.Recipe)
	if current.InlineRecipe != nil {
		recipe, ok = *current.InlineRecipe, true
	}
	if !ok {
		return "", s.oauthReloginNeeded(current, "插件不再提供这个登录方式")
	}
	var refresh string
	_ = s.account.withPluginVault(false, func(values *pluginVaultValues) error {
		refresh = values.OAuth[handle].Refresh
		return nil
	})
	if refresh == "" {
		return "", s.oauthReloginNeeded(current, "登录已过期，请重新登录")
	}
	usage := pluginVaultUsage{Plugin: c.Plugin, Handle: handle, Action: "oauth_refresh", Node: current.Node}
	reply, status, err := s.oauthTokenRequest(ctx, recipe, current.Node, map[string]string{"grant_type": "refresh_token", "refresh_token": refresh, "client_id": recipe.ClientID})
	if err != nil {
		usage.Code = pluginplatform.AsError(err).Code
		s.logPluginVaultUsage(usage)
		return "", err
	}
	usage.Status = status
	if status/100 != 2 || reply.AccessToken == "" {
		usage.Code = codeReloginRequired
		s.logPluginVaultUsage(usage)
		return "", s.oauthReloginNeeded(current, "登录已失效，请重新登录")
	}
	s.logPluginVaultUsage(usage)
	if err := s.storeOAuthTokens(current, reply, "", true); err != nil {
		return "", err
	}
	return reply.AccessToken, nil
}

// requireNodeApproved refuses a node the user has not allowed the plugin.
func (s *Server) requireNodeApproved(plugin, node string) error {
	if node == "" {
		return nil
	}
	approved := false
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		approved = data.nodeApproved(plugin, node)
		return nil
	})
	if !approved {
		return pluginplatform.Fail(pluginplatform.CodeNodeNotApproved, "用户还没有允许这个插件使用这个节点")
	}
	return nil
}

// oauthReloginNeeded marks the credential and tells its plugin.
func (s *Server) oauthReloginNeeded(c pluginCredential, message string) error {
	_ = s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
		if found := data.find(c.Plugin, c.ID); found != nil {
			found.Relogin = true
		}
		return nil
	})
	s.publishPlatformEvent(c.Plugin, "credential", map[string]string{"handle": c.handle(), "change": codeReloginRequired})
	return pluginplatform.Fail(codeReloginRequired, message)
}
