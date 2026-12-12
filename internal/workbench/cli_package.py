"""Run a plugin CLI from a private, versioned npm prefix in the environment."""
import fcntl
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile


def executable(prefix, spec, program):
    name, version = spec.rsplit("@", 1)
    package = prefix / "lib/node_modules" / name
    binary = prefix / "bin" / program
    try:
        data = json.loads((package / "package.json").read_bytes())
        if (data["name"] == name and data["version"] == version and binary.is_file()
                and binary.resolve().is_relative_to(package) and os.access(binary, os.X_OK)):
            return binary
    except (OSError, ValueError, KeyError, TypeError):
        pass
    return None


def install(folder, prefix, spec, program):
    print(f"Installing {spec} …", file=sys.stderr, flush=True)
    # Never use the project as the installation directory or read its npmrc.
    # The tool's ordinary configuration, sign-in and sessions live outside
    # the managed prefix and are never replaced by an update.
    with tempfile.TemporaryDirectory(dir=folder, prefix=".install-") as tmp:
        subprocess.run(["npm", "install", "--global", "--prefix", tmp,
                        "--registry=https://registry.npmjs.org", "--userconfig=/dev/null",
                        "--no-audit", "--no-fund", "--ignore-scripts", "--engine-strict", spec],
                       stdin=subprocess.DEVNULL, stdout=sys.stderr, cwd=tmp, check=True)
        if not executable(Path(tmp), spec, program):
            sys.exit(f"{spec} did not install the expected executable {program}")
        Path(tmp).rename(prefix)


def discard(path):
    # Live sessions may still load files from their own version after an
    # update. An inherited shared lock protects it until they exit.
    lock = os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return False
        shutil.rmtree(path)
        return True
    finally:
        os.close(lock)


def main(action, plugin, *args):
    # Only the package lives in the original home. The program sees
    # the selected account's HOME and no installer-specific variable.
    home = os.environ.pop("CAGE_CLI_HOME", None) if action == "run" else None
    root = (Path(home) if home else Path.home()) / ".local/share/agent-cli"
    folder = root / plugin
    if root.is_symlink() or folder.is_symlink():
        sys.exit("Invalid CLI installation directory")
    if action == "remove" and not folder.exists():
        return
    folder.mkdir(parents=True, exist_ok=True, mode=0o700)
    # Serialize concurrent first launches. A removal never waits on a download.
    with (root / ("." + plugin + ".lock")).open("a") as lock:
        if action == "remove":
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            busy = False
            for entry in folder.iterdir():
                if not discard(entry):
                    busy = True
            if busy:
                sys.exit(1)
            folder.rmdir()
            return
        fcntl.flock(lock, fcntl.LOCK_EX)
        app, spec, program, *rest = args
        key = hashlib.sha256((spec + ":" + program).encode()).hexdigest()
        prefix = folder / (app + "." + key)
        if not executable(prefix, spec, program):
            if prefix.exists() and not discard(prefix):
                sys.exit("Close existing sessions before reinstalling this CLI")
            install(folder, prefix, spec, program)
        for entry in folder.iterdir():
            if entry != prefix and (entry.name.startswith(app + ".") or entry.name.startswith(".install-")):
                discard(entry)
        active = os.open(prefix, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
        fcntl.flock(active, fcntl.LOCK_SH)
        os.set_inheritable(active, True)
    binary = str(prefix / "bin" / program)
    os.execv(binary, [binary, *rest])


try:
    main(*sys.argv[1:])
except (OSError, subprocess.CalledProcessError) as error:
    sys.exit(f"CLI package: {error}")
