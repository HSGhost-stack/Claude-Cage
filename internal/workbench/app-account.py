#!/usr/bin/env python3
"""Home folders of the accounts of plugin applications, in the environment.

Each account of an application a plugin describes runs with a home folder of
its own, ~/.local/share/workbench/apps/<app>/accounts/<id>/home, so its sign-in,
keyring and data stay apart. A few paths are linked to the real home: the
user's own files (passthrough) and the application's shared copy (shared),
which is the one the application's default instance uses. The default
instance and the real home are never changed, except that a shared path the
application first wrote inside an account moves to the real home.

Commands (argument: base64 of a JSON object; answer: one JSON object):
  prepare {app, id, shared: [{path, kind}], passthrough: [path]}
  remove  {app, id}
Ported from claude-account.py, which it neither imports nor changes: atomic
links, both copies kept when they differ, backups bounded by count and age,
and copies an editor saved over a link folded back.
"""

import base64
import fcntl
import hashlib
import json
import os
import re
import shutil
import sys
import tempfile
import time
from pathlib import Path

NAME = re.compile(r"^[a-z0-9]+(-[a-z0-9]+)*$")
ACCOUNT = re.compile(r"^[0-9a-f]{24}$")
PROTECTED = (
    ".local/share/workbench", ".local/share/cage", ".local/share/desktop-profiles", ".local/share/desktop-apps",
    ".local/share/keyrings", ".local/share/mcp-relay", ".local/share/plugins",
    ".local/share/plugin-drafts", ".config/mcp-relay", ".config/Claude", ".claude", ".claude.json",
)
DEFAULT_PASSTHROUGH = ("~/.gitconfig", "~/.config/git", "~/.ssh")
BACKUP_MAX_COUNT = 20
BACKUP_MAX_AGE = 30 * 24 * 60 * 60
REMOVED_MAX_AGE = 30 * 24 * 60 * 60


def fail(message):
    sys.stdout.write(json.dumps({"ok": False, "error": message}) + "\n")
    sys.exit(1)


def overlaps(a, b):
    return a == b or a.startswith(b + "/") or b.startswith(a + "/")


def relative(value):
    """A ~/ path as checked by the manifest rules, without the ~/."""
    if not isinstance(value, str) or not value.startswith("~/"):
        return None
    rel = value[2:]
    parts = rel.split("/")
    if not rel or rel != os.path.normpath(rel) or rel.startswith("/") or ".." in parts or "\\" in rel or "\x00" in rel:
        return None
    if any(overlaps(rel, p) for p in PROTECTED):
        return None
    return rel


def data_root():
    # Environments whose components predate the current names keep the data
    # under the former one until their next update moves it.
    current = Path.home() / ".local/share/workbench"
    former = Path.home() / ".local/share/cage"
    return former if not os.path.lexists(current) and former.is_dir() else current


def apps_root(app):
    return data_root() / "apps" / app


def linked(path):
    return os.path.islink(path)


def digest(path):
    h = hashlib.sha256()
    with open(path, "rb") as stream:
        for chunk in iter(lambda: stream.read(1 << 16), b""):
            h.update(chunk)
    return h.hexdigest()


def same_file(a, b):
    try:
        return a.is_file() and b.is_file() and a.stat().st_size == b.stat().st_size and digest(a) == digest(b)
    except OSError:
        return False


def empty_dir(path):
    try:
        return path.is_dir() and not linked(path) and not any(path.iterdir())
    except OSError:
        return False


def link_to(link, target):
    """Point link at target atomically, replacing a link or nothing."""
    link.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    temporary = link.parent / (".link-" + os.urandom(6).hex())
    os.symlink(target, temporary)
    try:
        os.replace(temporary, link)
    except BaseException:
        temporary.unlink(missing_ok=True)
        raise


def move(source, destination):
    destination.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    os.replace(source, destination) if source.stat().st_dev == destination.parent.stat().st_dev else shutil.move(str(source), str(destination))


def backup_prefix(root, account, rel):
    return root / "shared" / "backups" / account / rel.replace("/", "%")


def backup(path, prefix):
    """Move path into its backup series and bound the series."""
    stamp = time.time_ns()
    while True:
        target = prefix.parent / f"{prefix.name}-{stamp}"
        if not os.path.lexists(target):
            break
        stamp += 1
    move(path, target)
    prune(prefix)
    return target


def prune(prefix, now=None):
    parent = prefix.parent
    head = prefix.name + "-"
    entries = []
    try:
        children = list(parent.iterdir())
    except OSError:
        return
    for child in children:
        tail = child.name[len(head):]
        if child.name.startswith(head) and tail.isdigit() and not linked(child):
            entries.append((int(tail), child))
    entries.sort(reverse=True)
    cutoff = int(((time.time() if now is None else now) - BACKUP_MAX_AGE) * 1e9)
    for index, (created, child) in enumerate(entries):
        if index == 0 or index < BACKUP_MAX_COUNT and created >= cutoff:
            continue
        try:
            shutil.rmtree(child) if child.is_dir() else child.unlink()
        except OSError:
            pass


def load_links(path):
    try:
        data = json.loads(path.read_text())
        return data if isinstance(data, dict) else {}
    except (OSError, ValueError):
        return {}


