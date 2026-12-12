package mobilelink

import (
	"context"
	"crypto/subtle"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

// A plugin's page on the phone runs in a sandboxed frame with no origin of
// its own: it carries no cookie, so its files cannot be served behind the
// page's session. They are served under a path with a secret part that only
// the phone's page is told (/link-shell.json), fetched from the computer
// (/api/mobile/views/files/...), and with a policy that lets the page load
// its own files and reach nothing else; it talks to the phone's page only.

const pluginViewPrefix = "/plugin-views/"

var pluginViewPath = regexp.MustCompile(`^([a-z0-9][a-z0-9-]{0,63})/([a-z0-9][a-z0-9-]{0,39})/([A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)*)$`)

var pluginViewTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8", ".json": "application/json", ".svg": "image/svg+xml", ".png": "image/png",
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".ico": "image/x-icon",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".wasm": "application/wasm",
}

func (b *Browser) servePluginView(w http.ResponseWriter, r *http.Request) {
	key, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, pluginViewPrefix), "/")
	match := pluginViewPath.FindStringSubmatch(rest)
	if r.Host != b.origin.Host || r.Method != http.MethodGet || r.URL.RawQuery != "" || r.URL.RawPath != "" || b.viewKey == "" ||
		subtle.ConstantTimeCompare([]byte(key), []byte(b.viewKey)) != 1 || match == nil || len(rest) > 400 {
		http.NotFound(w, r)
		return
	}
	for _, segment := range strings.Split(match[3], "/") {
		if segment == "." || segment == ".." {
			http.NotFound(w, r)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	reply, err := b.client.Do(ctx, http.MethodGet, "/api/mobile/views/files/"+rest, nil)
	if err != nil || reply.Status != http.StatusOK {
		http.NotFound(w, r)
		return
	}
	kind := pluginViewTypes[strings.ToLower(path.Ext(match[3]))]
	if kind == "" {
		kind = "application/octet-stream"
	}
	own := b.origin.String() + pluginViewPrefix + key + "/" + match[1] + "/"
	header := w.Header()
	header.Set("Content-Security-Policy", "default-src 'none'; script-src "+own+"; style-src "+own+" 'unsafe-inline'; img-src "+own+
		" data:; media-src data: blob:; font-src "+own+"; connect-src 'none'; frame-src 'none'; worker-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors "+
		b.origin.String()+"; sandbox allow-scripts")
	header.Set("Access-Control-Allow-Origin", "*")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cache-Control", "no-store")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Content-Type", kind)
	_, _ = w.Write(reply.Body)
}
