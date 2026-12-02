package workbench

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
	"github.com/miekg/dns"
)

// platformRoute is the way a request made on a plugin's behalf goes out:
// through one proxy node, or (node empty) the way the environment's traffic
// goes. Both are sockets of the network gate in host-private storage that
// take CONNECT to an address and POST /dns, so names are resolved the same
// way the connection goes. There is never a fallback from one to the other.
type platformRoute struct {
	node   string
	socket string
	// dial and tlsConfig stand in for the gate in tests.
	dial      func(ctx context.Context, network, addr string) (net.Conn, error)
	tlsConfig *tls.Config
}

func (r platformRoute) closed(detail string) error {
	if r.node == "" {
		return pluginplatform.Fail(pluginplatform.CodeEgressClosed, "环境出口当前关闭"+detail)
	}
	return pluginplatform.Fail(pluginplatform.CodeNodeOffline, "节点当前不可用，已阻止回落到环境出口"+detail)
}

func (r platformRoute) key() string {
	if r.dial != nil {
		return "test:" + r.node
	}
	return r.socket
}

func (r platformRoute) socketClient() *http.Client {
	return &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", r.socket)
		},
		DisableKeepAlives: true,
	}}
}

// resolve asks the route for an IPv4 address of host.
func (r platformRoute) resolve(ctx context.Context, host string) (string, error) {
	q := new(dns.Msg)
	q.SetQuestion(dns.Fqdn(host), dns.TypeA)
	q.RecursionDesired = true
	wire, err := q.Pack()
	if err != nil {
		return "", pluginplatform.Fail(pluginplatform.CodeURLNotAllowed, "域名无效")
	}
	request, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://route/dns", bytes.NewReader(wire))
	request.Header.Set("Content-Type", "application/dns-message")
	resp, err := r.socketClient().Do(request)
	if err != nil {
		return "", r.closed("")
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusForbidden:
		return "", r.closed("")
	case resp.StatusCode != http.StatusOK:
		return "", pluginplatform.Fail(pluginplatform.CodeUpstreamUnreachable, "域名解析失败")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 65535))
	var answer dns.Msg
	if err != nil || answer.Unpack(body) != nil {
		return "", pluginplatform.Fail(pluginplatform.CodeUpstreamUnreachable, "域名解析失败")
	}
	for _, rr := range answer.Answer {
		if a, ok := rr.(*dns.A); ok {
			return a.A.String(), nil
		}
	}
	return "", pluginplatform.Fail(pluginplatform.CodeUpstreamUnreachable, "域名没有可用的地址："+host)
}

// DialContext opens a TCP connection to addr, a host name and port, through
// the route.
func (r platformRoute) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if r.dial != nil {
		return r.dial(ctx, network, addr)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, pluginplatform.Fail(pluginplatform.CodeURLNotAllowed, "地址无效")
	}
	ip, err := r.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", r.socket)
	if err != nil {
		return nil, r.closed("")
	}
	target := net.JoinHostPort(ip, port)
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err = io.WriteString(conn, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n"); err != nil {
		conn.Close()
		return nil, r.closed("")
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		conn.Close()
		return nil, pluginplatform.Fail(pluginplatform.CodeUpstreamUnreachable, "连接失败")
	}
	resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusForbidden:
		conn.Close()
		return nil, r.closed("")
	case resp.StatusCode != http.StatusOK:
		conn.Close()
		return nil, pluginplatform.Fail(pluginplatform.CodeUpstreamUnreachable, "无法连接到 "+host)
	}
	_ = conn.SetDeadline(time.Time{})
	if reader.Buffered() > 0 {
		return &bufferedConn{Conn: conn, reader: reader}, nil
	}
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// platformRouteFor opens the route of a node, or of the environment.
func (s *Server) platformRouteFor(ctx context.Context, node string) (platformRoute, error) {
	if hooks := s.pluginPlatform.testHooks; hooks != nil && hooks.route != nil {
		return hooks.route(ctx, node)
	}
	gate, err := cage.OpenGateClient(s.instanceDir())
	if err != nil {
		return platformRoute{}, pluginplatform.Fail(pluginplatform.CodeEgressClosed, "环境没有在运行，网络出口不可用")
	}
	route := platformRoute{node: node}
	if node == "" {
		route.socket, err = gate.PrepareEnvironmentRoute(ctx)
	} else {
		route.socket, err = gate.PrepareAccountNode(ctx, node)
	}
	if err != nil {
		diagnostics.Log("warn", "plugin-platform", "route prepare failed")
		return platformRoute{}, route.closed("")
	}
	return route, nil
}

