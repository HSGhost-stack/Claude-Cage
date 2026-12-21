#!/usr/bin/python3
"""Open external links in the current Linux Desktop's own display and network."""
from contextlib import closing
import json
import os
import re
import shutil
import secrets
import threading
from http.server import BaseHTTPRequestHandler
from socketserver import TCPServer
import signal
import socket
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from urllib.parse import parse_qs, quote, urlsplit

LANG_RE = re.compile(r"^[A-Za-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$")
POSIX_LOCALE_RE = re.compile(r"^([A-Za-z]{2,3})_([A-Za-z]{2,3})(?:\.[^@\s]+)?(?:@[^\s]+)?$")
DESKTOP_UPDATE_LOCALE_RE = re.compile(r"^[A-Za-z0-9-]+$")
DESKTOP_UPDATE_OPENER = "/usr/local/bin/xdg-open"


def claude_desktop_update(url):
    if url.scheme != "https" or url.username or url.password or url.port not in (None, 443):
        return False
    if (url.hostname or "").lower() != "code.claude.com" or url.fragment != "update":
        return False
    path = url.path.rstrip("/")
    if path == "/docs/desktop-linux":
        return True
    if path.startswith("/docs/") and path.endswith("/desktop-linux"):
        locale = path[len("/docs/"):-len("/desktop-linux")]
        return bool(DESKTOP_UPDATE_LOCALE_RE.fullmatch(locale))
    return False


def request_desktop_update():
    # Direct delivery succeeds in the shared network namespace. Account Desktops
    # running in an isolated network namespace cross into PID 1's netns to reach
    # the local workbench event stream, matching account-routes/*/open.
    commands = [
        [DESKTOP_UPDATE_OPENER, "--desktop-update"],
        [
            "sudo", "-n", "nsenter", "--net=/proc/1/ns/net",
            "setpriv", f"--reuid={os.getuid()}", f"--regid={os.getgid()}", "--init-groups",
            DESKTOP_UPDATE_OPENER, "--desktop-update",
        ],
    ]
    for command in commands:
        try:
            result = subprocess.run(
                command,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                timeout=5,
            )
            if result.returncode == 0:
                return True
        except (OSError, subprocess.SubprocessError):
            continue
    return False


def valid_language(value):
    value = (value or "").strip()
    return value if LANG_RE.match(value) else ""


def language_from_locale(value):
    match = POSIX_LOCALE_RE.match((value or "").strip())
    if not match:
        return ""
    return valid_language(f"{match.group(1).lower()}-{match.group(2).upper()}")


def read_env_file_language(path):
    try:
        for line in Path(path).read_text(encoding="utf-8", errors="replace").splitlines():
            key, sep, val = line.partition("=")
            if sep and key.strip() == "BROWSER_LANG":
                lang = valid_language(val.strip().strip("'\""))
                if lang:
                    return lang
    except OSError:
        pass
    return ""


def resolve_language(env=None, runtime_dir="", env_file="/etc/workbench/browser.env"):
    env = os.environ if env is None else env
    runtime_dir = runtime_dir or env.get("XDG_RUNTIME_DIR", "")
    if runtime_dir:
        try:
            lang = valid_language(Path(runtime_dir, "browser-language").read_text(encoding="utf-8", errors="replace"))
            if lang:
                return lang
        except OSError:
            pass
    for candidate in (
        valid_language(env.get("BROWSER_LANG", "")),
        read_env_file_language(env_file),
        language_from_locale(env.get("LC_ALL", "")),
        language_from_locale(env.get("LANG", "")),
    ):
        if candidate:
            return candidate
    return "en-US"


