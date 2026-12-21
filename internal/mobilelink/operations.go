// Package mobilelink connects a paired mobile client to the mobile
// operations of a single Cage host. It never exposes the full workbench API.
package mobilelink

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	maxRequest  = 72 << 10
	maxResponse = 4 << 20
	linkOrigin  = "https://cage-mobile.invalid"
)

var sessionPath = regexp.MustCompile(`^/api/mobile/cli/sessions/[A-Fa-f0-9]{8}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{12}(/messages|/media|/stop|/approval|/open|/continue|/metadata|/account|/delete|/archive|/restore|/purge)?$`)

var surfacePath = regexp.MustCompile(`^/api/mobile/(?:browser|desktop)/[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}/(frame|action|close|upload)$`)

// terminalPath are the terminals of declared agents (Codex and the like),
// which a phone uses as terminals: there is no structured record of them.
var terminalPath = regexp.MustCompile(`^/api/mobile/cli/terminals(?:/[0-9a-f]{16}(/input|/resize|/close)?)?$`)

var terminalQuery = regexp.MustCompile(`^after=(?:0|[1-9][0-9]{0,18})$`)

// uiFilePath is one file of the phone interface the host serves: its page
// or one of the assets the page loads.
var uiFilePath = regexp.MustCompile(`^/api/mobile/ui/files/(?:mobile\.html|assets/[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})$`)

// phoneRoute and phoneQuery bound what a phone sends on to its host: any
// mobile route in plain characters. The phone does not keep the host's
// list of routes, so a host that adds one needs no new phone app; the host
// keeps the exact list (allowed) and refuses everything else.
var phoneRoute = regexp.MustCompile(`^/api/mobile/[A-Za-z0-9_~-][A-Za-z0-9_.~-]*(?:/[A-Za-z0-9_.~-]+)*$`)
var phoneQuery = regexp.MustCompile(`^[A-Za-z0-9_.~=&%-]*$`)

