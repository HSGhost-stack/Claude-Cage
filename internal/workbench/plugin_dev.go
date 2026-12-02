package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// Where an installed plugin came from.
const (
	pluginOriginDraft   = "draft"
	pluginOriginMarket  = "market"
	pluginOriginDefault = "default"
)

// pluginOrigin is where an installed plugin came from, and, for one the user
// installed from a draft to run inside the environment, whether development
// mode installs its later versions without review.
type pluginOrigin struct {
	Source string `json:"source"`
	Kind   string `json:"kind"`
	// Dev is development mode, off until the user turns it on. It is only
	// available for a draft the user reviewed and installed to run inside
	// the environment.
	Dev        bool   `json:"dev,omitempty"`
	ReviewedAt string `json:"reviewed_at,omitempty"`
	// LastReload and LastVersion describe the latest version development
	// mode installed.
	LastReload  string `json:"last_reload,omitempty"`
	LastVersion string `json:"last_version,omitempty"`
}

var pluginOriginsMu sync.Mutex

func (s *Server) pluginOriginsPath() string { return filepath.Join(s.profile, "plugin-origins.json") }

func (s *Server) readPluginOrigins() map[string]pluginOrigin {
	origins := map[string]pluginOrigin{}
	data, err := os.ReadFile(s.pluginOriginsPath())
	if err != nil {
		return origins
	}
	var file struct {
		Plugins map[string]pluginOrigin `json:"plugins"`
	}
	// A file that cannot be read records nothing, so nothing is reloaded
	// without review.
	if json.Unmarshal(data, &file) == nil && file.Plugins != nil {
		origins = file.Plugins
	}
	return origins
}

func (s *Server) updatePluginOrigins(change func(map[string]pluginOrigin)) {
	pluginOriginsMu.Lock()
	defer pluginOriginsMu.Unlock()
	origins := s.readPluginOrigins()
	change(origins)
	if err := writePrivate(s.pluginOriginsPath(), struct {
		Version int                     `json:"version"`
		Plugins map[string]pluginOrigin `json:"plugins"`
	}{1, origins}); err != nil {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("write plugin-origins.json error=%v", err))
	}
}

func (s *Server) pluginOriginOf(name string) (pluginOrigin, bool) {
	pluginOriginsMu.Lock()
	defer pluginOriginsMu.Unlock()
	origin, found := s.readPluginOrigins()[name]
	return origin, found
}

// recordPluginOrigin notes where the plugin now installed came from. A
// reviewed install from a draft to run inside the environment makes
// development mode available, but off: only the user turns it on, on the
// plugin page. A later reviewed install of the same draft keeps the user's
// choice; any other source, or moving it to this computer, turns it off.
func (s *Server) recordPluginOrigin(name, source, kind string) {
	s.updatePluginOrigins(func(origins map[string]pluginOrigin) {
		previous, found := origins[name]
		origin := pluginOrigin{Source: source, Kind: kind}
		if source == pluginOriginDraft {
			origin.ReviewedAt = time.Now().UTC().Format(time.RFC3339)
			origin.Dev = kind == hostbridge.KindGuest && devModeAvailable(previous, found) && previous.Dev
		}
		origins[name] = origin
	})
}

func (s *Server) forgetPluginOrigin(name string) {
	s.updatePluginOrigins(func(origins map[string]pluginOrigin) { delete(origins, name) })
}

// devModeAvailable reports whether the plugin could use development mode:
// the user installed it from a draft, after review, to run inside the
// environment.
func devModeAvailable(origin pluginOrigin, found bool) bool {
	return found && origin.Source == pluginOriginDraft && origin.Kind == hostbridge.KindGuest && origin.ReviewedAt != ""
}

// setPluginDevMode turns development mode on or off for a plugin that can
// use it.
func (s *Server) setPluginDevMode(name string, on bool) error {
	origin, found := s.pluginOriginOf(name)
	if !devModeAvailable(origin, found) {
		return errors.New("只有审查安装过、在环境内运行的草稿插件才有开发模式")
	}
	s.updatePluginOrigins(func(origins map[string]pluginOrigin) {
		origin := origins[name]
		origin.Dev = on
		origins[name] = origin
	})
	return nil
}

// devReloadDelay is how long development mode waits before starting the
// tools again, so the call that submitted the draft is answered first.
var devReloadDelay = time.Second

// devReload installs a newly submitted version of a draft in development
// mode, if the draft may be: the user installed it once after review to run
// inside the environment, kept development mode on, and the new version
// changes nothing beyond its own code (see devSurfaceChanges). It says what
// was done, for the one who submitted it, or "" when development mode does
// not apply. The tools start again a moment later, after the call that
// submitted the draft has been answered.
func (s *Server) devReload(ctx context.Context, name string) string {
	origin, found := s.pluginOriginOf(name)
	if !devModeAvailable(origin, found) || !origin.Dev {
		return ""
	}
	before := s.installedManifest(name)
	if before == nil || before.Kind != hostbridge.KindGuest {
		return ""
	}
	if !s.op.TryLock() {
		return "The app is busy, so this version was not installed automatically; the user can install it from the pending drafts."
	}
	locked := true
	defer func() {
		if locked {
			s.op.Unlock()
		}
	}()
	_, _, digest, err := s.snapshotDraft(ctx, name)
	if err != nil {
		return "This version could not be read back for automatic installation (" + err.Error() + "); the user can review it in the pending drafts."
	}
	translated, _, err := hostbridge.ValidateDraftDir(filepath.Join(s.draftReviewDir(), name), name, hostbridge.KindGuest, "")
	if err != nil {
		return "This version is waiting for the user's review: " + err.Error()
	}
	if changes := devSurfaceChanges(*before, translated); len(changes) > 0 {
		return "This version changes " + strings.Join(changes, ", ") + " since the version the user installed, so it waits for the user's review in the pending drafts."
	}
	result, err := s.installDraftCopy(ctx, name, hostbridge.KindGuest, digest, true)
	if err != nil {
		return "Installing this version automatically failed, so it waits in the pending drafts: " + err.Error()
	}
	s.updatePluginOrigins(func(origins map[string]pluginOrigin) {
		origin := origins[name]
		origin.LastReload = time.Now().UTC().Format(time.RFC3339)
		origin.LastVersion = translated.Version
		origins[name] = origin
	})
	diagnostics.Log("info", "host-tools", fmt.Sprintf("development mode installed plugin=%s version=%s", name, translated.Version))
	// The lock passes to the reload, which starts after this call returns.
	locked = false
	go func() {
		defer s.op.Unlock()
		time.Sleep(devReloadDelay)
		if err := s.reloadAndVerify(name, result.aside, result.undo); err != nil {
			diagnostics.Log("warn", "host-tools", fmt.Sprintf("development mode reload plugin=%s error=%v", name, err))
			return
		}
		s.finishDraftInstall(name)
	}()
	return fmt.Sprintf("Its permissions, target, settings, openUrls and desktop apps are unchanged since the user's review, so version %s was installed automatically and loads in a moment. Tools added or renamed appear in new sessions only.", translated.Version)
}