def save_language_prefs(profile_dir, lang):
    default_dir = Path(profile_dir) / "Default"
    default_dir.mkdir(parents=True, exist_ok=True)
    prefs_path = default_dir / "Preferences"
    data = {}
    try:
        parsed = json.loads(prefs_path.read_text(encoding="utf-8"))
        if isinstance(parsed, dict):
            data = parsed
    except (OSError, ValueError):
        pass
    intl = data.get("intl")
    if not isinstance(intl, dict):
        intl = {}
        data["intl"] = intl
    # A stock Chromium lists the base language after a regional tag (en-US, en).
    languages = ",".join(dict.fromkeys([lang, lang.split("-")[0]]))
    intl["accept_languages"] = languages
    intl["selected_languages"] = languages
    tmp_path = prefs_path.with_name("Preferences.tmp")
    tmp_path.write_text(json.dumps(data), encoding="utf-8")
    os.chmod(tmp_path, 0o600)
    os.replace(tmp_path, prefs_path)


def clean_environment(env=None):
    source = os.environ if env is None else env
    return {k: v for k, v in source.items() if not k.upper().startswith("CAGE_")}


def browser_flags(profile_dir, lang):
    return [
        "--user-data-dir=" + str(profile_dir),
        "--no-first-run",
        "--no-default-browser-check",
        "--disable-quic",
        "--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
        "--disable-blink-features=AutomationControlled",
        "--lang=" + lang,
    ]


def sign_in(url):
    if url.scheme != "https" or url.username or url.password or url.port not in (None, 443):
        return False
    path = url.path.removeprefix("/cai/")
    if not path.startswith("/"):
        path = "/" + path
    official = {"claude.ai", "claude.com", "platform.claude.com", "platform.anthropic.com", "console.anthropic.com"}
    if url.hostname in official:
        roots = ("/login", "/auth", "/oauth", "/sso", "/sso-callback", "/magic-link", "/desktop/authorize", "/desktop/callback", "/api/auth")
        return any(path == root or path.startswith(root + "/") for root in roots)
    provider = ((url.hostname == "api.workos.com" and path.startswith("/sso/")) or
                (url.hostname == "accounts.google.com" and path.startswith("/o/oauth2/")))
    redirects = parse_qs(url.query, keep_blank_values=True).get("redirect_uri", [])
    if not provider or len(redirects) != 1:
        return False
    try:
        callback = urlsplit(redirects[0])
        return (callback.scheme == "https" and not callback.username and not callback.password
                and callback.port in (None, 443) and callback.hostname in official)
    except ValueError:
        return False


MAX_ADDRESS = 8192
CONTROLLER_OPEN_TIMEOUT = 20


def browser_address(address):
    if "\\" in address or len(address.encode("utf-8")) > MAX_ADDRESS or any(c.isspace() or ord(c) < 32 for c in address):
        raise ValueError("invalid browser address")
    if address in ("", "about:blank"):
        return address
    url = urlsplit(address)
    if url.scheme not in ("http", "https") or not url.hostname or url.username is not None or url.password is not None:
        raise ValueError("invalid browser address")
    return address


def send_account_address(path, address, login_id="", action="open"):
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as connection:
        connection.settimeout(5)
        connection.connect(str(path))
        data = browser_address(address).encode("utf-8")
        if login_id:
            data = (login_id + "\0" + action + "\0").encode("ascii") + data
        connection.sendall(data)
        connection.shutdown(socket.SHUT_WR)
        # Desktop can start the browser on demand.
        if action != "--finish-login" and not path.with_name("browser-only").is_file():
            connection.settimeout(CONTROLLER_OPEN_TIMEOUT + 1)
        return 0 if connection.recv(1) == b"1" else 1