func (s *Server) platformTransport(route platformRoute) *http.Transport {
	p := &s.pluginPlatform
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.transports == nil {
		p.transports = map[string]*http.Transport{}
	}
	if transport := p.transports[route.key()]; transport != nil {
		return transport
	}
	transport := &http.Transport{
		// Never a proxy from the environment variables: the route is the
		// only way out.
		Proxy:               nil,
		DialContext:         route.DialContext,
		TLSClientConfig:     route.tlsConfig,
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 20 * time.Second,
		IdleConnTimeout:     60 * time.Second,
		MaxIdleConnsPerHost: 4,
	}
	p.transports[route.key()] = transport
	return transport
}

// platformSend is inject-send: the plugin's request, with the secret filled
// in here, sent through the credential's route, the answer streamed back
// with the secret's value replaced.
func (s *Server) platformSend(w http.ResponseWriter, r *http.Request) {
	client := platformClientOf(r)
	usage := pluginVaultUsage{Plugin: client.plugin, Action: "inject"}
	status, err := s.platformSendRequest(w, r, client, &usage)
	usage.Status = status
	if err != nil {
		failure := pluginplatform.AsError(err)
		usage.Code = failure.Code
		if status == 0 {
			pluginplatform.WriteError(w, failure)
		}
	}
	if usage.Handle != "" {
		s.logPluginVaultUsage(usage)
	}
}

