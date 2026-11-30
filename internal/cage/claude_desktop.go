package cage

import (
	_ "embed"
	"strconv"
	"time"
)

//go:embed claude-desktop-install.sh
var claudeDesktopInstall string

//go:embed claude-desktop-session.sh
var claudeDesktopSession string

//go:embed claude-desktop-open.sh
var claudeDesktopOpen string

//go:embed claude-desktop-start.sh
var claudeDesktopStart string

//go:embed desktop-start.sh
var desktopStart string

// ClaudeDesktopStartTimeout is the unit's TimeoutStartSec: how long Claude
// Desktop may take from the start of its unit to its first window. It is the
// only limit on that start; the session and cage-claude-start follow the unit
// instead of keeping limits of their own (see desktop-start.sh). Issue #1177:
// on a 2 vCPU WHPX guest under host load, Electron takes one to three minutes.
const ClaudeDesktopStartTimeout = 180 * time.Second

// claudeDesktopStopTimeout is the unit's TimeoutStopSec. A start that ends
// unsuccessfully stops the unit, which may take this long in addition.
const claudeDesktopStopTimeout = 20 * time.Second

// ClaudeDesktopOpenTimeout bounds the host's call to cage-claude-start. It
// stays above everything that call may wait for in the guest: the whole start,
// then stopping a start that failed.
const ClaudeDesktopOpenTimeout = ClaudeDesktopStartTimeout + claudeDesktopStopTimeout + 10*time.Second

//go:embed guest-open.sh
var guestOpen string

//go:embed browser-login.mjs
var browserLogin string

//go:embed desktop-finish.sh
var desktopFinish string

//go:embed desktop-identity.py
var desktopIdentity string

//go:embed desktop-history.py
var desktopHistory string

//go:embed desktop-auth-browser.py
var desktopAuthBrowser string

// AccountBrowserSupportScript installs the account Desktop's browser opener.
func AccountBrowserSupportScript() string {
	return "sudo tee /usr/local/lib/desktop-finish.sh >/dev/null <<'DESKTOP_FINISH'\n" + desktopFinish + "\nDESKTOP_FINISH\n" +
		"sudo tee /usr/local/lib/desktop-auth-browser.py >/dev/null <<'DESKTOP_AUTH_BROWSER'\n" + desktopAuthBrowser + "\nDESKTOP_AUTH_BROWSER\nsudo chmod 0755 /usr/local/lib/desktop-auth-browser.py\n"
}

func guestOpenScript() string {
	return "sudo tee /usr/local/lib/desktop-identity.py >/dev/null <<'DESKTOP_IDENTITY'\n" + desktopIdentity + "\nDESKTOP_IDENTITY\n" +
		AccountBrowserSupportScript() +
		"sudo tee /usr/local/lib/browser-login.mjs >/dev/null <<'CAGE_BROWSER_LOGIN'\n" + browserLogin + "\nCAGE_BROWSER_LOGIN\n" +
		"sudo tee /usr/local/bin/cage-open >/dev/null <<'CAGE_OPEN_URL'\n" + guestOpen + "\nCAGE_OPEN_URL\nsudo chmod 0755 /usr/local/bin/cage-open\nsudo ln -sf /usr/local/bin/cage-open /usr/local/bin/xdg-open\n" + `
sudo install -d -m 0755 /usr/local/share/applications
printf '%s\n' '[Desktop Entry]' 'Type=Application' 'Name=Browser' 'NoDisplay=true' 'Exec=/usr/local/bin/cage-open %u' 'MimeType=x-scheme-handler/http;x-scheme-handler/https;' | sudo tee /usr/local/share/applications/workbench-web.desktop >/dev/null
sudo -H -u cage xdg-mime default workbench-web.desktop x-scheme-handler/http x-scheme-handler/https
`
}

func ClaudeDesktopInstallScript() string {
	return ToolInstallPrelude() + claudeDesktopInstall + "\n" + ClaudeDesktopProvisionScript()
}