def account_opener(args):
    if len(args) < 2 or not re.fullmatch(r"[a-f0-9]{24}", args[0]):
        return 2
    account, *args = args
    login_id = ""
    if args[0] == "--login-id":
        if len(args) < 3 or not re.fullmatch(r"[a-f0-9]{24}", args[1]):
            return 2
        login_id = args[1]
        args = args[2:]
    if len(args) != 1:
        return 2
    runtime = Path("/run", "desktop-" + account)
    path = runtime / "account-browser.sock"
    if args == ["--show-desktop"] and not login_id:
        return send_account_address(path, "", "0" * 24, "--show-desktop")
    if args[0] in ("--resume-login", "--finish-login"):
        if not login_id:
            return 2
        if args[0] == "--finish-login" and not path.exists():
            return 0
        return send_account_address(path, "", login_id, args[0])
    data = sys.stdin.buffer.read(MAX_ADDRESS + 1).decode("utf-8") if args[0] in ("--stdin", "--initial") else args[0]
    if args[0] == "--initial":
        return send_account_address(path, data, "0" * 24, "--initial")
    if login_id and args[0] == "--stdin":
        return send_account_address(path, data, login_id, "--stdin")
    return send_account_address(path, data, login_id)


def handle_login_address(pending, open_address, key, action, address):
    if action == "--finish-login":
        pending.pop(key, None)
        return
    if action == "--resume-login":
        if key not in pending:
            raise ValueError("login unavailable")
        address = pending[key][0]
    elif action not in ("open", "--stdin"):
        raise ValueError("invalid browser request")
    elif sign_in(urlsplit(address)):
        # Both BROWSER and xdg-open can be invoked for one request.
        # A manual click via --stdin must still reopen the same link.
        if action == "open" and key in pending and pending[key][0] == address:
            return
        open_address(address)
        pending[key] = (address, time.monotonic() + 900)
        return
    open_address(address)


def close_browser_windows(children):
    # Closing a top-level window lets the browser flush cookies on normal exit.
    # The same display can also contain Electron and other applications.
    from Xlib import X, display, error, protocol
    try:
        with closing(display.Display()) as connection:
            root = connection.screen().root
            clients = root.get_full_property(connection.intern_atom("_NET_CLIENT_LIST"), X.AnyPropertyType)
            windows = ([connection.create_resource_object("window", wid) for wid in clients.value]
                       if clients else root.query_tree().children)
            pids = {child.pid for child in children}
            wm_pid = connection.intern_atom("_NET_WM_PID")
            protocols = connection.intern_atom("WM_PROTOCOLS")
            close = connection.intern_atom("WM_DELETE_WINDOW")
            for window in windows:
                try:
                    owner = window.get_full_property(wm_pid, X.AnyPropertyType)
                    if owner and owner.value[0] in pids and close in (window.get_wm_protocols() or []):
                        window.send_event(protocol.event.ClientMessage(
                            window=window, client_type=protocols, data=(32, [close, X.CurrentTime, 0, 0, 0])))
                except error.BadWindow:
                    continue
            connection.sync()
    except (error.DisplayError, error.ConnectionClosedError):
        pass


def firefox_profile():
    return Path.home() / ".mozilla/firefox/default"


OLD_TOOLBAR = "#TabsToolbar, #nav-bar, #PersonalToolbar { visibility: collapse !important; }"
FIREFOX = "firefox-esr"
CHROME = "/usr/bin/google-chrome-stable"
CRASH_RESTORE = "browser.sessionstore.resume_from_crash"

# Only for upgrading profiles. Firefox copies user.js entries to prefs.js.
# Match the former values, never erase a preference by name alone.
OLD_STARTUP = {
    "browser.shell.checkDefaultBrowser": False,
    "browser.aboutwelcome.enabled": False,
    "browser.startup.homepage_override.mstone": "ignore",
    "browser.startup.page": 0,
    "browser.startup.couldRestoreSession.count": -1,
    CRASH_RESTORE: False,
    "network.trr.mode": 5,
    "network.http.http3.enable": False,
    "media.peerconnection.enabled": False,
    "focusmanager.testmode": False,
    "extensions.startupScanScopes": 8,
    "extensions.enabledScopes": 13,
    "browser.tabs.closeWindowWithLastTab": False,
    "browser.tabs.warnOnClose": False,
}

