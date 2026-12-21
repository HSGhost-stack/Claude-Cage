"""Run under xvfb-run -a dbus-run-session -- python3 scripts/agent-browser-smoke.py.

Uses temporary accounts and an HTTP server on loopback only. Requires xdotool,
openbox, python3-xlib, chromium and firefox-esr. No Cage environment needed.
"""
import http.server
import os
from pathlib import Path
import queue
import runpy
import shlex
import shutil
import subprocess
import sys
import tempfile
import threading
import time

opener = Path(__file__).resolve().parents[1] / 'internal/cage/desktop-auth-browser.py'
send = runpy.run_path(str(opener))['send_account_address']
visits = queue.Queue()


class Page(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        if self.path.startswith('/visit/'):
            visits.put((self.path, self.headers.get('Cookie', '')))
        self.send_response(200)
        if self.path.startswith('/visit/set/'):
            self.send_header('Set-Cookie', 'sample=' + self.path.split('/')[-1] + '; Path=/; Max-Age=3600')
        self.send_header('Cache-Control', 'no-store')
        self.send_header('Content-Type', 'text/html')
        self.end_headers()
        self.wfile.write(b'<title>Local Cage test</title><input>')


def wait_for(condition, process):
    deadline = time.monotonic() + 25
    while not condition():
        if process.poll() is not None:
            raise RuntimeError(f"Browser exited early: {process.returncode}")
        if time.monotonic() > deadline:
            raise RuntimeError('Browser did not become ready')
        time.sleep(.1)


def exercise(root, base, engine, owner, marker, read_only=False):
    home = root / owner
    runtime = home / 'run'
    runtime.mkdir(mode=0o700, parents=True, exist_ok=True)
    if engine == 'firefox':
        profile = home / '.mozilla/firefox/default'
        profile.mkdir(parents=True, exist_ok=True)
        if not (profile / 'prefs.js').exists():
            (profile / 'prefs.js').write_text('''user_pref("network.proxy.type", 1);
user_pref("network.proxy.http", "127.0.0.1");
user_pref("network.proxy.http_port", 9);
user_pref("network.proxy.ssl", "127.0.0.1");
user_pref("network.proxy.ssl_port", 9);
user_pref("network.proxy.no_proxies_on", "127.0.0.1");
''')
    env = {**os.environ, "HOME": str(home), "XDG_RUNTIME_DIR": str(runtime),
           "XDG_CONFIG_HOME": str(home / '.config'), "XDG_CACHE_HOME": str(home / '.cache'),
           "XDG_DATA_HOME": str(home / '.local/share'), "PATH": f"{root}:{os.environ['PATH']}"}
    sock = runtime / 'account-browser.sock'
    process = subprocess.Popen([sys.executable, '-I', str(root / opener.name if engine == 'chrome' else opener), '--serve', 'browser', engine], env=env)
    try:
        wait_for(sock.is_socket, process)
        wait_for(lambda: subprocess.run(['xdotool', 'search', '--onlyvisible', '--class', engine],
                                        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0, process)
        for path, expected in ([('read', 'sample=' + marker)] if read_only else
                               [('set/' + marker, ''), ('read', 'sample=' + marker)]):
            assert send(sock, base + '/visit/' + path) == 0
            visit = visits.get(timeout=15)
            assert visit == ('/visit/' + path, expected), (visit, expected)
        print(engine, owner, 'restored' if read_only else 'isolated', flush=True)
    finally:
        process.terminate()
        assert process.wait(timeout=10) == 0
        assert not sock.exists()


def main():
    if not os.environ.get('DISPLAY') or not os.environ.get('DBUS_SESSION_BUS_ADDRESS'):
        raise SystemExit('Run in a fresh Xvfb and dbus-run-session')
    with tempfile.TemporaryDirectory() as directory, http.server.ThreadingHTTPServer(('127.0.0.1', 0), Page) as server:
        root = Path(directory)
        chromium = shutil.which('chromium')
        assert chromium and shutil.which('firefox-esr')
        (root / 'chromium').write_text(f'#!/bin/sh\nexec "{chromium}" --password-store=basic --disable-background-networking --proxy-server=http://127.0.0.1:9 "$@"\n')
        (root / 'chromium').chmod(0o700)
        engines = ['chromium', 'firefox']
        chrome = os.getenv('CAGE_TEST_CHROME') or shutil.which('google-chrome-stable')
        if chrome and not os.path.samefile(chrome, chromium):
            # Only the disposable test wrapper skips the first-run agreement.
            wrapper = root / 'chrome'
            wrapper.write_text(f'#!/bin/sh\nexec {shlex.quote(chrome)} --no-first-run --password-store=basic --disable-background-networking --proxy-server=http://127.0.0.1:9 "$@"\n')
            wrapper.chmod(0o700)
            (root / opener.name).write_text(opener.read_text().replace('/usr/bin/google-chrome-stable', str(wrapper)))
            engines.append('chrome')
        wm = subprocess.Popen(['openbox'], env={**os.environ, 'HOME': directory},
                              stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        base = 'http://127.0.0.1:' + str(server.server_port)
        try:
            for engine in engines:
                for owner in ('account-1', 'account-2'):
                    exercise(root, base, engine, owner, engine + owner)
                exercise(root, base, engine, 'account-1', engine + 'account-1', True)
        finally:
            server.shutdown()
            wm.terminate()
            wm.wait(timeout=5)


if __name__ == '__main__':
    main()