// DesktopFileSupportScript installs the session FileChooser portal helper and
// the start helper every desktop session uses, and syncs the shared host
// transfer workspace. Each way of opening a desktop session runs it first.
func DesktopFileSupportScript() string {
	return fileInputScript() +
		"sudo tee /usr/local/lib/desktop-start.sh >/dev/null <<'DESKTOP_START'\n" + desktopStart + "\nDESKTOP_START\n" + `
sudo install -d -m 0755 /etc/claude-cage
sudo python3 - <<'CAGE_DESKTOP_DOWNLOAD_CONFIG'
import json, os
from pathlib import Path
source = Path('/etc/claude-cage/browser-control.json')
if source.exists():
    with source.open() as config:
        workspace = json.load(config)['workspace']
    destination = Path('/etc/claude-cage/desktop-downloads.json')
    destination.write_text(json.dumps({'workspace': workspace}))
    os.chmod(destination, 0o644)
CAGE_DESKTOP_DOWNLOAD_CONFIG
`
}

// Provisioning is independent of the browser and never restarts it. Desktop
// services are deliberately not enabled at boot: the user opens the app.
func ClaudeDesktopProvisionScript() string {
	return "set -euo pipefail\n" + clientRuntimeScript() + sharedClipboardScript() + nativeInputScript() + DesktopFileSupportScript() + displayGovernorScript() +
		"sudo install -d -m 0755 /etc/claude-cage\n" +
		"sudo tee /usr/local/lib/desktop-history.py >/dev/null <<'DESKTOP_HISTORY'\n" + desktopHistory + "\nDESKTOP_HISTORY\n" +
		"sudo tee /usr/local/bin/cage-claude-session >/dev/null <<'CAGE_CLAUDE_SESSION'\n" + claudeDesktopSession + "\nCAGE_CLAUDE_SESSION\n" +
		"sudo tee /usr/local/bin/cage-claude-open >/dev/null <<'CAGE_CLAUDE_OPEN'\n" + claudeDesktopOpen + "\nCAGE_CLAUDE_OPEN\n" +
		"sudo tee /usr/local/bin/cage-claude-start >/dev/null <<'CAGE_CLAUDE_START'\n" + claudeDesktopStart + "\nCAGE_CLAUDE_START\n" +
		"sudo chmod 0755 /usr/local/bin/cage-claude-session /usr/local/bin/cage-claude-open /usr/local/bin/cage-claude-start\n" + guestOpenScript() + `
printf 'cage-browser ALL=(cage) NOPASSWD: /usr/local/bin/cage-claude-open *\n' | sudo tee /etc/sudoers.d/cage-claude-desktop >/dev/null
sudo chmod 0440 /etc/sudoers.d/cage-claude-desktop
sudo tee /etc/claude-cage/desktop-openbox.xml >/dev/null <<'CAGE_CLAUDE_WINDOWS'
<?xml version="1.0" encoding="UTF-8"?>
<openbox_config xmlns="http://openbox.org/3.4/rc">
<focus><focusNew>yes</focusNew><followMouse>no</followMouse></focus>
<desktops><number>1</number></desktops>
<applications><application type="normal"><decor>no</decor><maximized>yes</maximized></application></applications>
</openbox_config>
CAGE_CLAUDE_WINDOWS
sudo tee /etc/systemd/system/cage-claude-desktop.service >/dev/null <<'CAGE_CLAUDE_UNIT'
[Unit]
Description=Claude Desktop in Cage
[Service]
Type=notify
NotifyAccess=all
User=cage
WorkingDirectory=/home/cage
Environment=HOME=/home/cage
EnvironmentFile=/etc/claude-cage/environment
RuntimeDirectory=cage-desktop
RuntimeDirectoryMode=0700
ExecStart=/usr/local/bin/cage-log-run /usr/local/bin/cage-claude-session
ExecStop=/bin/bash /usr/local/lib/desktop-finish.sh /run/cage-desktop cage-claude-desktop.service
LogNamespace=cage
KillMode=control-group
TimeoutStartSec=` + unitSeconds(ClaudeDesktopStartTimeout) + `
TimeoutStopSec=` + unitSeconds(claudeDesktopStopTimeout) + `
CAGE_CLAUDE_UNIT
sudo systemctl daemon-reload
`
}

func unitSeconds(d time.Duration) string {
	return strconv.Itoa(int(d / time.Second))
}
