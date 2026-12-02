package workbench

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/pluginplatform"
	"github.com/miekg/dns"
)

// fakeGateSocket speaks what a gate route socket speaks: POST /dns and
// CONNECT. closed answers 403 to both, as a node whose check failed.
func fakeGateSocket(t *testing.T, closed *atomic.Bool, target string) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "n-route")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Skip("unix sockets unavailable:", err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				reader := bufio.NewReader(conn)
				req, err := http.ReadRequest(reader)
				if err != nil {
					return
				}
				if closed.Load() {
					io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\nContent-Length: 6\r\n\r\nclosed")
					return
				}
				if req.Method == "POST" && req.URL.Path == "/dns" {
					raw, _ := io.ReadAll(req.Body)
					var q dns.Msg
					q.Unpack(raw)
					answer := new(dns.Msg)
					answer.SetReply(&q)
					rr, _ := dns.NewRR(q.Question[0].Name + " 60 IN A 127.0.0.1")
					answer.Answer = append(answer.Answer, rr)
					wire, _ := answer.Pack()
					io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: "+itoa(len(wire))+"\r\n\r\n")
					conn.Write(wire)
					return
				}
				if req.Method != "CONNECT" || req.Host != "127.0.0.1:443" {
					io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
					return
				}
				upstream, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer upstream.Close()
				io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
				go io.Copy(upstream, reader)
				io.Copy(conn, upstream)
			}()
		}
	}()
	return socket
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestPlatformRouteResolvesAndConnectsThroughTheSocket(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			conn, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); io.Copy(conn, conn) }()
		}
	}()
	var closed atomic.Bool
	route := platformRoute{node: testNodeA, socket: fakeGateSocket(t, &closed, echo.Addr().String())}
	conn, err := route.DialContext(context.Background(), "tcp", "api.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(conn, "ping")
	got := make([]byte, 4)
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "ping" {
		t.Fatalf("tunnel %q %v", got, err)
	}
	conn.Close()
	// Closed: the node is reported offline, through http.Transport too.
	closed.Store(true)
	if _, err := route.DialContext(context.Background(), "tcp", "api.example.com:443"); pluginplatform.AsError(err).Code != pluginplatform.CodeNodeOffline {
		t.Fatalf("closed node: %v", err)
	}
	transport := &http.Transport{DialContext: route.DialContext}
	req, _ := http.NewRequest("GET", "https://api.example.com/", nil)
	_, err = transport.RoundTrip(req)
	if failure, ok := errors.AsType[*pluginplatform.Error](err); !ok || failure.Code != pluginplatform.CodeNodeOffline {
		t.Fatalf("through the transport: %v", err)
	}
	environment := platformRoute{socket: route.socket}
	if _, err := environment.DialContext(context.Background(), "tcp", "api.example.com:443"); pluginplatform.AsError(err).Code != pluginplatform.CodeEgressClosed {
		t.Fatalf("closed environment: %v", err)
	}
}
