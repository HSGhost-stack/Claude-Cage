"""Restore portable login data in the account's own unlocked session."""
import base64
import hashlib
import json
import re
import tempfile
import os
from pathlib import Path
import select
import signal
import subprocess
import sys
import time
from urllib.parse import urlsplit


def store_secrets(items):
    if not items:
        return
    from gi.repository import Gio, GLib
    connection = Gio.bus_get_sync(Gio.BusType.SESSION, None)
    destination = 'org.freedesktop.secrets'
    def call(path, interface, method, value):
        return connection.call_sync(destination, path, interface, method, value, None,
                                    Gio.DBusCallFlags.NONE, 10000, None).unpack()
    _, session = call('/org/freedesktop/secrets', destination + '.Service', 'OpenSession',
                      GLib.Variant('(sv)', ('plain', GLib.Variant('s', ''))))
    try:
        for item in items:
            secret = base64.b64decode(item['secretBase64'], validate=True)
            properties = {
                destination + '.Item.Label': GLib.Variant('s', item['label']),
                destination + '.Item.Attributes': GLib.Variant('a{ss}', item['attributes']),
            }
            _, prompt = call('/org/freedesktop/secrets/aliases/default', destination + '.Collection',
                             'CreateItem', GLib.Variant('(a{sv}(oayays)b)',
                             (properties, (session, b'', secret, item['contentType']), True)))
            if prompt != '/':
                raise RuntimeError('The account keyring requires confirmation')
    finally:
        call(session, destination + '.Session', 'Close', None)


class Pipe:
    def __init__(self, reader, writer):
        self.reader, self.writer = reader, writer
        self.sequence = 0
        self.buffer = b''

    def call(self, method, params=None, session=None, timeout=15):
        self.sequence += 1
        identifier = self.sequence
        message = {'id': identifier, 'method': method, 'params': params or {}}
        if session:
            message['sessionId'] = session
        data = json.dumps(message).encode() + b'\0'
        while data:
            sent = os.write(self.writer, data)
            data = data[sent:]
        until = time.monotonic() + timeout
        while True:
            while b'\0' in self.buffer:
                line, self.buffer = self.buffer.split(b'\0', 1)
                response = json.loads(line)
                if response.get('id') == identifier:
                    if 'error' in response:
                        raise RuntimeError('The application did not accept the login data')
                    return response.get('result', {})
            remaining = until - time.monotonic()
            if remaining <= 0 or not select.select([self.reader], [], [], remaining)[0]:
                raise TimeoutError('Application login import timed out')
            block = os.read(self.reader, 65536)
            if not block:
                raise EOFError('Application closed the import connection')
            self.buffer += block


def store_cookies(command, cookies):
    # Chromium's local debugging pipe avoids opening a TCP listener. The
    # application encrypts and persists its own cookies on a normal close.
    incoming, writer = os.pipe()
    reader, outgoing = os.pipe()
    def child_files():
        os.dup2(incoming, 3, inheritable=True)
        os.dup2(outgoing, 4, inheritable=True)
        # dup2(fd, fd) leaves Python's close-on-exec flag intact.
        os.set_inheritable(3, True)
        os.set_inheritable(4, True)
        os.closerange(5, 65536)
    process = None
    try:
        process = subprocess.Popen([*command, '--remote-debugging-pipe'], close_fds=False,
                                   preexec_fn=child_files)
        os.close(incoming)
        incoming = None
        os.close(outgoing)
        outgoing = None
        protocol = Pipe(reader, writer)
        until = time.monotonic() + 25
        while True:
            targets = protocol.call('Target.getTargets').get('targetInfos', [])
            target = next((item for item in targets if item['type'] == 'page'), None)
            if target:
                break
            if time.monotonic() >= until or process.poll() is not None:
                raise TimeoutError('Application login session did not open')
            time.sleep(.1)
        session = protocol.call('Target.attachToTarget', {'targetId': target['targetId'], 'flatten': True})['sessionId']
        protocol.call('Network.setCookies', {'cookies': cookies}, session)
        urls = list({cookie.get('url') or 'https://' + cookie['domain'].lstrip('.') + cookie.get('path', '/') for cookie in cookies})
        actual = protocol.call('Network.getCookies', {'urls': urls}, session).get('cookies', [])
        wanted = {((c.get('domain') or urlsplit(c['url']).hostname).lstrip('.'), c.get('path', '/'), c['name'], c['value']) for c in cookies}
        observed = {(c['domain'].lstrip('.'), c.get('path', '/'), c['name'], c['value']) for c in actual}
        if not wanted.issubset(observed):
            raise RuntimeError('Application login cookies were not confirmed')
        try:
            protocol.call('Browser.close', timeout=5)
        except EOFError:
            pass
        if process.wait(timeout=8) != 0:
            raise RuntimeError('Application did not finish saving login data')
    finally:
        if process is not None and process.poll() is None:
            process.terminate()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
        for fd in (incoming, writer, reader, outgoing):
            if fd is not None:
                os.close(fd)