# A terminated WebDriver session can leave Firefox ESR's automation
# preferences on disk, including disabled security checks. This frozen
# migration list only applies with Firefox's own "applied" marker present.
OLD_AUTOMATION = {
    "app.normandy.api_url": "",
    "app.update.disabledForTesting": True,
    "apz.axis_lock.mode": 0,
    "apz.content_response_timeout": 60000,
    "browser.backup.enabled": False,
    "browser.contentblocking.introCount": 99,
    "browser.discovery.enabled": False,
    "browser.dom.window.dump.enabled": True,
    "browser.download.panel.shown": True,
    "browser.http.blank_page_with_error_response.enabled": True,
    "browser.ml.enable": False,
    "browser.newtabpage.activity-stream.asrouter.userprefs.cfr.features": False,
    "browser.newtabpage.activity-stream.showSponsoredTopSites": False,
    "browser.newtabpage.activity-stream.testing.shouldInitializeFeeds": False,
    "browser.pagethumbnails.capturing_disabled": True,
    "browser.region.network.url": "",
    "browser.safebrowsing.blockedURIs.enabled": False,
    "browser.safebrowsing.downloads.enabled": False,
    "browser.safebrowsing.malware.enabled": False,
    "browser.safebrowsing.phishing.enabled": False,
    "browser.search.update": False,
    CRASH_RESTORE: False,
    "browser.shell.checkDefaultBrowser": False,
    "browser.startup.couldRestoreSession.count": -1,
    "browser.startup.homepage_override.mstone": "ignore",
    "browser.tabs.remote.unloadDelayMs": 0,
    "browser.tabs.unloadOnLowMemory": False,
    "browser.tabs.warnOnClose": False,
    "browser.tabs.warnOnCloseOtherTabs": False,
    "browser.tabs.warnOnOpen": False,
    "browser.toolbars.bookmarks.visibility": "never",
    "browser.topsites.contile.enabled": False,
    "browser.translations.enable": False,
    "browser.urlbar.merino.endpointURL": "",
    "browser.urlbar.merino.ohttpConfigURL": "",
    "browser.urlbar.merino.ohttpRelayURL": "",
    "browser.urlbar.suggest.searches": False,
    "browser.usedOnWindows10.introURL": "",
    "browser.warnOnQuit": False,
    "datareporting.healthreport.documentServerURI": "http://%(server)s/dummy/healthreport/",
    "datareporting.healthreport.logging.consoleEnabled": False,
    "datareporting.healthreport.service.enabled": False,
    "datareporting.healthreport.service.firstRun": False,
    "datareporting.healthreport.uploadEnabled": False,
    "datareporting.policy.dataSubmissionEnabled": False,
    "datareporting.policy.dataSubmissionPolicyAccepted": False,
    "datareporting.policy.dataSubmissionPolicyBypassNotification": True,
    "datareporting.usage.uploadEnabled": False,
    "dom.disable_open_during_load": False,
    "dom.file.createInChild": True,
    "dom.input_events.security.minNumTicks": 0,
    "dom.input_events.security.minTimeElapsedInMS": 0,
    "dom.ipc.processPriorityManager.enabled": False,
    "dom.ipc.reportProcessHangs": False,
    "dom.max_chrome_script_run_time": 0,
    "dom.max_script_run_time": 0,
    "dom.navigation.navigationRateLimit.count": 0,
    "dom.permissions.testing.enabled": True,
    "dom.push.connection.enabled": False,
    "dom.screenorientation.allow-lock": True,
    "dom.successive_dialog_time_limit": 0,
    "extensions.autoDisableScopes": 0,
    "extensions.blocklist.detailsURL": "http://%(server)s/extensions-dummy/blocklistDetailsURL",
    "extensions.blocklist.itemURL": "http://%(server)s/extensions-dummy/blocklistItemURL",
    "extensions.enabledScopes": 5,
    "extensions.formautofill.addresses.enabled": False,
    "extensions.formautofill.creditCards.enabled": False,
    "extensions.getAddons.cache.enabled": False,
    "extensions.getAddons.discovery.api_url": "data:, ",
    "extensions.getAddons.get.url": "http://%(server)s/extensions-dummy/repositoryGetURL",
    "extensions.getAddons.search.browseURL": "http://%(server)s/extensions-dummy/repositoryBrowseURL",
    "extensions.hotfix.url": "http://%(server)s/extensions-dummy/hotfixURL",
    "extensions.installDistroAddons": False,
    "extensions.systemAddon.update.enabled": False,
    "extensions.update.background.url": "http://%(server)s/extensions-dummy/updateBackgroundURL",
    "extensions.update.enabled": False,
    "extensions.update.notifyUser": False,
    "extensions.update.url": "http://%(server)s/extensions-dummy/updateURL",
    "focusmanager.testmode": True,
    "general.useragent.updates.enabled": False,
    "geo.prompt.open_system_prefs": False,
    "geo.provider.network.url": "",
    "geo.provider.testing": True,
    "geo.wifi.scan": False,
    "identity.fxaccounts.auth.uri": "https://{server}/dummy/fxa",
    "mousewheel.allow_scrolling_more_than_one_page": True,
    "network.captive-portal-service.enabled": False,
    "network.connectivity-service.enabled": False,
    "network.http.prompt-temp-redirect": False,
    "network.manage-offline-status": False,
    "network.sntp.pools": "%(server)s",
    "permissions.isolateBy.userContext": True,
    "places.semanticHistory.featureGate": False,
    "privacy.trackingprotection.enabled": False,
    "privacy.trackingprotection.pbmode.enabled": False,
    "remote.prefs.recommended.applied": True,
    "security.certerrors.mitm.priming.enabled": False,
    "security.fileuri.strict_origin_policy": False,
    "security.notification_enable_delay": 0,
    "security.remote_settings.intermediates.enabled": False,
    "security.webauthn.related_origin_requests_mode": 1,
    "services.settings.loglevel": "off",
    "services.settings.server": "data:,#remote-settings-dummy/v1",
    "signon.autofillForms": False,
    "signon.management.page.breach-alerts.enabled": False,
    "signon.management.page.vulnerable-passwords.enabled": False,
    "signon.rememberSignons": False,
    "startup.homepage_welcome_url": "about:blank",
    "startup.homepage_welcome_url.additional": "",
    "telemetry.fog.test.localhost_port": -1,
    "termsofuse.bypassNotification": True,
    "threads.lower_mainthread_priority_in_background.enabled": False,
    "toolkit.startup.max_resumed_crashes": -1,
    "toolkit.telemetry.server": "https://%(server)s/telemetry-dummy/",
    "widget.windows.window_occlusion_tracking.enabled": False,
}


