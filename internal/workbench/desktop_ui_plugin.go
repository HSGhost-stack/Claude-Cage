package workbench

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/appupdate/catalog"
	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

const desktopUIFeed = "https://raw.githubusercontent.com/HSGhost-stack/cage-plugins/main/desktop-ui/"

//go:embed desktop_ui.json
var desktopUIDefault []byte

//go:embed desktop_ui_boot.js
var desktopUIBoot []byte

func (s *Server) desktopWorkbench(bundled http.Handler) http.Handler {
	var config mobilelink.UIManifest
	if s.profile == "" || json.Unmarshal(desktopUIDefault, &config) != nil || !workbenchUIVersion.MatchString(config.PluginVersion) {
		return bundled
	}
	return &desktopUIHandler{
		bundled: bundled, lifetime: s.lifetimeContext,
		feed: workbenchUIFeedClient{
			desktop: true, base: desktopUIFeed, host: version.Version, bundled: config.PluginVersion,
			cache:  filepath.Join(s.profile, "desktop-ui", "workbench.pack"),
			client: hostMarketClient(), verify: catalog.VerifyChecksums,
		},
	}
}

// The Vite base contains the immutable release version. Hold the first two
// releases in use until shutdown, so a lazy import in another window never
// receives a different file. Further updates are staged for the next run.
type desktopUIHandler struct {
	bundled       http.Handler
	lifetime      func() context.Context
	feed          workbenchUIFeedClient
	updates       workbenchUIUpdates
	mu            sync.Mutex
	first, latest *workbenchUIPlugin
}

func (h *desktopUIHandler) pin(next *workbenchUIPlugin) *workbenchUIPlugin {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.first == nil {
		h.first, h.latest = next, next
	} else if h.latest == h.first && !version.AtLeast(h.first.list.PluginVersion, next.list.PluginVersion) {
		h.latest = next
	}
	return h.latest
}

func (h *desktopUIHandler) asset(path string) []byte {
	release, name, ok := strings.Cut(path, "/")
	if !ok || name == "index.html" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, snapshot := range []*workbenchUIPlugin{h.latest, h.first} {
		if snapshot != nil && snapshot.list.PluginVersion == release {
			return snapshot.files[name]
		}
	}
	return nil
}

func (h *desktopUIHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/desktop-ui/boot.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		http.ServeContent(w, r, "boot.js", time.Time{}, bytes.NewReader(desktopUIBoot))
		return
	case strings.HasPrefix(path, "/desktop-ui/"):
		data := h.asset(strings.TrimPrefix(path, "/desktop-ui/"))
		if data == nil {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, path, time.Time{}, bytes.NewReader(data))
		return
	case path == "/" && r.URL.Query().Get("cage-bundled") != "1":
		if next := h.updates.selectPlugin(r.Context(), h.lifetime(), h.feed, 250*time.Millisecond); next != nil {
			page := h.pin(next)
			body := page.files["index.html"]
			// Keep the fallback guard outside the replaceable UI and CSP intact.
			guard := []byte(`<head><script src="/desktop-ui/boot.js" data-release="` + page.list.PluginVersion + `"></script>`)
			body = bytes.Replace(body, []byte("<head>"), guard, 1)
			w.Header().Set("X-Cage-Desktop-UI", page.list.PluginVersion)
			http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(body))
			return
		}
	}
	h.bundled.ServeHTTP(w, r)
}
