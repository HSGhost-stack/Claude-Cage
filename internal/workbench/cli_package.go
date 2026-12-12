package workbench

import (
	"context"
	_ "embed"
	"os"
	"path/filepath"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

//go:embed cli_package.py
var cliPackageScript string

func cliPackageCommand(args ...string) []string {
	return append([]string{"python3", "-I", "-c", cliPackageScript}, args...)
}

// The environment may be stopped when a plugin is removed. Record only
// plugins with managed packages, and retry cleanup at plugin startup.
func (s *Server) queueCLIUninstall(m *hostbridge.Manifest) {
	if m == nil {
		return
	}
	for _, cli := range m.CLIApps() {
		if cli.NPM != "" {
			dir := filepath.Join(s.profile, "cli-uninstall")
			err := os.MkdirAll(dir, 0o700)
			if err == nil {
				err = os.WriteFile(filepath.Join(dir, m.Name), nil, 0o600)
			}
			if err != nil {
				diagnostics.Log("warn", "cli", "could not schedule package cleanup: "+err.Error())
			}
			return
		}
	}
}

func (s *Server) cleanRemovedCLIApps() {
	dir := filepath.Join(s.profile, "cli-uninstall")
	entries, _ := os.ReadDir(dir)
	if len(entries) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(s.lifetimeContext(), 15*time.Second)
	defer cancel()
	for _, entry := range entries {
		name := entry.Name()
		if !hostbridge.ValidPluginName(name) || !entry.Type().IsRegular() {
			continue
		}
		// If reinstalled in the meantime, let the next launch prune old
		// versions. A missing plugin folder is required for removal.
		if _, err := os.Lstat(filepath.Join(s.hostPluginDir(), name)); os.IsNotExist(err) {
			if _, err := s.guest(ctx, "exec "+shellescape.QuoteCommand(cliPackageCommand("remove", name))); err != nil {
				continue
			}
		} else if err != nil {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}