def pref_lines(values):
    return {f'user_pref("{key}", {json.dumps(value)});' for key, value in values.items()}


def replace_prefs(path, original, lines):
    content = "".join(lines)
    if content == original:
        return
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as out:
        out.write(content)
    os.replace(out.name, path)


def prepare_profile(profile, lang=""):
    profile.mkdir(mode=0o700, parents=True, exist_ok=True)
    startup = profile / "user.js"
    saved = profile / "prefs.js"
    original = startup.read_text() if startup.exists() else ""
    entries = set(original.splitlines())
    # Retire only our exact rule. Keep user styles, bookmarks and sessions.
    sheet = profile / "chrome/userChrome.css"
    if sheet.is_file():
        css = sheet.read_text()
        replace_prefs(sheet, css, [line for line in css.splitlines(keepends=True)
                                    if line.strip() != OLD_TOOLBAR])
    manifest = Path.home() / ".mozilla/native-messaging-hosts/desktop.tabs.json"
    if profile == firefox_profile() and manifest.is_file() and "tabs@desktop.local" in manifest.read_text():
        manifest.unlink()
    # A generated locale is identifiable even if Firefox copied it to
    # prefs.js. A later edit to either value wins over the environment.
    marker = "// Managed display language: "
    managed = set()
    for line in entries:
        if not lang or not line.startswith(marker):
            continue
        key, _, previous = line[len(marker):].partition(" ")
        if key in ("intl.locale.requested", "intl.accept_languages") and valid_language(previous):
            value = previous if key == "intl.locale.requested" else ",".join(dict.fromkeys([previous, previous.split("-")[0]]))
            managed.update(pref_lines({key: value}).intersection(entries))
    legacy = set()
    if ('user_pref("browser.startup.page", 0);' in entries and
            'user_pref("network.trr.mode", 5);' in entries):
        legacy = pref_lines(OLD_STARTUP)
        locale = re.search(r'^user_pref\("intl\.locale\.requested", "([A-Za-z0-9-]+)"\);$', original, re.M)
        if locale:
            old_lang = locale[1]
            old_pair = pref_lines({
                "intl.locale.requested": old_lang,
                "intl.accept_languages": ",".join(dict.fromkeys([old_lang, old_lang.split("-")[0]])),
            })
            if old_pair.issubset(entries):
                legacy.update(old_pair)
        legacy.intersection_update(entries)

    # Update prefs.js before removing the old startup entries, so a failed
    # migration can safely run again. Never replace the Firefox profile.
    if saved.exists() and legacy:
        content = saved.read_text()
        obsolete = legacy.copy()
        if 'user_pref("remote.prefs.recommended.applied", true);' in content:
            obsolete.update(pref_lines(OLD_AUTOMATION))
        replace_prefs(saved, content, [line for line in content.splitlines(keepends=True)
                                       if line.strip() not in obsolete])

    lines = [line for line in original.splitlines(keepends=True) if line.strip() not in legacy | managed
             and not (lang and line.startswith(marker))]
    # Firefox defers interrupted sessions for manual restore instead of
    # opening a recovery tab alongside the homepage. Keep explicit choices.
    defaults = {CRASH_RESTORE: False}
    if lang:
        defaults.update({
            "intl.accept_languages": ",".join(dict.fromkeys([lang, lang.split("-")[0]])),
            "intl.locale.requested": lang,
            "network.trr.mode": 5,
            "network.http.http3.enable": False,
            "media.peerconnection.enabled": False,
            "network.dns.disablePrefetch": True,
            "signon.rememberSignons": False,
        })
    if not saved.exists() and not original:
        defaults.update({"browser.shell.checkDefaultBrowser": False,
                         "browser.aboutwelcome.enabled": False,
                         "browser.startup.homepage_override.mstone": "ignore"})
    # A personal choice saved from the native UI also takes precedence.
    if saved.exists():
        lines_in_prefs = [line for line in saved.read_text().splitlines() if line.strip() not in managed]
    else:
        lines_in_prefs = []
    for key, value in defaults.items():
        if not any(line.strip().startswith(f'user_pref("{key}",') for line in lines + lines_in_prefs):
            if lines and not lines[-1].endswith("\n"):
                lines.append("\n")
            lines.append(f'user_pref("{key}", {json.dumps(value)});\n')
            if key.startswith("intl."):
                lines.append(marker + key + " " + lang + "\n")
    replace_prefs(startup, original, lines)


