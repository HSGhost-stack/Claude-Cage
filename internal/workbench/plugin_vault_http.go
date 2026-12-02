package workbench

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

// The 「密钥」 page of the workbench: every plugin credential, the nodes each
// plugin may use, the usage log, and the questions plugins wait on. Values
// are typed here and go into the vault; none is ever sent back.

type pluginVaultPlugin struct {
	Name    string   `json:"name"`
	Title   string   `json:"title"`
	Kind    string   `json:"kind"`
	Hosts   []string `json:"hosts,omitempty"`
	Release bool     `json:"release,omitempty"`
	Egress  bool     `json:"egress,omitempty"`
}

type pluginVaultCredentialView struct {
	platformCredentialView
	Plugin     string `json:"plugin"`
	NodeName   string `json:"node_name,omitempty"`
	NodeOnline bool   `json:"node_online,omitempty"`
	InjectText string `json:"inject_text,omitempty"`
}

type pluginVaultApproval struct {
	Plugin   string `json:"plugin"`
	Node     string `json:"node"`
	NodeName string `json:"node_name"`
}

// pluginVaultSetting is a secret of contributes.settings, shown so the user
// sees every value Cage keeps for plugins in one place.
type pluginVaultSetting struct {
	Plugin string `json:"plugin"`
	ID     string `json:"id"`
	Title  string `json:"title"`
	Guest  bool   `json:"guest"`
}

func (s *Server) platformPlugins() []pluginVaultPlugin {
	var plugins []pluginVaultPlugin
	entries, _ := os.ReadDir(s.hostPluginDir())
	for _, entry := range entries {
		manifest, err := hostbridge.LoadManifest(filepath.Join(s.hostPluginDir(), entry.Name()))
		if err != nil || manifest.Name != entry.Name() || manifest.PlatformOf() == nil {
			continue
		}
		p := manifest.PlatformOf()
		view := pluginVaultPlugin{Name: manifest.Name, Title: manifest.DisplayName, Kind: manifest.Kind, Egress: p.Egress}
		if view.Title == "" {
			view.Title = manifest.Name
		}
		if p.Secrets != nil {
			view.Hosts, view.Release = p.Secrets.Hosts, p.Secrets.Release
		}
		plugins = append(plugins, view)
	}
	return plugins
}

func (s *Server) pluginSettingSecrets() []pluginVaultSetting {
	var settings []pluginVaultSetting
	s.pluginSettingsMu.Lock()
	records := s.readPluginSettings()
	s.pluginSettingsMu.Unlock()
	for plugin, record := range records {
		manifest := s.installedManifest(plugin)
		if manifest == nil {
			continue
		}
		for _, setting := range pluginSettingsOf(*manifest) {
			if setting.Type == hostbridge.SettingSecret && slices.Contains(record.Secrets, setting.ID) {
				settings = append(settings, pluginVaultSetting{Plugin: plugin, ID: setting.ID, Title: setting.Title, Guest: manifest.Kind == hostbridge.KindGuest})
			}
		}
	}
	slices.SortFunc(settings, func(a, b pluginVaultSetting) int {
		if a.Plugin != b.Plugin {
			return compareStrings(a.Plugin, b.Plugin)
		}
		return compareStrings(a.ID, b.ID)
	})
	return settings
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func (s *Server) pluginVaultList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	nodes, _ := s.platformNodeList(ctx)
	names := map[string]platformNode{}
	for _, node := range nodes {
		names[node.ID] = node
	}
	credentials := []pluginVaultCredentialView{}
	approvals := []pluginVaultApproval{}
	browserHosts := []map[string]string{}
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		for _, c := range data.Credentials {
			view := pluginVaultCredentialView{platformCredentialView: credentialView(c, data), Plugin: c.Plugin}
			if c.Inject != nil {
				view.InjectText = c.Inject.Describe()
			}
			if node, ok := names[c.Node]; ok {
				view.NodeName, view.NodeOnline = node.Name, node.Online
			}
			credentials = append(credentials, view)
		}
		for plugin, hosts := range data.BrowserHosts {
			for _, host := range hosts {
				browserHosts = append(browserHosts, map[string]string{"plugin": plugin, "host": host})
			}
		}
		for plugin, list := range data.Nodes {
			for _, node := range list {
				approvals = append(approvals, pluginVaultApproval{Plugin: plugin, Node: node, NodeName: names[node].Name})
			}
		}
		return nil
	})
	slices.SortFunc(approvals, func(a, b pluginVaultApproval) int { return compareStrings(a.Plugin+a.Node, b.Plugin+b.Node) })
	_, unlocked := s.account.access()
	jsonReply(w, map[string]any{
		"unlocked":    unlocked,
		"plugins":     s.platformPlugins(),
		"credentials": credentials,
		"settings":    s.pluginSettingSecrets(),
		"approvals":   approvals,
		// Hosts outside their declaration plugins' browsers may open.
		"browser_hosts": browserHosts,
		"nodes":         nodes,
		"requests":      s.pendingPlatformRequests(),
		"usage":         s.pluginVaultUsageLog(),
		// The page offers to remove plugin-secrets.json while it exists.
		"legacy_file": s.legacyPluginSecretsExist(),
	})
}

