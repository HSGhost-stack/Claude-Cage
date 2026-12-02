package cage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/miekg/dns"
)

// environmentRouteSocket is the name of the socket, beside the per-node
// ones, that carries the workbench's own requests out the way the
// environment's traffic goes. It speaks what a node socket speaks: CONNECT
// to an address, and POST /dns.
const environmentRouteSocket = "e-route"

// environmentRoute serves the environment egress to the local controller,
// for requests the workbench makes on a plugin's behalf with the egress set
// to follow the environment. It is the gate itself: closed when the gate is
// closed, refusing what the gate refuses. Nothing in the environment can
// reach this socket; it lives in host-private storage.
type environmentRoute struct {
	mu     sync.Mutex
	dir    string
	gate   *EgressGate
	server *http.Server
	closed bool
}

func (e *environmentRoute) prepare() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrGateClosed
	}
	if e.server != nil {
		return nil
	}
	socket := filepath.Join(e.dir, environmentRouteSocket)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	if err := host.ProtectFile(socket); err != nil {
		listener.Close()
		return err
	}
	e.server = &http.Server{Handler: &environmentRouteHandler{gate: e.gate}, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 4096}
	go e.server.Serve(listener)
	return nil
}

func (e *environmentRoute) close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	if e.server != nil {
		e.server.Close()
	}
}

// routeGate is what the handler needs of the gate, so it can be tested
// without one.
type routeGate interface {
	operation(ctx context.Context, diagnostic bool) (context.Context, func(), uint64, error)
	Allows(network string, dst netip.AddrPort) bool
	ExchangeDNS(ctx context.Context, query *dns.Msg) (*dns.Msg, error)
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

type environmentRouteHandler struct{ gate routeGate }

func (h *environmentRouteHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, done, _, err := h.gate.operation(r.Context(), false)
	if err != nil {
		http.Error(w, "closed", 403)
		return
	}
	defer done()
	if r.Method == "POST" && r.URL.Path == "/dns" {
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 65535))
		var q dns.Msg
		if err != nil || q.Unpack(b) != nil || len(q.Question) != 1 {
			http.Error(w, "bad DNS", 400)
			return
		}
		ans, err := h.gate.ExchangeDNS(ctx, &q)
		if errors.Is(err, ErrGateClosed) {
			http.Error(w, "closed", 403)
			return
		}
		if err != nil || ctx.Err() != nil {
			http.Error(w, "DNS unavailable", 502)
			return
		}
		wire, err := ans.Pack()
		if err != nil {
			http.Error(w, "DNS unavailable", 502)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(wire)))
		w.Write(wire)
		return
	}
	dst, err := netip.ParseAddrPort(r.Host)
	if r.Method != "CONNECT" || err != nil || !h.gate.Allows("tcp", dst) {
		http.Error(w, "denied", 403)
		return
	}
	// The gate tracks the connection, and closes it when the gate closes.
	upstream, err := h.gate.DialContext(ctx, "tcp", dst.String())
	if errors.Is(err, ErrGateClosed) {
		http.Error(w, "closed", 403)
		return
	}
	if err != nil {
		http.Error(w, "unavailable", 502)
		return
	}
	defer upstream.Close()
	peer, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer peer.Close()
	// The connection outlives the request's own deadline but not the gate.
	_ = peer.SetDeadline(time.Time{})
	if _, err = buf.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || buf.Flush() != nil {
		return
	}
	go func() {
		_, err := io.Copy(upstream, buf.Reader)
		if err != nil || closeWrite(upstream) != nil {
			upstream.Close()
		}
	}()
	io.Copy(peer, upstream)
}

// PrepareEnvironmentRoute opens the environment route and returns its
// socket.
func (c *GateClient) PrepareEnvironmentRoute(ctx context.Context) (string, error) {
	_, err := c.request(ctx, &gateCommand{Action: "environment-route"})
	return filepath.Join(filepath.Dir(c.record.Socket), environmentRouteSocket), err
}