def handoff(address, standalone=False):
    # Keep authorization parameters out of ps and service diagnostics. A
    # loopback redirect is consumed once and expires even on startup failure.
    parts = urlsplit(browser_address(address))
    if parts.scheme not in ("http", "https"):
        return address
    # The homepage may wait behind a first-run dialog. Simple origins
    # have no credentials or path data and need no temporary redirect.
    if parts.path in ("", "/") and not parts.query and not parts.fragment:
        return address
    path = "/" + secrets.token_urlsafe(24)

    class Redirect(BaseHTTPRequestHandler):
        timeout = 2

        def log_message(self, *args):
            pass

        def do_GET(self):
            if self.path != path:
                self.send_error(404)
                return
            self.send_response(302)
            self.send_header("Location", quote(address, safe=":/?#[]@!$&'()*+,;=%~"))
            self.send_header("Cache-Control", "no-store")
            self.send_header("Referrer-Policy", "no-referrer")
            self.end_headers()
            self.server.used = True

    # HTTPServer resolves a hostname synchronously on bind. A slow resolver
    # must not block the account opener or the launch of a loopback redirect.
    server = TCPServer(("127.0.0.1", 0), Redirect)
    server.used = False

    def deliver():
        with server:
            deadline = time.monotonic() + CONTROLLER_OPEN_TIMEOUT
            while not server.used and time.monotonic() < deadline:
                server.timeout = max(0, deadline - time.monotonic())
                server.handle_request()

    threading.Thread(target=deliver, daemon=not standalone).start()
    return f"http://127.0.0.1:{server.server_address[1]}{path}"