type pluginVaultInput struct {
	Action string `json:"action"`
	// Request and Allow answer a plugin's question.
	Request string `json:"request,omitempty"`
	Allow   bool   `json:"allow,omitempty"`
	// Handle names a credential; Value is a secret's new value.
	Handle string  `json:"handle,omitempty"`
	Value  string  `json:"value,omitempty"`
	Label  string  `json:"label,omitempty"`
	Node   *string `json:"node,omitempty"`
	// Plugin with Node withdraws an approval; with Secret, the user adds a
	// secret for the plugin themselves.
	Plugin string               `json:"plugin,omitempty"`
	Secret *platformSecretInput `json:"secret,omitempty"`
	// Accepted are the hosts beyond the declaration the user ticked; Host
	// is one to withdraw.
	Accepted []string `json:"accepted,omitempty"`
	Host     string   `json:"host,omitempty"`
}

func (s *Server) pluginVaultMutation(w http.ResponseWriter, r *http.Request) {
	var input pluginVaultInput
	if !readJSON(w, r, &input, 64<<10) {
		return
	}
	// Changes come only from Cage's own window on this computer, or an
	// SSH-authenticated desktop client: never a browser elsewhere or a
	// paired phone, as for the host tools.
	if !s.hasPluginControlView(r) {
		http.Error(w, "请在受信任的 Cage 窗口中管理密钥", http.StatusForbidden)
		return
	}
	// Every change here is the user's: answering a plugin, keys, nodes,
	// approvals. The agent adapter may read the page but changes none of it;
	// actions open to it would be listed here, and there are none.
	if r.Header.Get(jobInitiatorHeader) == jobInitiatorAgent && !pluginVaultAgentActions[input.Action] {
		http.Error(w, "密钥、节点与插件的确认只能由用户在 Cage 窗口中处理", http.StatusForbidden)
		return
	}
	result, err := s.mutatePluginVault(r.Context(), input)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, result)
}

// pluginVaultAgentActions are the actions of the 「密钥」 page the agent
// adapter may take: none.
var pluginVaultAgentActions = map[string]bool{}