def write_json(path, data):
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    with tempfile.NamedTemporaryFile("w", dir=path.parent, delete=False) as stream:
        json.dump(data, stream, indent=2, sort_keys=True)
        stream.write("\n")
        stream.flush()
        os.fsync(stream.fileno())
    os.replace(stream.name, path)


def place(home, real_home, rel, kind, shared, root, account, links, notices):
    """Make home/rel a link to real_home/rel."""
    local, real = home / rel, real_home / rel
    if linked(local):
        if os.readlink(local) != str(real):
            link_to(local, real)
        if kind == "file" and real.is_file():
            links[rel] = digest(real)
        return
    if not os.path.lexists(local):
        if not os.path.lexists(real):
            if kind != "dir" or not shared:
                return  # Nothing to share yet; the next launch links it.
            real.mkdir(parents=True, mode=0o700)
        link_to(local, real)
        if kind == "file" and real.is_file():
            links[rel] = digest(real)
        return
    # The account has a copy of its own: written before the path was shared,
    # or saved over the link by an editor.
    if not shared:
        notices.append({"path": "~/" + rel, "backup": str(backup(local, backup_prefix(root, account, rel))), "kind": "passthrough"})
        link_to(local, real)
        return
    if not os.path.lexists(real):
        move(local, real)
    elif kind == "file" and local.is_file() and real.is_file():
        if same_file(local, real):
            local.unlink()
        elif links.get(rel) == digest(real):
            # The shared copy is as it was when linked: the account's copy is
            # an edit of it. Keep the old shared copy and take the edit.
            backup(real, backup_prefix(root, "shared", rel))
            move(local, real)
        else:
            notices.append({"path": "~/" + rel, "backup": str(backup(local, backup_prefix(root, account, rel))), "kind": "conflict"})
    elif empty_dir(local):
        local.rmdir()
    else:
        notices.append({"path": "~/" + rel, "backup": str(backup(local, backup_prefix(root, account, rel))), "kind": "conflict"})
    link_to(local, real)
    if kind == "file" and real.is_file():
        links[rel] = digest(real)


def checked(spec):
    app, account = spec.get("app"), spec.get("id")
    if not isinstance(app, str) or not NAME.match(app) or len(app) > 40:
        fail("invalid application")
    if not isinstance(account, str) or not ACCOUNT.match(account):
        fail("invalid account")
    return app, account


def prepare(spec):
    app, account = checked(spec)
    entries, seen = [], []
    for item in spec.get("shared") or []:
        rel = relative(item.get("path")) if isinstance(item, dict) else None
        if rel is None or item.get("kind") not in ("file", "dir"):
            fail("invalid shared path")
        entries.append((rel, item["kind"], True))
    for value in list(DEFAULT_PASSTHROUGH) + list(spec.get("passthrough") or []):
        rel = relative(value)
        if rel is None:
            fail("invalid passthrough path")
        if any(rel == e[0] and not e[2] for e in entries):
            continue
        entries.append((rel, "any", False))
    for rel, _, _ in entries:
        if any(overlaps(rel, other) for other in seen):
            fail("overlapping paths")
        seen.append(rel)
    root = apps_root(app)
    root.mkdir(parents=True, exist_ok=True, mode=0o700)
    base = root / "accounts" / account
    home = base / "home"
    with open(root / "apps.lock", "a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        home.mkdir(parents=True, exist_ok=True, mode=0o700)
        if not home.resolve().is_relative_to(root.resolve()):
            fail("account home is not inside the applications folder")
        (home / ".local/share/keyrings").mkdir(parents=True, exist_ok=True, mode=0o700)
        links = load_links(base / "links.json")
        notices = []
        real_home = Path.home()
        for rel, kind, shared in entries:
            try:
                place(home, real_home, rel, kind, shared, root, account, links, notices)
            except OSError as error:
                notices.append({"path": "~/" + rel, "kind": "error", "error": error.strerror or str(error)})
        write_json(base / "links.json", links)
    return {"ok": True, "home": str(home), "notices": notices}


def remove(spec):
    app, account = checked(spec)
    root = apps_root(app)
    base = root / "accounts" / account
    with open(root / "apps.lock", "a") if root.is_dir() else open(os.devnull) as lock:
        if root.is_dir():
            fcntl.flock(lock, fcntl.LOCK_EX)
        moved = ""
        if os.path.lexists(base):
            # Kept aside for a while instead of deleted at once.
            target = root / "removed" / f"{account}-{time.time_ns()}"
            move(base, target)
            moved = str(target)
        cutoff = time.time_ns() - REMOVED_MAX_AGE * 10**9
        for child in (root / "removed").iterdir() if (root / "removed").is_dir() else ():
            stamp = child.name.rsplit("-", 1)[-1]
            if stamp.isdigit() and int(stamp) < cutoff and not linked(child):
                shutil.rmtree(child, ignore_errors=True)
    return {"ok": True, "removed": moved}


def main():
    if len(sys.argv) != 3 or sys.argv[1] not in ("prepare", "remove"):
        fail("usage: app-account prepare|remove <spec>")
    try:
        spec = json.loads(base64.b64decode(sys.argv[2], validate=True))
    except (ValueError, TypeError):
        fail("invalid spec")
    if not isinstance(spec, dict):
        fail("invalid spec")
    os.umask(0o077)
    result = prepare(spec) if sys.argv[1] == "prepare" else remove(spec)
    sys.stdout.write(json.dumps(result) + "\n")


if __name__ == "__main__":
    main()
