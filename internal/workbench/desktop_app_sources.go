package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/Lee-xeo/Claude-Cage/internal/desktopreview"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

type desktopAppInstallPlan struct {
	script           string
	httpsHosts       []string
	allowedAPTAppID  string
	unreviewedPlugin string
}

func prepareDesktopAppInstall(t desktopAppTarget, review desktopreview.Document) (desktopAppInstallPlan, error) {
	var plan desktopAppInstallPlan

	archive, digest, err := hostbridge.ArchivePlugin(t.dir, t.plugin)
	if hosts := review.Hosts(t.plugin, t.app.ID, digest); err == nil && len(hosts) > 0 {
		// The installed files may be updated while the operation is queued.
		// Take every installer input, including the resolver, from the verified bytes.
		root, err := os.MkdirTemp("", "desktop-install-*")
		if err != nil {
			return plan, err
		}
		defer os.RemoveAll(root)
		manifest, err := hostbridge.InstallArchive(archive, t.plugin, root, version.Version)
		if err != nil {
			return plan, err
		}
		if manifest.Kind != hostbridge.KindGuest || manifest.Contributes == nil {
			return plan, errors.New("插件未提供已审核的桌面应用")
		}
		idx := slices.IndexFunc(manifest.Contributes.DesktopApps, func(app hostbridge.DesktopApp) bool { return app.ID == t.app.ID })
		if idx < 0 {
			return plan, errors.New("插件未提供已审核的桌面应用")
		}
		t.app = manifest.Contributes.DesktopApps[idx]
		t.dir = filepath.Join(root, t.plugin)
		// Google's 2.42.0 Linux archives renamed the executable on both
		// architectures. Keep the installed 0.1.x manifest and its digest.
		if t.plugin == "antigravity-app" && t.app.ID == "antigravity" &&
			t.app.Source.Type == hostbridge.SourceArchive && len(t.app.Command) > 0 && t.app.Command[0] == "antigravity" {
			t.archiveLauncher = "antigravity-app"
		}
		plan.httpsHosts = hosts
	} else {
		plan.unreviewedPlugin = t.plugin
	}
	if t.app.Source.Type == hostbridge.SourceApt {
		plan.allowedAPTAppID = t.id
	}
	script, err := desktopAppInstallScript(t)
	if err != nil {
		return plan, err
	}
	plan.script = script
	return plan, nil
}