func (s *Server) mutatePluginVault(ctx context.Context, input pluginVaultInput) (map[string]any, error) {
	ok := map[string]any{"ok": true}
	plugin, id, validHandle := pluginplatform.SplitHandle(input.Handle)
	needHandle := func() error {
		if !validHandle {
			return errors.New("凭据无效")
		}
		return nil
	}
	switch input.Action {
	case "answer":
		request := s.findPlatformRequest(input.Request)
		if request == nil {
			return nil, errors.New("这个请求已经结束")
		}
		if len([]rune(input.Label)) > platformLabelLimit || !printableText(input.Label) {
			return nil, errors.New("名称过长或含有控制字符")
		}
		answer := platformAnswer{Allow: input.Allow, Label: input.Label, Accepted: input.Accepted}
		// Hosts beyond the plugin's declaration are ticked one by one; the
		// window stays open until they are.
		if err := request.checkAccepted(answer); err != nil {
			return nil, err
		}
		if request.Kind == platformRequestSecret && input.Allow {
			// The value is checked before the plugin is told anything, so a
			// mistyped value can be corrected in the same window.
			if input.Value == "" || len(input.Value) > platformSecretValueLimit || !hostbridge.ValidSettingValue(input.Value) {
				return nil, errors.New("密钥不能为空、不能超过 16 KiB，也不能含有换行")
			}
			if _, unlocked := s.account.access(); !unlocked {
				return nil, errors.New("请先解锁 Cage")
			}
			if len([]rune(input.Label)) > platformLabelLimit || !printableText(input.Label) {
				return nil, errors.New("名称过长或含有控制字符")
			}
			if answer.Label == "" {
				answer.Label = request.Label
			}
			answer.Value = input.Value
		}
		if !s.answerPlatformRequest(input.Request, answer) {
			return nil, errors.New("这个请求已经结束")
		}
		return ok, nil
	case "rotate":
		if err := needHandle(); err != nil {
			return nil, err
		}
		var c *pluginCredential
		_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
			if found := data.find(plugin, id); found != nil && found.Kind == credentialSecret {
				copied := *found
				c = &copied
			}
			return nil
		})
		if c == nil {
			return nil, errors.New("没有这个密钥")
		}
		c.Label = input.Label
		return ok, s.storePluginSecret(*c, input.Value)
	case "add":
		if input.Secret == nil {
			return nil, errors.New("缺少密钥信息")
		}
		manifest, found := s.platformManifestOf(input.Plugin)
		if !found {
			return nil, errors.New("这个插件没有声明密钥能力")
		}
		// The user fills in the same form a plugin's request opens, with the
		// value typed already: it is checked the same way.
		// The hosts beyond the declaration are the ones the user typed.
		return s.requestPluginSecretWith(ctx, input.Plugin, manifest, *input.Secret, func(_ context.Context, request *platformRequest, _ time.Duration) (platformAnswer, error) {
			return platformAnswer{Allow: true, Value: input.Value, Label: input.Secret.Label, Accepted: request.mustAccept()}, nil
		})
	case "remove_legacy":
		return ok, s.removeLegacyPluginSecrets()
	case "unbrowse":
		// Withdraws a host the user allowed a plugin's browser to open.
		if input.Plugin == "" || input.Host == "" {
			return nil, errors.New("缺少插件或网站")
		}
		err := s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
			if !slices.Contains(data.BrowserHosts[input.Plugin], input.Host) {
				return errors.New("这个插件没有这个额外允许的网站")
			}
			data.BrowserHosts[input.Plugin] = slices.DeleteFunc(data.BrowserHosts[input.Plugin], func(h string) bool { return h == input.Host })
			if len(data.BrowserHosts[input.Plugin]) == 0 {
				delete(data.BrowserHosts, input.Plugin)
			}
			return nil
		})
		if err == nil {
			s.logPluginVaultUsage(pluginVaultUsage{Plugin: input.Plugin, Action: "browser_host_withdrawn", Host: input.Host})
		}
		return ok, err
	case "open_console":
		// Opens the provider's page in the user's own browser on this
		// computer: a link for the user, not a request of the plugin.
		if err := needHandle(); err != nil {
			return nil, err
		}
		var address string
		_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
			if c := data.find(plugin, id); c != nil {
				address = c.ConsoleURL
			}
			return nil
		})
		if address == "" {
			return nil, errors.New("这个凭据没有服务商控制台地址")
		}
		return ok, s.openHostURL(address)
	case "unhost":
		// Withdraws one host beyond the declaration from a credential.
		if err := needHandle(); err != nil {
			return nil, err
		}
		var withdrawn pluginCredential
		err := s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
			c := data.find(plugin, id)
			if c == nil || !slices.Contains(c.ExtraHosts, input.Host) {
				return errors.New("这个凭据没有这个额外允许的网站")
			}
			if len(c.Hosts) == 1 {
				return errors.New("这是这个凭据唯一可发送的网站，请改为撤销整个凭据")
			}
			c.ExtraHosts = slices.DeleteFunc(c.ExtraHosts, func(h string) bool { return h == input.Host })
			c.Hosts = slices.DeleteFunc(c.Hosts, func(h string) bool { return h == input.Host })
			withdrawn = *c
			return nil
		})
		if err != nil {
			return nil, err
		}
		s.logExtraHosts(withdrawn, "extra_host_withdrawn", []string{input.Host})
		s.publishPlatformEvent(plugin, "credential", map[string]string{"handle": input.Handle, "change": "host_withdrawn"})
		return ok, nil
	case "revoke":
		if err := needHandle(); err != nil {
			return nil, err
		}
		return ok, s.removePluginCredential(plugin, id)
	case "node":
		if err := needHandle(); err != nil {
			return nil, err
		}
		if input.Node == nil {
			return nil, errors.New("缺少节点")
		}
		if _, err := s.bindPluginCredential(ctx, plugin, id, *input.Node, true); err != nil {
			return nil, err
		}
		return ok, nil
	case "unrelease":
		if err := needHandle(); err != nil {
			return nil, err
		}
		err := s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
			c := data.find(plugin, id)
			if c == nil {
				return errors.New("没有这个密钥")
			}
			c.Released = false
			return nil
		})
		if err == nil {
			s.publishPlatformEvent(plugin, "credential", map[string]string{"handle": input.Handle, "change": "unreleased"})
		}
		return ok, err
	case "unapprove":
		if input.Node == nil || input.Plugin == "" {
			return nil, errors.New("缺少插件或节点")
		}
		node := *input.Node
		var affected []string
		err := s.withPluginCredentials(true, func(data *pluginCredentialsData) error {
			data.Nodes[input.Plugin] = slices.DeleteFunc(data.Nodes[input.Plugin], func(n string) bool { return n == node })
			if len(data.Nodes[input.Plugin]) == 0 {
				delete(data.Nodes, input.Plugin)
			}
			for _, c := range data.of(input.Plugin) {
				if c.Node == node {
					affected = append(affected, c.ID)
				}
			}
			return nil
		})
		// Namespaces on that node lose their uplink now; nothing falls back.
		for _, credential := range affected {
			s.stopAccountNetworkLink(pluginRouteID(input.Plugin, credential))
			s.publishPlatformEvent(input.Plugin, "credential", map[string]string{"handle": pluginplatform.Handle(input.Plugin, credential), "change": "approval_revoked"})
		}
		return ok, err
	}
	return nil, errors.New("操作无效")
}

