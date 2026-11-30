package cage

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"

	"github.com/miekg/dns"
)

type fakeRouteGate struct {
	open    bool
	allowed netip.AddrPort
	dial    func(addr string) (net.Conn, error)
}

func (g *fakeRouteGate) operation(ctx context.Context, _ bool) (context.Context, func(), uint64, error) {
	if !g.open {
		return nil, nil, 0, ErrGateClosed
	}
	return ctx, func() {}, 1, nil
}
func (g *fakeRouteGate) Allows(_ string, dst netip.AddrPort) bool { return g.open && dst == g.allowed }
func (g *fakeRouteGate) ExchangeDNS(_ context.Context, q *dns.Msg) (*dns.Msg, error) {
	answer := new(dns.Msg)
	answer.SetReply(q)
	rr, _ := dns.NewRR(q.Question[0].Name + " 60 IN A 93.184.216.34")
	answer.Answer = append(answer.Answer, rr)
	return answer, nil
}
func (g *fakeRouteGate) DialContext(_ context.Context, _, addr string) (net.Conn, error) {
	return g.dial(addr)
}

func serveRoute(t *testing.T, gate routeGate) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "e-route")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Skip("unix sockets unavailable:", err)
	}
	server := &http.Server{Handler: &environmentRouteHandler{gate: gate}}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return socket
}

func connectThrough(t *testing.T, socket, target string) (net.Conn, *bufio.Reader, string) {
	t.Helper()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(conn, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n")
	reader := bufio.NewReader(conn)
	status, _ := reader.ReadString('\n')
	for {
		line, err := reader.ReadString('\n')
		if err != nil || line == "\r\n" {
			break
		}
	}
	return conn, reader, status
}

func TestEnvironmentRouteFollowsTheGate(t *testing.T) {
	upstreamClient, upstreamServer := net.Pipe()
	gate := &fakeRouteGate{open: true, allowed: netip.MustParseAddrPort("93.184.216.34:443"), dial: func(addr string) (net.Conn, error) { return upstreamClient, nil }}
	socket := serveRoute(t, gate)
	go func() {
		buf := make([]byte, 5)
		io.ReadFull(upstreamServer, buf)
		upstreamServer.Write(bytes.ToUpper(buf))
	}()
	conn, reader, status := connectThrough(t, socket, "93.184.216.34:443")
	defer conn.Close()
	if !strings.HasPrefix(status, "HTTP/1.1 200") {
		t.Fatalf("status %q", status)
	}
	io.WriteString(conn, "hello")
	got := make([]byte, 5)
	if _, err := io.ReadFull(reader, got); err != nil || string(got) != "HELLO" {
		t.Fatalf("tunnel: %q %v", got, err)
	}
	// A destination the gate refuses, such as a private address.
	refused, _, status := connectThrough(t, socket, "10.0.0.1:443")
	refused.Close()
	if !strings.HasPrefix(status, "HTTP/1.1 403") {
		t.Fatalf("private destination: %q", status)
	}
	// DNS goes through the gate's resolver.
	q := new(dns.Msg)
	q.SetQuestion("example.com.", dns.TypeA)
	wire, _ := q.Pack()
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	resp, err := client.Post("http://route/dns", "application/dns-message", bytes.NewReader(wire))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("dns: %v %v", resp, err)
	}
	body, _ := io.ReadAll(resp.Body)
	var answer dns.Msg
	if answer.Unpack(body) != nil || len(answer.Answer) != 1 {
		t.Fatalf("dns answer %v", answer)
	}
	// Closed: nothing goes out, not even DNS.
	gate.open = false
	closed, _, status := connectThrough(t, socket, "93.184.216.34:443")
	closed.Close()
	if !strings.HasPrefix(status, "HTTP/1.1 403") {
		t.Fatalf("closed gate: %q", status)
	}
	resp, err = client.Post("http://route/dns", "application/dns-message", bytes.NewReader(wire))
	if err != nil || resp.StatusCode != 403 {
		t.Fatalf("dns with the gate closed: %v %v", resp, err)
	}
}
