package workbench

import (
	"context"
	"slices"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
)

// Kinds of question a plugin puts to the user through Cage's own window in
// the workbench. The window is Cage's: a plugin never draws it and never
// sees what is typed into it.
const (
	platformRequestSecret  = "secret"
	platformRequestNode    = "node"
	platformRequestRelease = "release"
)

// platformRequest is one question waiting in the workbench.
type platformRequest struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	Plugin  string    `json:"plugin"`
	Expires time.Time `json:"expires"`
	// The credential concerned.
	CredentialID string                 `json:"credential_id,omitempty"`
	Label        string                 `json:"label,omitempty"`
	Hint         string                 `json:"hint,omitempty"`
	Hosts        []string               `json:"hosts,omitempty"`
	Inject       *pluginplatform.Inject `json:"inject,omitempty"`
	InjectText   string                 `json:"inject_text,omitempty"`
	Rotate       bool                   `json:"rotate,omitempty"`
	// Node is the node asked for, by id and name; NodeNeedsApproval says
	// the plugin has not been allowed to use it yet.
	Node              string `json:"node,omitempty"`
	NodeName          string `json:"node_name,omitempty"`
	NodeNeedsApproval bool   `json:"node_needs_approval,omitempty"`
	// GuestVisible says a released value will be readable in the
	// environment.
	GuestVisible bool `json:"guest_visible,omitempty"`
	// Recipe, VendorHosts and FirstLogin describe a sign-in: the provider,
	// the hosts the browser and Cage talk to, and whether the user sees this
	// recipe for the first time.
	Recipe      string   `json:"recipe,omitempty"`
	VendorHosts []string `json:"vendor_hosts,omitempty"`
	FirstLogin  bool     `json:"first_login,omitempty"`
	// ExtraHosts are the requested hosts outside the plugin's declaration;
	// VendorOutside says the sign-in's own hosts are too (a recipe sent at
	// run time), with ClientID shown beside them. Each must be accepted in
	// the window.
	ExtraHosts []string `json:"extra_hosts,omitempty"`
	// EverReleased says the value being replaced was handed out; the window
	// reminds the user to revoke it at the provider, at ConsoleURL if known.
	EverReleased  bool   `json:"ever_released,omitempty"`
	ConsoleURL    string `json:"console_url,omitempty"`
	VendorOutside bool   `json:"vendor_outside,omitempty"`
	ClientID      string `json:"client_id,omitempty"`

	answer chan platformAnswer
}

// platformAnswer is what the user decided. Value is set only for a secret
// window, and travels only from the workbench to the vault.
type platformAnswer struct {
	Allow bool
	Value string
	Label string
	// Accepted are the hosts outside the declaration the user ticked.
	Accepted []string
}

// mustAccept are the hosts the user has to tick to allow the request.
func (r *platformRequest) mustAccept() []string {
	hosts := append([]string(nil), r.ExtraHosts...)
	if r.VendorOutside {
		hosts = append(hosts, r.VendorHosts...)
	}
	return hosts
}

// checkAccepted refuses an answer that allows without every host beyond
// the declaration ticked.
func (r *platformRequest) checkAccepted(answer platformAnswer) error {
	if !answer.Allow {
		return nil
	}
	for _, host := range r.mustAccept() {
		if !slices.Contains(answer.Accepted, host) {
			return pluginplatform.Fail(pluginplatform.CodeHostNotAllowed, "请先逐个确认插件声明范围以外的网站："+host)
		}
	}
	return nil
}

// askPlatform puts the question to the user and waits for the answer, the
// end of ctx, or wait. It notifies the workbench, which shows the window.
func (s *Server) askPlatform(ctx context.Context, request *platformRequest, wait time.Duration) (platformAnswer, error) {
	if hooks := s.pluginPlatform.testHooks; hooks != nil && hooks.answer != nil {
		return hooks.answer(request)
	}
	request.ID = randomToken()[:24]
	request.Expires = time.Now().Add(wait).UTC()
	request.answer = make(chan platformAnswer, 1)
	if request.Inject != nil {
		request.InjectText = request.Inject.Describe()
	}
	p := &s.pluginPlatform
	p.mu.Lock()
	if p.requests == nil {
		p.requests = map[string]*platformRequest{}
	}
	p.requests[request.ID] = request
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.requests, request.ID)
		p.mu.Unlock()
	}()
	s.notifications.publish(notificationEvent{ID: "plugin-request-" + request.ID, Kind: "plugin_request"})
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case answer := <-request.answer:
		return answer, nil
	case <-ctx.Done():
		return platformAnswer{}, pluginplatform.Fail(pluginplatform.CodeApprovalTimeout, "请求已取消")
	case <-timer.C:
		return platformAnswer{}, pluginplatform.Fail(pluginplatform.CodeApprovalTimeout, "等待用户确认超时")
	}
}

// pendingPlatformRequests are the questions the workbench shows, oldest
// first.
func (s *Server) pendingPlatformRequests() []platformRequest {
	p := &s.pluginPlatform
	p.mu.Lock()
	defer p.mu.Unlock()
	pending := make([]platformRequest, 0, len(p.requests))
	for _, request := range p.requests {
		copied := *request
		copied.answer = nil
		pending = append(pending, copied)
	}
	slices.SortFunc(pending, func(a, b platformRequest) int { return a.Expires.Compare(b.Expires) })
	return pending
}

// cancelPlatformRequests refuses every question of the plugin still
// waiting, as when it is uninstalled.
func (s *Server) cancelPlatformRequests(plugin string) {
	p := &s.pluginPlatform
	p.mu.Lock()
	var ids []string
	for id, request := range p.requests {
		if request.Plugin == plugin {
			ids = append(ids, id)
		}
	}
	p.mu.Unlock()
	for _, id := range ids {
		s.answerPlatformRequest(id, platformAnswer{})
	}
}

// answerPlatformRequest passes the user's answer on. It reports whether the
// question was still waiting.
func (s *Server) answerPlatformRequest(id string, answer platformAnswer) bool {
	p := &s.pluginPlatform
	p.mu.Lock()
	request := p.requests[id]
	delete(p.requests, id)
	p.mu.Unlock()
	if request == nil {
		return false
	}
	request.answer <- answer
	return true
}