func (s *Server) findPlatformRequest(id string) *platformRequest {
	p := &s.pluginPlatform
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests[id]
}

// pluginViewRequestSecret is ui/requestSecret of a plugin's page: the page
// asks, the user answers in Cage's window, and the page gets the handle.
func (s *Server) pluginViewRequestSecret(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Plugin string              `json:"plugin"`
		Secret platformSecretInput `json:"secret"`
	}
	if !readJSON(w, r, &input, 64<<10) {
		return
	}
	// A page is the user's; the agent adapter does not open windows for it.
	if r.Header.Get(jobInitiatorHeader) == jobInitiatorAgent || !s.hasPluginControlView(r) {
		http.Error(w, "只有插件页面可以请求添加密钥", http.StatusForbidden)
		return
	}
	manifest, found := s.platformManifestOf(input.Plugin)
	if !found {
		requestError(w, errors.New("这个插件没有声明密钥能力"))
		return
	}
	result, err := s.requestPluginSecret(r.Context(), input.Plugin, manifest, input.Secret)
	if err != nil {
		failure := pluginplatform.AsError(err)
		jsonReply(w, map[string]any{"error": map[string]string{"code": failure.Code, "message": failure.Message}})
		return
	}
	jsonReply(w, result)
}

// pluginVaultRequests is what the workbench polls to show plugins'
// questions: light, without the node list.
func (s *Server) pluginVaultRequests(w http.ResponseWriter, r *http.Request) {
	_, unlocked := s.account.access()
	jsonReply(w, map[string]any{"unlocked": unlocked, "requests": s.pendingPlatformRequests()})
}
