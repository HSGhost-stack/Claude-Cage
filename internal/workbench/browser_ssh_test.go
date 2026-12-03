package workbench

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestBrowserUsesInstanceSSHWithHostPortOccupied(t *testing.T) {
	var leaked atomic.Bool
	unrelated := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		leaked.Store(true)
		http.Error(w, "unrelated application", http.StatusForbidden)
	}))
	defer unrelated.Close()
	streamClosed := make(chan struct{})
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer isolated-test-token" {
			t.Error("guest request lost authentication")
		}
		if r.URL.Path == "/events" {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(streamClosed)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer guest.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(key)
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	var connections atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				server, channels, requests, err := ssh.NewServerConn(conn, config)
				if err != nil {
					conn.Close()
					return
				}
				defer server.Close()
				connections.Add(1)
				go ssh.DiscardRequests(requests)
				for incoming := range channels {
					var target struct {
						Host       string
						Port       uint32
						Origin     string
						OriginPort uint32
					}
					if incoming.ChannelType() != "direct-tcpip" || ssh.Unmarshal(incoming.ExtraData(), &target) != nil || target.Host != "127.0.0.1" || target.Port != 18500 {
						_ = incoming.Reject(ssh.Prohibited, "unexpected destination")
						continue
					}
					channel, requests, err := incoming.Accept()
					if err != nil {
						return
					}
					go ssh.DiscardRequests(requests)
					remote, err := net.Dial("tcp", guest.Listener.Addr().String())
					if err != nil {
						channel.Close()
						return
					}
					go func() { _, _ = io.Copy(remote, channel); remote.Close(); channel.Close() }()
					go func() { _, _ = io.Copy(channel, remote); remote.Close(); channel.Close() }()
				}
			}()
		}
	}()
	s := testServer(t)
	dir := s.instanceDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	sshConfig := fmt.Sprintf("Host *\n HostName 127.0.0.1\n Port %d\n User cage\n StrictHostKeyChecking no\n UserKnownHostsFile %s\n", listener.Addr().(*net.TCPAddr).Port, os.DevNull)
	if err := os.WriteFile(filepath.Join(dir, "ssh.config"), []byte(sshConfig), 0600); err != nil {
		t.Fatal(err)
	}
	client := s.browserClient()
	defer client.close()
	// Model an occupied host port at the socket boundary without binding or
	// contacting an existing host service. The production SSH dialer ignores
	// this host address; the old TCP dialer reaches the unrelated application.
	transport := client.http.Transport.(*http.Transport)
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dial(ctx, network, unrelated.Listener.Addr().String())
	}
	// Exercise the real SSH transport with time for a cold OpenSSH process.
	// The interactive /tabs deadline is independent of which endpoint is used.
	response, err := client.open(t.Context(), "isolated-test-token", http.MethodGet, "/tabs", "", nil, 0, 30*time.Second)
	if err != nil {
		t.Fatalf("open browser via instance SSH: %v (SSH=%d host-port-contacted=%t)", err, connections.Load(), leaked.Load())
	}
	data, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || string(data) != `{"ok":true}` || connections.Load() == 0 || leaked.Load() {
		t.Fatalf("browser did not use instance SSH: status=%d data=%q err=%v SSH=%d host-port-contacted=%t", response.StatusCode, data, err, connections.Load(), leaked.Load())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	body, err := client.events(ctx, "isolated-test-token")
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	client.close()
	select {
	case <-streamClosed:
		if err := ctx.Err(); err != nil {
			t.Fatalf("subscription context expired before client closure was confirmed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SSH browser subscription survived client closure")
	}
}