def private_file(path, data, replace=False):
    if path.is_symlink():
        raise ValueError('Linked account file')
    if not replace and path.exists():
        if path.read_bytes() != data:
            raise ValueError('Existing account data was preserved')
        return
    fd, name = tempfile.mkstemp(dir=path.parent)
    try:
        with os.fdopen(fd, 'wb') as stream:
            stream.write(data)
            stream.flush()
            os.fsync(stream.fileno())
        if replace:
            os.replace(name, path)
        else:
            os.link(name, path)
    finally:
        Path(name).unlink(missing_ok=True)


def restore_files(base, files):
    # Publish only login storage, never application settings or launch hooks.
    for name, encoded in files.items():
        parts = name.split('/')
        if (any(p in ('', '.', '..') or chr(92) in p for p in parts)
                or not (name in ('Cookies', 'Network/Cookies', 'Local State')
                        or name.startswith(('Local Storage/', 'Session Storage/', 'IndexedDB/', 'WebStorage/')))):
            raise ValueError('Unexpected application storage')
        directory = base
        for part in ['data', *parts[:-1]]:
            directory = directory / part
            if directory.is_symlink():
                raise ValueError('Linked application directory')
            directory.mkdir(mode=0o700, exist_ok=True)
        private_file(directory / parts[-1], base64.b64decode(encoded, validate=True))


def restore(base, owner, code, command):
    pending = base / 'authorization.json'
    if not pending.exists():
        return
    if pending.is_symlink():
        raise ValueError('Unexpected authorization file')
    payload = json.loads(pending.read_bytes())
    binding = {'account': owner, 'desktop': base.name, 'code': code}
    if payload.pop('target', None) != binding:
        raise ValueError('Desktop ownership changed')
    digest = payload.pop('digest')
    if hashlib.sha256(json.dumps(payload, ensure_ascii=False, sort_keys=True).encode()).hexdigest() != digest:
        raise ValueError('Invalid authorization data')
    receipt = base / '.authorization-imported.json'
    if receipt.is_symlink():
        raise ValueError('Linked receipt')
    if receipt.exists():
        if json.loads(receipt.read_bytes()) != {'digest': digest, 'target': binding}:
            raise ValueError('Existing Desktop authorization was preserved')
        pending.unlink()
        (base / '.authorization-import-failed').unlink(missing_ok=True)
        return
    keyrings = base / 'home/.local/share/keyrings'
    if keyrings.resolve() != keyrings:
        raise ValueError('Linked keyring directory')
    restore_files(base, payload.get('files', {}))
    store_secrets(payload.get('secrets', []))
    if payload.get('cookies'):
        store_cookies(command, payload['cookies'])
    private_file(receipt, json.dumps({'digest': digest, 'target': binding}).encode(), replace=True)
    pending.unlink()
    (base / '.authorization-import-failed').unlink(missing_ok=True)


def main():
    os.umask(0o077)
    base = Path(sys.argv[1])
    owner, code = sys.argv[2:4]
    command = sys.argv[4:]
    if (not base.is_absolute() or base.parent.name != 'desktop-profiles' or base.resolve() != base
            or not all(re.fullmatch('[a-f0-9]{24}', value) for value in (base.name, owner, code))
            or Path.home() != base / 'home' or Path.home().resolve() != Path.home()
            or (base / 'data').is_symlink() or '--user-data-dir=' + str(base / 'data') not in command):
        raise ValueError('Application and account directory are required')
    def stop(number, _):
        raise SystemExit(128 + number)
    for number in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
        signal.signal(number, stop)
    try:
        restore(base, owner, code, command)
    except Exception:
        private_file(base / '.authorization-import-failed', b'failed', replace=True)
        raise SystemExit('Desktop authorization restore failed; the import data is preserved.')
    os.execvp(command[0], command)


if __name__ == '__main__':
    main()