def activate(pid):
    # xdotool searches only this account's private X display.
    try:
        subprocess.run(["xdotool", "search", "--onlyvisible", "--pid", str(pid),
                        "windowactivate", "%1"], timeout=3,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    except (OSError, subprocess.TimeoutExpired):
        # A cold launch can still be waiting for the first window.
        pass


def serve_account_browser(browser_only, engine="chromium"):
    # This process inherits the selected Desktop display, keyring and network
    # namespace. Only its workspace user can reach this filesystem socket.
    runtime = Path(os.environ["XDG_RUNTIME_DIR"])
    if engine == "firefox":
        profile = firefox_profile()
        browser = shutil.which(FIREFOX)
    elif engine == "chrome":
        profile = Path.home() / ".config/google-chrome"
        browser = CHROME if os.access(CHROME, os.X_OK) else None
    elif engine == "chromium":
        profile = Path.home() / ".config/chromium"
        browser = shutil.which("chromium")
    else:
        return 2
    if not browser:
        return 1
    lang = resolve_language(os.environ, str(runtime))
    env = clean_environment()
    env.pop("CLAUDE_CONFIG_DIR", None)
    flags = ["--profile", str(profile)] if engine == "firefox" else browser_flags(profile, lang)
    if engine == "chrome":
        # The installed Chrome presents its own first-run terms.
        flags.remove("--no-first-run")
    children = []
    opened = False

    def open_address(address, initial=False):
        nonlocal children, opened
        address = browser_address(address)
        children = [child for child in children if child.poll() is None]
        if children and (not address or (initial and opened)):
            activate(children[0].pid)
            return
        if not children:
            if engine == "firefox":
                prepare_profile(profile, lang)
            elif engine == "chromium":
                save_language_prefs(profile, lang)
        mode = ["--new-tab" if children else "--new-window"] if engine == "firefox" else []
        child = subprocess.Popen(
            [browser, *flags, *mode, handoff(address or "about:blank")], env=env,
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        )
        # Each browser forwards a new tab to its profile's existing
        # process and exits. Report an immediate startup or forwarding error.
        try:
            code = child.wait(timeout=0.5)
        except subprocess.TimeoutExpired:
            children.append(child)
        else:
            if code:
                raise OSError("browser could not open the page")

        opened = bool(address)
        if children and not browser_only:
            activate(children[0].pid)

    # Only an explicit Code login may be resumed. Never write its URL to a
    # workbench event, profile metadata or log. The CLI releases it on exit.
    pending = {}

    def handle_request(message):
        if "\0" not in message:
            open_address(message)
            return
        key, action, address = message.split("\0", 2)
        if not re.fullmatch("[a-f0-9]{24}", key):
            raise ValueError("invalid login")
        if action == "--initial":
            # The first blank window is a startup placeholder. Reattach to
            # any live page, but honor the homepage again after the last close.
            open_address(address, initial=True)
            return
        if action == "--show-desktop" and not browser_only:
            if any(child.poll() is None for child in children):
                activate(int((runtime / "app-pid").read_text()))
            return
        handle_login_address(pending, open_address, key, action, address)

    def stop(_signum, _frame):
        raise SystemExit(0)

    path = runtime / "account-browser.sock"
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as server:
        bound = False
        try:
            signal.signal(signal.SIGTERM, stop)
            # Publish the opener only after starting the standalone browser.
            if browser_only:
                open_address("")
            server.bind(str(path))
            bound = True
            path.chmod(0o600)
            server.listen(8)
            server.settimeout(0.5)
            while not browser_only or any(child.poll() is None for child in children):
                for key, (_, deadline) in list(pending.items()):
                    if deadline <= time.monotonic():
                        del pending[key]
                try:
                    connection, _ = server.accept()
                except TimeoutError:
                    continue
                with connection:
                    connection.settimeout(2)
                    try:
                        with connection.makefile("rb") as incoming:
                            handle_request(incoming.read(MAX_ADDRESS + 64).decode("utf-8"))
                        connection.sendall(b"1")
                    except (OSError, ValueError, subprocess.TimeoutExpired):
                        # A failed open closes this request without exposing its URL.
                        pass
        finally:
            signal.signal(signal.SIGTERM, signal.SIG_IGN)
            if bound:
                path.unlink(missing_ok=True)
            running = [child for child in children if child.poll() is None]
            if running:
                try:
                    close_browser_windows(running)
                    deadline = time.monotonic() + 3
                    for child in running:
                        child.wait(timeout=max(0, deadline - time.monotonic()))
                except (OSError, ImportError, subprocess.TimeoutExpired):
                    pass
                finally:
                    for child in running:
                        if child.poll() is None:
                            child.terminate()
                    deadline = time.monotonic() + 2
                    for child in running:
                        try:
                            child.wait(timeout=max(0, deadline - time.monotonic()))
                        except subprocess.TimeoutExpired:
                            break
    return 0


def main(address):
    if len(address) > 8192 or any(ord(c) < 32 for c in address):
        return 2
    url = urlsplit(address)
    if url.scheme not in ("http", "https") or not url.hostname:
        return 2
    if claude_desktop_update(url) and request_desktop_update():
        return 0
    browser = shutil.which("chromium") or shutil.which("google-chrome-stable")
    temporary = os.environ["XDG_RUNTIME_DIR"]
    lang = resolve_language(os.environ, temporary)
    env = clean_environment(os.environ)
    regular = Path.home() / ".config/chromium"
    if Path(temporary, "account-browser").is_file():
        return send_account_address(Path(temporary, "account-browser.sock"), address)
    if not browser:
        return 1
    browser_address(address)
    if not sign_in(url) or Path("/etc/workbench/login-browser-mode").exists():
        try:
            save_language_prefs(regular, lang)
        except OSError:
            pass
        # A browser may forward this request to an existing window and exit.
        # Keep the redirect alive in that case, too.
        return subprocess.call([browser, *browser_flags(regular, lang), handoff(address, standalone=True)], env=env)
    # Each sign-in gets a disposable profile directory in the private runtime
    # directory instead of --incognito, isolating cookies and concurrent flows
    # without setting incognito-detection signals. systemd removes the runtime
    # directory on stop even after an interrupted login.
    with tempfile.TemporaryDirectory(prefix="login-", dir=temporary) as profile:
        try:
            save_language_prefs(profile, lang)
        except OSError:
            pass
        return subprocess.call([browser, *browser_flags(profile, lang), handoff(address)], env=env)


if __name__ == "__main__":
    try:
        args = sys.argv[1:]
        if len(args) in (2, 3) and args[0] == "--serve" and args[1] in ("browser", "start"):
            sys.exit(serve_account_browser(args[1] == "browser", args[2] if len(args) == 3 else "chromium"))
        if args and args[0] == "--account-id":
            result = account_opener(args[1:])
            if result == 1:
                print("账号浏览器未能打开页面，请先打开此配置。", file=sys.stderr)
            sys.exit(result)
        sys.exit(main(args[0]) if len(args) == 1 else 2)
    except (OSError, ValueError):
        if len(sys.argv) > 1 and sys.argv[1] == "--account-id":
            print("账号浏览器未能打开页面，请先打开此配置。", file=sys.stderr)
        sys.exit(1)