// phoneAllowed is the phone's side of the check: a mobile route in plain
// characters, GET or POST, no path tricks.
func phoneAllowed(method string, u *url.URL) bool {
	if u == nil || u.RawPath != "" || u.Opaque != "" || u.User != nil || u.Fragment != "" || u.ForceQuery {
		return false
	}
	if method != http.MethodGet && method != http.MethodPost {
		return false
	}
	if len(u.Path) > 1024 || len(u.RawQuery) > 1024 || !phoneRoute.MatchString(u.Path) || !phoneQuery.MatchString(u.RawQuery) {
		return false
	}
	segments := strings.Split(u.Path, "/")
	if len(segments) > 20 {
		return false
	}
	for _, segment := range segments {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// checkFor is the check of one side of the link: the host's exact list, or
// the phone's plain-route rule.
func checkFor(host bool) func(string, *url.URL) bool {
	if host {
		return allowed
	}
	return phoneAllowed
}

var epochID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

var frameQuery = regexp.MustCompile(`^after=([0-9a-f]{32})$`)

// FrameAfter accepts a single opaque frame tag in its canonical wire form.
func FrameAfter(query string) (string, bool) {
	match := frameQuery.FindStringSubmatch(query)
	if match == nil {
		return "", false
	}
	return match[1], true
}

func validCursorQuery(rawQuery string) bool {
	if rawQuery == "" {
		return true
	}
	fields := strings.Split(rawQuery, "&")
	if len(fields) > 2 {
		return false
	}
	var after string
	var hasEpoch bool
	for _, field := range fields {
		key, value, _ := strings.Cut(field, "=")
		switch key {
		case "after":
			if after != "" || value == "" {
				return false
			}
			after = value
		case "epoch":
			if hasEpoch || !epochID.MatchString(value) {
				return false
			}
			hasEpoch = true
		default:
			return false
		}
	}
	if after == "" {
		return false
	}
	for _, digit := range after {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	_, err := strconv.ParseUint(after, 10, 64)
	return err == nil
}

func allowed(method string, u *url.URL) bool {
	if u == nil || u.RawPath != "" || u.Opaque != "" || u.User != nil || u.Fragment != "" || u.ForceQuery {
		return false
	}
	if u.Path == NotificationPath {
		return method == http.MethodGet && validCursorQuery(u.RawQuery)
	}
	if forkAllowed(method, u) {
		return true
	}
	if u.Path == "/api/mobile/cli/sessions" && u.RawQuery == "archived=true" {
		return method == http.MethodGet
	}
	if u.RawQuery == "" {
		switch u.Path {
		case "/api/mobile/browser/open", "/api/mobile/desktop/open", "/api/mobile/device":
			return method == http.MethodPost
		case "/api/mobile/cli/projects", "/api/mobile/ui/manifest":
			return method == http.MethodGet
		case "/api/mobile/cli/sessions", "/api/mobile/browser/favorites", "/api/mobile/browser/history":
			return method == http.MethodGet || method == http.MethodPost
		}
	}
	if uiFilePath.MatchString(u.Path) {
		return method == http.MethodGet && u.RawQuery == ""
	}
	if match := surfacePath.FindStringSubmatch(u.Path); match != nil {
		if match[1] == "upload" {
			return method == http.MethodPost && u.RawQuery == "" && strings.HasPrefix(u.Path, "/api/mobile/desktop/")
		}
		if u.RawQuery == "" {
			return (match[1] == "frame" && method == http.MethodGet) || (match[1] != "frame" && method == http.MethodPost)
		}
		_, ok := FrameAfter(u.RawQuery)
		return ok && match[1] == "frame" && method == http.MethodGet
	}
	if match := terminalPath.FindStringSubmatch(u.Path); match != nil {
		switch {
		case u.Path == "/api/mobile/cli/terminals":
			return u.RawQuery == "" && (method == http.MethodGet || method == http.MethodPost)
		case match[1] != "":
			return method == http.MethodPost && u.RawQuery == ""
		}
		return method == http.MethodGet && (u.RawQuery == "" || terminalQuery.MatchString(u.RawQuery))
	}
	match := sessionPath.FindStringSubmatch(u.Path)
	if match == nil {
		return false
	}
	if match[1] != "" {
		return method == http.MethodPost && u.RawQuery == ""
	}
	if method != http.MethodGet {
		return false
	}
	return validCursorQuery(u.RawQuery)
}

// Reply carries only application data. Browser cookies, redirects, hop headers
// and upstream authentication fields never cross the device link.
type Reply struct {
	Status      int
	ContentType string
	Body        []byte
}

type performFunc func(context.Context, string, string, []byte) (*Reply, error)

type transportError struct{ err error }

func (e transportError) Error() string { return e.err.Error() }
func (e transportError) Unwrap() error { return e.err }

// IsTransportError reports whether err indicates a broken underlying transport
// rather than an application-level rejection, unexpected status, or size limit.
func IsTransportError(err error) bool {
	var target transportError
	return errors.As(err, &target)
}

func limited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, transportError{errors.New("payload could not be read")}
	}
	if int64(len(data)) > limit {
		return nil, errors.New("payload exceeds limit")
	}
	return data, nil
}

// operations checks the method and route before reading data. Callers establish
// the peer identity or the local browser session before invoking this handler.
// host selects the host's exact list of routes; the phone's side passes any
// plain mobile route on and leaves the list to the host.
func operations(do performFunc, host bool) http.Handler {
	check := checkFor(host)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !check(r.Method, r.URL) {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost {
			kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if kind != "application/json" {
				http.Error(w, "JSON is required", http.StatusUnsupportedMediaType)
				return
			}
		}
		body, err := limited(r.Body, maxRequest)
		if err != nil {
			http.Error(w, "request body too large or unreadable", http.StatusRequestEntityTooLarge)
			return
		}
		if r.Method == http.MethodGet && len(body) != 0 {
			http.Error(w, "GET must not have a body", http.StatusBadRequest)
			return
		}
		reply, err := do(r.Context(), r.Method, r.URL.RequestURI(), body)
		if err != nil {
			http.Error(w, "与电脑的连接已中断。请检查手机网络和电脑上的 Cage，再重新读取会话。", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", reply.ContentType)
		w.WriteHeader(reply.Status)
		if reply.Status != http.StatusNoContent {
			_, _ = w.Write(reply.Body)
		}
	})
}

func request(ctx context.Context, client http.RoundTripper, origin, method, path string, body []byte, localOrigin bool) (*Reply, error) {
	u, err := url.ParseRequestURI(path)
	if err != nil || u.IsAbs() || u.Host != "" || !checkFor(localOrigin)(method, u) || len(body) > maxRequest || (method == http.MethodGet && len(body) > 0) {
		return nil, errors.New("mobile operation refused")
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid mobile operation")
	}
	req.GetBody = nil // A mutation with a lost response is never replayed here.
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if localOrigin {
		req.Header.Set("Origin", origin)
	}
	res, err := client.RoundTrip(req)
	if err != nil {
		return nil, transportError{errors.New("mobile operation interrupted")}
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || (res.StatusCode >= 300 && res.StatusCode < 400) {
		return nil, errors.New("unexpected mobile response status")
	}
	data, err := limited(res.Body, maxResponse)
	if err != nil {
		return nil, err
	}
	contentType := "text/plain; charset=utf-8"
	if kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type")); kind == "application/json" {
		contentType = "application/json"
	}
	return &Reply{res.StatusCode, contentType, data}, nil
}