func (s *Server) platformSendRequest(w http.ResponseWriter, r *http.Request, client *platformClient, usage *pluginVaultUsage) (int, error) {
	if err := s.requireFeature(client, featureInject); err != nil {
		return 0, err
	}
	send, err := pluginplatform.ParseSendRequest(r.Header.Get(pluginplatform.RequestHeader))
	if err != nil {
		return 0, err
	}
	handle := pluginplatform.Handle(client.plugin, send.Credential)
	usage.Handle, usage.Method = handle, send.Method
	target, host, port, err := pluginplatform.CheckURL(send.URL)
	if err != nil {
		return 0, err
	}
	usage.Host = host
	var c *pluginCredential
	var approved bool
	_ = s.withPluginCredentials(false, func(data *pluginCredentialsData) error {
		if found := data.find(client.plugin, send.Credential); found != nil && found.carriesValue() {
			copied := *found
			c = &copied
			approved = found.Node == "" || data.nodeApproved(client.plugin, found.Node)
		}
		return nil
	})
	if c == nil || c.Inject == nil {
		return 0, pluginplatform.Fail(pluginplatform.CodeNotFound, "没有这个密钥")
	}
	usage.Node = c.Node
	// The secret's own hosts, and still within what the manifest declares
	// now: a newer version that declares fewer hosts narrows old secrets.
	if !c.allowsHost(client.manifest.PlatformOf().SecretHosts(), host, port) {
		return 0, pluginplatform.Fail(pluginplatform.CodeHostNotAllowed, fmt.Sprintf("这个密钥不能发送到 %s", host))
	}
	if !approved {
		return 0, pluginplatform.Fail(pluginplatform.CodeNodeNotApproved, "用户还没有允许这个插件使用这个节点")
	}
	if client.active.Add(1) > platformMaxConcurrent {
		client.active.Add(-1)
		return 0, pluginplatform.Fail(pluginplatform.CodeBusy, "同时进行的请求过多")
	}
	defer client.active.Add(-1)
	ctx, cancel := context.WithTimeout(r.Context(), send.Duration())
	defer cancel()
	oauth := c.Kind == credentialOAuth
	var value string
	if oauth {
		// Refreshed here first when it is about to run out.
		value, err = s.oauthAccessToken(ctx, client.manifest, *c, false, "")
	} else {
		value, err = s.pluginSecretValue(handle)
	}
	if err != nil {
		return 0, err
	}
	route, err := s.platformRouteFor(ctx, c.Node)
	if err != nil {
		s.recordPlatformNodeHealth(c.Node, false)
		return 0, err
	}
	// A sign-in's request may be sent a second time with a refreshed token,
	// so its body is kept, up to a limit; a longer body is streamed once.
	var replay []byte
	var body io.Reader = http.NoBody
	if r.ContentLength != 0 {
		body = r.Body
		if oauth {
			kept, readErr := io.ReadAll(io.LimitReader(r.Body, oauthRetryBodyLimit+1))
			if readErr != nil {
				return 0, pluginplatform.Fail(pluginplatform.CodeBadRequest, "读取请求内容失败")
			}
			if len(kept) <= oauthRetryBodyLimit {
				replay, body = kept, bytes.NewReader(kept)
			} else {
				body = io.MultiReader(bytes.NewReader(kept), r.Body)
			}
		}
	}
	build := func(body io.Reader, length int64, token string) (*http.Request, error) {
		out, err := http.NewRequestWithContext(ctx, send.Method, target.String(), body)
		if err != nil {
			return nil, pluginplatform.Fail(pluginplatform.CodeBadRequest, "请求无效")
		}
		out.ContentLength = length
		out.Header = send.OutgoingHeaders(*c.Inject)
		if err := c.Inject.Apply(out, token); err != nil {
			return nil, err
		}
		return out, nil
	}
	length := r.ContentLength
	if replay != nil {
		length = int64(len(replay))
	}
	out, err := build(body, length, value)
	if err != nil {
		return 0, err
	}
	// The plugin's body may still be arriving while the answer starts.
	_ = http.NewResponseController(w).EnableFullDuplex()
	roundTrip := func(out *http.Request) (*http.Response, error) {
		resp, err := s.platformTransport(route).RoundTrip(out)
		if err == nil {
			return resp, nil
		}
		if failure, ok := errors.AsType[*pluginplatform.Error](err); ok {
			if failure.Code == pluginplatform.CodeNodeOffline {
				s.recordPlatformNodeHealth(c.Node, false)
			}
			return nil, failure
		}
		if ctx.Err() != nil && r.Context().Err() == nil {
			return nil, pluginplatform.Fail(pluginplatform.CodeUpstreamTimeout, "请求超时")
		}
		return nil, pluginplatform.Fail(pluginplatform.CodeUpstreamUnreachable, "无法连接到 "+host)
	}
	resp, err := roundTrip(out)
	if err != nil {
		return 0, err
	}
	previous := ""
	// The provider refused a sign-in's token: refresh it and try once more.
	if oauth && resp.StatusCode == http.StatusUnauthorized && (replay != nil || r.ContentLength == 0) {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		fresh, err := s.oauthAccessToken(ctx, client.manifest, *c, true, value)
		if err != nil {
			return 0, err
		}
		var again io.Reader = http.NoBody
		if replay != nil {
			again = bytes.NewReader(replay)
		}
		if out, err = build(again, length, fresh); err != nil {
			return 0, err
		}
		if resp, err = roundTrip(out); err != nil {
			return 0, err
		}
		// Both the refused token and the fresh one are kept out of the answer.
		previous, value = value, fresh
	}
	defer resp.Body.Close()
	s.recordPlatformNodeHealth(c.Node, true)
	// The transport asked for compression and decompressed what it got. An
	// answer still encoded (one the provider compressed unasked, or with an
	// encoding Go does not read) cannot be checked for the key, so it is
	// not passed on.
	// Every value of every Content-Encoding header must be identity.
	for _, header := range resp.Header.Values("Content-Encoding") {
		for _, encoding := range strings.Split(header, ",") {
			if encoding = strings.TrimSpace(encoding); encoding != "" && !strings.EqualFold(encoding, "identity") {
				return 0, pluginplatform.Fail(pluginplatform.CodeUpstreamUnreachable, "服务商返回了压缩内容（"+truncateText(encoding, 20)+"），无法检查其中是否含有密钥")
			}
		}
	}
	secrets := []pluginplatform.Secret{{Value: value, Placeholder: pluginplatform.Placeholder(handle)}}
	if previous != "" {
		secrets = append(secrets, pluginplatform.Secret{Value: previous, Placeholder: pluginplatform.Placeholder(handle)})
	}
	header := pluginplatform.ResponseHeaders(resp.Header)
	pluginplatform.RedactHeaders(header, secrets)
	for name, values := range header {
		w.Header()[name] = values
	}
	w.Header().Set(pluginplatform.UpstreamHeader, "1")
	w.WriteHeader(resp.StatusCode)
	controller := http.NewResponseController(w)
	_ = controller.Flush()
	redactor := pluginplatform.NewRedactor(w, secrets)
	buf := make([]byte, 32<<10)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := redactor.Write(buf[:n]); err != nil {
				return resp.StatusCode, nil
			}
			_ = controller.Flush()
		}
		if readErr != nil {
			_ = redactor.Flush()
			_ = controller.Flush()
			if readErr != io.EOF && ctx.Err() != nil && r.Context().Err() == nil {
				return resp.StatusCode, pluginplatform.Fail(pluginplatform.CodeUpstreamTimeout, "请求超时")
			}
			return resp.StatusCode, nil
		}
	}
}

// platformManifestOf is the manifest of a running plugin that declares
// platform, for a page's ui/requestSecret.
func (s *Server) platformManifestOf(plugin string) (hostbridge.Manifest, bool) {
	manifest := s.installedManifest(plugin)
	if manifest == nil || manifest.PlatformOf() == nil {
		return hostbridge.Manifest{}, false
	}
	return *manifest, true
}
