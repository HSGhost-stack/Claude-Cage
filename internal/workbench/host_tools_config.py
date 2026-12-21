# Gives every client of this user the tools on the user's computer, through
# one adapter per client. Three layers:
#   - the tools themselves, on one MCP server reached through a small relay
#     program: while the way to the server is known to be broken, the relay
#     answers at once with which part is broken instead of letting a call
#     hang, and it answers project searches of this environment's own
#     folders itself;
#   - shared state every adapter reads: the relay's endpoint, the channel
#     check (computer.status.json) and the search role's state
#     (search.status.json), which names the role's tools, never a provider;
#   - an adapter per client, which does two things: register the server in
#     that client's configuration, and route that client's own recursive
#     searches to the search tools, falling back to the client's tools
#     wherever the search tools cannot be used.
#
# Every adapter, now and later (Codex, Antigravity, ...), MUST register the
# search tools for its client and route that client's searches to them with
# the same fallback rule: reading shared projects any other way is far too
# slow. See docs/plugins.md.
#
# Entries an earlier version wrote, which pointed Claude Code at the server
# directly, are replaced.
#
# Plugins that forward a service already running on the computer (a game
# engine's editor, say) are servers of their own, one per shared project:
# project-aware clients get the plugin in their local project scope. Global
# clients receive a separate server named <plugin>-<project key> for each
# project. Both use the same relay and private endpoint file.
#
# ENTRY, RELAY, SEARCH (strings), ROUTE (the routing hook's source) and
# MANAGED (the managed-settings drop-in folder, or "") are defined by the
# lines placed before this script, and PROXIES (a JSON list of
# {name, key, project, url}) when the forwarded plugins are to be brought
# in line, and CLIENTS (a JSON list of {app, mcpConfig, route}) when the
# clients account plugins declare are; the server's name is the first
# argument and "add" or "remove" the second.
#
# Account plugins (Codex, Antigravity, ...) declare their client instead of
# bringing code into this program, which may run sudo: where the client
# keeps its MCP servers (a JSON object or a TOML table) and its global
# instructions file, and optionally one setting that turns its own search
# tool off. DeclaredClient registers the server and keeps a managed block
# in the instructions, in the real home and every account's home
# (~/.local/share/workbench/apps/<app>/accounts/<id>/home). Such a client has no
# hook, so routing rests on the instructions and that setting.
import json
import os
import re
import shlex
import subprocess
import sys
import tempfile
import time
from pathlib import Path

# The managed-settings drop-in that installs the routing hook for Claude
# Code, the Claude Code inside Claude Desktop included.
ROUTE_SETTINGS = "50-project-search.json"
ROUTE_PROGRAM = "search_route.py"
SYSTEM_MANAGED = "/etc/claude-code/managed-settings.d"

def data_root(home):
    # Environments whose components predate the current names keep the data
    # under the former one until their next update moves it.
    current = home / ".local/share/workbench"
    former = home / ".local/share/cage"
    return former if not os.path.lexists(current) and former.is_dir() else current


# --- shared state --------------------------------------------------------

def write_private(path, text, mode=0o600):
    """Replaces path in one step; returns whether its content changed."""
    try:
        if path.read_text(encoding="utf-8") == text:
            return False
    except (FileNotFoundError, ValueError):
        pass
    path.parent.mkdir(parents=True, exist_ok=True)
    handle, temporary = tempfile.mkstemp(dir=path.parent, prefix="." + path.name + ".")
    try:
        with os.fdopen(handle, "w", encoding="utf-8") as output:
            output.write(text)
        os.chmod(temporary, mode)
        os.replace(temporary, path)
    except BaseException:
        os.unlink(temporary)
        raise
    return True


def state_dir(home):
    return home / ".local/share/mcp-relay"


def relay_files(home, name):
    return state_dir(home) / "relay.py", home / ".config/mcp-relay" / (name + ".json")


def status_file(home, name):
    """Where the check of the way to the server records its outcome."""
    return state_dir(home) / (name + ".status.json")


def search_status_file(home):
    """Where the search role's state is kept for the relay and the hooks."""
    return state_dir(home) / "search.status.json"


def route_program(home):
    return state_dir(home) / ROUTE_PROGRAM


def relay_entry(home, name):
    """The entry that starts the relay for this server."""
    program, endpoint = relay_files(home, name)
    return {"command": "/usr/bin/python3", "args": [str(program), str(endpoint)]}


def ours(entry, local):
    """Whether an existing entry of this name was written here: the relay
    entry, or the direct HTTP entry an earlier version wrote."""
    return lambda current: isinstance(current, dict) and (current.get("url") == entry["url"] or current.get("args") == local["args"])


# REPAIRS lists every client file this run gave the server entry to, and
# why, for the workbench's log: so that a client found without the entry,
# after an install, an upgrade or the client writing over its own file,
# can be traced. Paths are written from ~, never with the user's home.
REPAIRS = []
REPORT_PREFIX = "CAGE_CLIENT_REPAIRS "


def note_repair(path, client, reason):
    home = str(Path.home())
    text = str(path)
    if text == home or text.startswith(home + "/"):
        text = "~" + text[len(home):]
    REPAIRS.append({"file": text, "client": client, "reason": reason})


def entry_state(path, servers, name):
    """Why the entry is about to be written: the file is missing, empty, has
    no such entry, or holds an earlier one of ours."""
    if not path.exists():
        return "missing-file"
    try:
        if not path.read_text(encoding="utf-8").strip():
            return "empty-file"
    except (OSError, ValueError):
        pass
    return "missing-entry" if name not in servers else "outdated-entry"


# A client's JSON file that has been empty this long was created and never
# written (Antigravity leaves an empty mcp_config.json), so it reads as {}.
# One that has only just become empty may be part-way through a rewrite.
EMPTY_SETTLED_SECONDS = 5


def load_json_config(path):
    """Reads a client's JSON configuration file. Raises FileNotFoundError
    when it is missing and ValueError when it cannot be used yet."""
    text = path.read_text(encoding="utf-8")
    if text.strip():
        return json.loads(text)
    if time.time() - path.stat().st_mtime < EMPTY_SETTLED_SECONDS:
        raise ValueError("empty, possibly part-way through a rewrite")
    return {}


def add_server(path, name, entry, ours):
    """Adds the entry to a client's configuration; returns whether it wrote.

    ours tells whether an existing entry of this name is one written here, as
    opposed to the user's own server, which is kept.
    """
    try:
        data = load_json_config(path)
    except FileNotFoundError:
        data = {}
    except ValueError:
        # The client may be part-way through rewriting it; the next start retries.
        return False
    if not isinstance(data, dict):
        return False
    servers = data.get("mcpServers")
    if not isinstance(servers, dict):
        servers = {}
    current = servers.get(name)
    if current == entry or (current is not None and not ours(current)):
        return False
    reason = entry_state(path, servers, name)
    servers[name] = entry
    data["mcpServers"] = servers
    mode = path.stat().st_mode & 0o777 if path.exists() else 0o600
    written = write_private(path, json.dumps(data, indent=2), mode)
    if written:
        note_repair(path, path.name, reason)
    return written


def remove_server(path, name, ours):
    """Removes the entry written here from a client's configuration."""
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (FileNotFoundError, ValueError):
        return False
    servers = data.get("mcpServers") if isinstance(data, dict) else None
    if not isinstance(servers, dict) or name not in servers or not ours(servers[name]):
        return False
    del servers[name]
    if not servers:
        del data["mcpServers"]
    return write_private(path, json.dumps(data, indent=2), path.stat().st_mode & 0o777)


def proxy_endpoint(home, name, key):
    """The relay's endpoint file for one forwarded plugin in one project."""
    return home / ".config/mcp-relay" / ("proxy.%s.%s.json" % (name, key))


def proxy_entry(home, name, key):
    program, _ = relay_files(home, "computer")
    return {"type": "stdio", "command": "/usr/bin/python3", "args": [str(program), str(proxy_endpoint(home, name, key))]}


def ours_proxy(home, *, global_names=False):
    """Only the generated server name and relay command together identify
    a managed entry. A user may point a separate alias at the same relay."""
    prefix = str(home / ".config/mcp-relay") + "/proxy."

    def check(current, server):
        args = current.get("args") if isinstance(current, dict) else None
        if not (isinstance(args, list) and len(args) == 2 and isinstance(args[1], str)
                and args[1].startswith(prefix)):
            return False
        match = re.fullmatch(r"([a-z0-9]+(?:-[a-z0-9]+)*)\.([A-Za-z0-9_-]+)\.json", args[1][len(prefix):])
        if not match:
            return False
        name, key = match.groups()
        if server != (name + "-" + key if global_names else name):
            return False
        entry = proxy_entry(home, name, key)
        return current == entry or current == {"command": entry["command"], "args": entry["args"]}
    return check


def sync_project_servers(path, wanted, is_ours, *, home=None, app="claude-code", keys=("mcpServers",)):
    """Makes the per-project servers written here in one client
    configuration file match wanted ({project: {name: entry}}): adds those
    missing, replaces ours that differ and removes ours no longer wanted.
    A server of the user's own, of the same name, is kept. Returns whether
    it wrote."""
    try:
        data = load_json_config(path)
    except FileNotFoundError:
        if not wanted:
            return False
        data = {}
    except ValueError:
        # The client may be part-way through rewriting it; the next run retries.
        return False
    if not isinstance(data, dict):
        return False
    def owned(name, entry):
        return is_ours(entry, name) if home is not None else is_ours(entry)

    projects = data.get("projects")
    if not isinstance(projects, dict):
        if "projects" in data or not wanted:
            return False
        projects = {}
    changed = False
    for project, config in list(projects.items()):
        servers = json_servers(config, keys, False) if isinstance(config, dict) else None
        if not isinstance(servers, dict):
            continue
        removed = False
        for name in list(servers):
            if owned(name, servers[name]) and servers[name] != wanted.get(project, {}).get(name):
                del servers[name]
                removed = True
        if removed:
            changed = True
            if not servers:
                for i in range(len(keys) - 1, -1, -1):
                    parent = json_servers(config, keys[:i], False)
                    if parent[keys[i]]:
                        break
                    del parent[keys[i]]
            if not config:
                del projects[project]
    for project, entries in wanted.items():
        config = projects.setdefault(project, {})
        if not isinstance(config, dict):
            continue
        servers = json_servers(config, keys, True)
        if servers is None:
            continue
        for name, entry in entries.items():
            current = servers.get(name)
            if current == entry or (name in servers and not owned(name, current)):
                continue
            servers[name] = entry
            changed = True
    if not changed:
        return False
    data["projects"] = projects
    if home is not None:
        return write_client(home, app, path, json.dumps(data, indent=2))
    mode = path.stat().st_mode & 0o777 if path.exists() else 0o600
    return write_private(path, json.dumps(data, indent=2), mode)


def own_home(home):
    """Whether home is this account's real home folder, not a stand-in."""
    try:
        import pwd

        return Path(pwd.getpwuid(os.getuid()).pw_dir).resolve() == Path(home).resolve()
    except (ImportError, KeyError, OSError):
        return False


def system_folder(folder):
    return str(folder).startswith("/etc/")


def install_file(folder, filename, text, home):
    """Puts a file in a folder that may need administrator rights (the
    managed settings). A system folder is written only for this account's
    real home and only with sudo that asks nothing; failing that, the file is
    left out and the client keeps its own tools. Returns whether it wrote."""
    target = Path(folder) / filename
    try:
        if target.read_text(encoding="utf-8") == text:
            return False
    except (OSError, ValueError):
        pass
    if not system_folder(folder):
        write_private(target, text, 0o644)
        return True
    if not own_home(home):
        return False
    handle, temporary = tempfile.mkstemp(prefix=".route.")
    try:
        with os.fdopen(handle, "w", encoding="utf-8") as output:
            output.write(text)
        subprocess.run(["sudo", "-n", "install", "-D", "-m", "0644", temporary, str(target)], check=True, timeout=20,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        return True
    except (OSError, subprocess.SubprocessError) as error:
        print("routing hook not installed: %s" % error, file=sys.stderr)
        return False
    finally:
        os.unlink(temporary)


def uninstall_file(folder, filename, home):
    target = Path(folder) / filename
    if not target.exists():
        return
    if not system_folder(folder):
        target.unlink()
        return
    if not own_home(home):
        return
    try:
        subprocess.run(["sudo", "-n", "rm", "-f", str(target)], check=True, timeout=20,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    except (OSError, subprocess.SubprocessError) as error:
        print("routing hook not removed: %s" % error, file=sys.stderr)


# --- adapters --------------------------------------------------------------

class Adapter:
    """One client. register gives it the server; route keeps its own
    recursive searches on the search tools (see the note at the top)."""

    name = ""

    def register(self, home, server, local, is_ours):
        raise NotImplementedError

    def unregister(self, home, server, is_ours):
        raise NotImplementedError

    def route(self, home, server, managed):
        """Installs this client's routing; nothing for a client without
        file search tools of its own."""

    def unroute(self, home, managed):
        pass

    def sync_projects(self, home, wanted, is_ours):
        """Gives each project's client the servers scoped to it (wanted is
        {project folder: {name: entry}}) and takes back the ones written
        here that are no longer wanted. Nothing for a client without
        per-project servers."""


class ClaudeCode(Adapter):
    """Claude Code, in every profile, and the Claude Code inside Claude
    Desktop: the same configuration files and the same managed settings."""

    name = "claude-code"

    def profile_files(self, home):
        files = [home / ".claude.json"]
        accounts = data_root(home) / "claude-accounts"
        files += [d / ".claude.json" for d in sorted(accounts.glob("*/config")) if d.is_dir()]
        desktops = home / ".local/share/desktop-profiles"
        files += [d / ".claude.json" for d in sorted(desktops.glob("*/code")) if d.is_dir()]
        return files

    def register(self, home, server, local, is_ours):
        for file in self.profile_files(home):
            add_server(file, server, dict(local, type="stdio"), is_ours)

    def unregister(self, home, server, is_ours):
        for file in self.profile_files(home):
            remove_server(file, server, is_ours)

    def sync_projects(self, home, wanted, is_ours):
        # The local scope, which wins over the project's .mcp.json.
        for file in self.profile_files(home):
            sync_project_servers(file, wanted, is_ours, home=home)

    def hook_settings(self, home):
        """The managed-settings drop-in: a PreToolUse hook over Claude Code's
        own Grep and Glob and over Bash, where recursive grep, rg, find, fd,
        ag and git grep are caught."""
        command = "/usr/bin/python3 -I " + shlex.quote(str(route_program(home)))
        hook = {"type": "command", "command": command, "timeout": 10}
        return json.dumps({"hooks": {"PreToolUse": [{"matcher": "Grep|Glob|Bash", "hooks": [hook]}]}}, indent=2) + "\n"

    def route(self, home, server, managed):
        if not managed:
            return
        install_file(managed, ROUTE_SETTINGS, self.hook_settings(home), home)

    def unroute(self, home, managed):
        if managed:
            uninstall_file(managed, ROUTE_SETTINGS, home)


class ClaudeDesktop(Adapter):
    """The Claude Desktop chat app. It has no file search tools of its own,
    so there is nothing to route; its Claude Code is ClaudeCode's."""

    name = "claude-desktop"

    def config_dirs(self, home):
        dirs = []
        default = home / ".config/Claude"
        if default.is_dir():
            dirs.append(default)
        desktops = home / ".local/share/desktop-profiles"
        dirs += [d for d in sorted(desktops.glob("*/data")) if d.is_dir()]
        return dirs

    def register(self, home, server, local, is_ours):
        for desktop in self.config_dirs(home):
            add_server(desktop / "claude_desktop_config.json", server, local, is_ours)

    def unregister(self, home, server, is_ours):
        for desktop in self.config_dirs(home):
            remove_server(desktop / "claude_desktop_config.json", server, is_ours)


ADAPTERS = [ClaudeCode(), ClaudeDesktop()]

# --- clients account plugins declare ---------------------------------------

try:
    import tomllib
except ImportError:  # Python before 3.11: TOML clients are left out.
    tomllib = None

CLIENT_RECORD = "declared-clients.json"
CLIENT_BACKUPS = 5
BLOCK_BEGIN = "<!-- project-search: kept by the workbench, edits here are replaced -->"
BLOCK_END = "<!-- /project-search -->"
PROTECTED = (
    ".local/share/workbench", ".local/share/cage", ".local/share/desktop-profiles", ".local/share/desktop-apps",
    ".local/share/keyrings", ".local/share/mcp-relay", ".local/share/plugins",
    ".local/share/plugin-drafts", ".config/mcp-relay", ".config/Claude", ".claude", ".claude.json",
)


def client_path(value):
    """A ~/ path of a client declaration, without the ~/, or None."""
    if not isinstance(value, str) or not value.startswith("~/"):
        return None
    rel = value[2:]
    if not rel or rel != os.path.normpath(rel) or rel.startswith("/") or ".." in rel.split("/") or "\\" in rel or "\x00" in rel:
        return None
    if any(rel == p or rel.startswith(p + "/") or p.startswith(rel + "/") for p in PROTECTED):
        return None
    return rel


def client_key(value):
    return isinstance(value, str) and 0 < len(value) <= 64 and (value[0].isalpha() or value[0] == "_") and all(c.isalnum() or c in "_-" for c in value)


def valid_client(spec):
    if not isinstance(spec, dict) or not isinstance(spec.get("app"), str) or not spec["app"] or not all(c.islower() or c.isdigit() or c == "-" for c in spec["app"]):
        return False
    config, route = spec.get("mcpConfig"), spec.get("route")
    if not isinstance(config, dict) or not isinstance(route, dict) or client_path(config.get("file")) is None or client_path(route.get("instructions")) is None:
        return False
    scope = config.get("proxyScope", "global")
    if scope not in ("global", "project", "off") or scope == "project" and config.get("format") != "json":
        return False
    record = spec.get("desktopRecord")
    if record is not None and not desktop_record_path(record):
        return False
    fallbacks = config.get("fallbackFiles", [])
    if not isinstance(fallbacks, list) or len(fallbacks) > 3 or any(client_path(f) is None for f in fallbacks) or len({config["file"], *fallbacks}) != len(fallbacks) + 1:
        return False
    if config.get("format") == "json":
        keys = config.get("key")
        if not isinstance(keys, list) or not 1 <= len(keys) <= 4 or not all(client_key(k) for k in keys):
            return False
    elif config.get("format") != "toml" or not isinstance(config.get("table"), str) or not all(client_key(k) for k in config["table"].split(".")):
        return False
    switch = route.get("disableTools")
    if switch is not None:
        keys = switch.get("key") if isinstance(switch, dict) else None
        if (not isinstance(keys, list) or not 1 <= len(keys) <= 4 or not all(client_key(k) for k in keys) or client_path(switch.get("file")) is None
                or switch.get("format") not in ("json", "toml") or not isinstance(switch.get("value"), (bool, int, float, str))):
            return False
    return True


DESKTOP_RECORDS = "/usr/local/lib/desktop-apps/"


def desktop_record_path(value):
    """The installation record of a desktop application, or None: the
    workbench names /usr/local/lib/desktop-apps/<instance>/app.json."""
    if not isinstance(value, str) or not value.startswith(DESKTOP_RECORDS) or not value.endswith("/app.json"):
        return None
    instance = value[len(DESKTOP_RECORDS):-len("/app.json")]
    if not instance or not all(c in "0123456789abcdef" for c in instance):
        return None
    return Path(value)


def desktop_installed(value):
    """Whether the record says the application is installed."""
    path = desktop_record_path(value)
    try:
        return path is not None and bool(json.loads(path.read_text(encoding="utf-8")).get("command"))
    except (OSError, ValueError, AttributeError):
        return False


def client_homes(home, app):
    """The real home and the home of every account of the app."""
    homes = [home]
    accounts = data_root(home) / "apps" / app / "accounts"
    if accounts.is_dir():
        homes += [d for d in sorted(accounts.glob("*/home")) if d.is_dir() and not d.is_symlink()]
    return homes


def client_file(home, real_home, rel):
    """The file a client reads at ~/rel in home. A path linked to the real
    home (a shared one) is written there, never replaced by a copy; one
    that leads anywhere else is left alone."""
    path = home / rel
    target = Path(os.path.realpath(path))
    for root in {Path(os.path.realpath(home)), Path(os.path.realpath(real_home))}:
        if target == root or root in target.parents:
            return target
    return None


def backup_client_file(real_home, app, path):
    """Keeps the file as it was before a change, a few at a time."""
    try:
        data = path.read_bytes()
    except OSError:
        return
    folder = state_dir(real_home) / "client-backups" / app
    folder.mkdir(parents=True, exist_ok=True, mode=0o700)
    import hashlib
    import time
    prefix = hashlib.sha256(str(path).encode()).hexdigest()[:12] + "-" + path.name + "-"
    (folder / (prefix + str(time.time_ns()))).write_bytes(data)
    kept = sorted(f for f in folder.iterdir() if f.name.startswith(prefix))
    for old in kept[:-CLIENT_BACKUPS]:
        old.unlink()


def write_client(real_home, app, path, text):
    if path.exists():
        try:
            if path.read_text(encoding="utf-8") == text:
                return False
        except (OSError, ValueError):
            return False
        backup_client_file(real_home, app, path)
    mode = path.stat().st_mode & 0o777 if path.exists() else 0o600
    return write_private(path, text, mode)


def read_json_object(path):
    try:
        data = load_json_config(path)
    except FileNotFoundError:
        return {}
    except (OSError, ValueError):
        return None  # Part-way through a rewrite, or not ours to fix.
    return data if isinstance(data, dict) else None


def json_servers(data, keys, create):
    node = data
    for key in keys:
        child = node.get(key)
        if not isinstance(child, dict):
            if not create or key in node:
                return None
            child = node[key] = {}
        node = child
    return node


def read_toml(path):
    if tomllib is None:
        return None, None
    try:
        text = path.read_text(encoding="utf-8")
    except FileNotFoundError:
        return "", {}
    except (OSError, ValueError):
        return None, None
    try:
        return text, tomllib.loads(text)
    except tomllib.TOMLDecodeError:
        return None, None


def toml_get(data, keys):
    for key in keys:
        if not isinstance(data, dict) or key not in data:
            return None
        data = data[key]
    return data


def toml_section(lines, header):
    """The lines of [header], from its header to the next table, or None."""
    try:
        wanted = tomllib.loads(header)
    except tomllib.TOMLDecodeError:
        return None
    for start, line in enumerate(lines):
        if not line.lstrip().startswith("["):
            continue
        try:
            # Compare parsed keys: Codex can quote or escape individual
            # parts of a dotted header and append an inline comment.
            if tomllib.loads(line) != wanted:
                continue
            # A lookalike inside a multiline string or array has an
            # incomplete document before it. Never edit such a line.
            tomllib.loads("\n".join(lines[:start]))
        except tomllib.TOMLDecodeError:
            continue
        end = start + 1
        while end < len(lines) and not lines[end].lstrip().startswith("["):
            end += 1
        return start, end
    return None


# Ignore brackets, newlines and '#' inside strings when locating complete
# statements. Only tomllib determines what the keys and values mean.
TOML_TOKENS = re.compile(r'''
    "{3}(?:\\.|(?!""")[^\\])*"{3,5} | '{3}.*?'{3,5}
    | "(?:\\.|[^"\\])*" | '[^']*'
    | ([ \t]*\#[^\n]*) | [\[\]{}\n]
''', re.VERBOSE | re.DOTALL)


def toml_comments(lines):
    """Retain comments when removing a relay, ignoring '#' inside strings."""
    return [m[1] for m in TOML_TOKENS.finditer("\n".join(lines)) if m[1]]


def without_toml_servers(text, keys, names):
    """Remove only statements belonging to a single, already verified relay.
    Parse each assignment under its actual header so quoted keys, dotted
    keys and inline tables work even with interleaved user settings."""
    kept, header = [], ""
    start = depth = 0
    for token in TOML_TOKENS.finditer(text + "\n"):
        value = token[0]
        if value in ("[", "{"):
            depth += 1
        elif value in ("]", "}"):
            depth -= 1
        elif value == "\n" and not depth:
            statement = text[start:token.start()]
            start = token.end()
            if not statement.strip() or statement.lstrip().startswith("#"):
                kept.append(statement)
                continue
            if statement.lstrip().startswith("["):
                header = statement + "\n"
                parsed = tomllib.loads(header)
            else:
                parsed = tomllib.loads(header + statement)
            servers = toml_get(parsed, keys)
            if isinstance(servers, dict) and len(servers) == 1 and next(iter(servers)) in names:
                kept.extend(toml_comments([statement]))
            else:
                kept.append(statement)
    if start != len(text) + 1:
        return None
    return kept


def toml_value(value):
    # A JSON string, number, boolean or list of strings is TOML too.
    return json.dumps(value, ensure_ascii=False)


class DeclaredClient(Adapter):
    """A client an account plugin declares (see the note at the top)."""

    def __init__(self, spec, real_home):
        self.spec, self.real_home = spec, real_home
        self.name = "declared:" + spec["app"]
        self.app = spec["app"]

    def files(self, home, value, every=False):
        """The file at value in each home given the client (every home when
        taking entries back)."""
        rel = client_path(value)
        homes = client_homes(home, self.app) if every else self.homes(home)
        return [f for f in (client_file(h, self.real_home, rel) for h in homes) if f is not None]

    def homes(self, home):
        """The homes to give the client to. An accounts plugin's application
        gets every one. Any other gets a home once its desktop application is
        installed in the environment, before its first start, or once the
        home has the application's configuration folder, as when it was
        installed some other way. A client not there gets nothing written."""
        homes = client_homes(home, self.app)
        if self.spec.get("always") or desktop_installed(self.spec.get("desktopRecord")):
            return homes
        config = self.spec["mcpConfig"]
        folders = [client_path(v) for v in [config["file"]] + list(config.get("fallbackFiles", []))]
        return [h for h in homes if any((h / rel).parent.is_dir() for rel in folders)]

    def config_files(self, home):
        """The MCP configuration file to write in each home: the first of
        file and fallbackFiles whose folder exists there, else file. An
        application that moved the file in a newer version (Antigravity's
        ~/.gemini/antigravity to ~/.gemini/config) keeps reading only one of
        them, and its folders say which."""
        config = self.spec["mcpConfig"]
        candidates = [client_path(config["file"])] + [client_path(f) for f in config.get("fallbackFiles", [])]
        chosen = []
        for each in self.homes(home):
            rel = next((c for c in candidates if (each / c).parent.is_dir()), candidates[0])
            path = client_file(each, self.real_home, rel)
            if path is not None:
                chosen.append(path)
        return chosen

    def all_config_files(self, home):
        """Every file written here may hold the entry, so removal visits all."""
        config = self.spec["mcpConfig"]
        found = []
        for value in [config["file"]] + list(config.get("fallbackFiles", [])):
            found += self.files(home, value, every=True)
        return found

    def sync_forwarded(self, home, wanted):
        config = self.spec["mcpConfig"]
        scope = config.get("proxyScope", "global")
        if scope == "off" or wanted is None:
            return
        entries = wanted.get(scope, {})
        is_ours = ours_proxy(home, global_names=scope == "global")
        active = set(self.config_files(home)) if entries else set()
        # Clean inactive fallbacks as well when an upgrade moves the live file.
        for path in dict.fromkeys(self.all_config_files(home)):
            current = entries if path in active else {}
            if scope == "project":
                sync_project_servers(path, current, is_ours, home=home, app=self.app, keys=config["key"])
            elif config["format"] == "toml":
                self.sync_forwarded_toml(path, config["table"], current, is_ours)
            else:
                data = read_json_object(path)
                servers = None if data is None else json_servers(data, config["key"], bool(current))
                if servers is None:
                    continue
                before = servers.copy()
                for name, entry in before.items():
                    if name not in current and is_ours(entry, name):
                        del servers[name]
                for name, entry in current.items():
                    if name not in servers or is_ours(servers[name], name):
                        servers[name] = entry
                if servers != before:
                    write_client(home, self.app, path, json.dumps(data, indent=2) + "\n")

    def sync_forwarded_toml(self, path, table, entries, is_ours):
        # One backup and atomic replacement for the whole project list.
        text, data = read_toml(path)
        if text is None:
            return
        keys = table.split(".")
        servers = json_servers(data, keys, True)
        if servers is None:
            return
        remove = {name for name, entry in servers.items() if is_ours(entry, name) and entries.get(name) != entry}
        expected = {name: entry for name, entry in servers.items() if name not in remove}
        try:
            lines = without_toml_servers(text, keys, remove) if remove else text.splitlines()
        except tomllib.TOMLDecodeError:
            return
        if lines is None:
            return
        for name, entry in entries.items():
            if name not in expected:
                if lines and lines[-1].strip():
                    lines.append("")
                lines += ["[%s.%s]" % (table, name), "command = " + toml_value(entry["command"]),
                          "args = " + toml_value(entry["args"])]
                expected[name] = entry
        if expected == servers:
            return
        result = "\n".join(lines).rstrip() + "\n"
        try:
            checked = tomllib.loads(result)
        except tomllib.TOMLDecodeError:
            return
        # Compare the entire document, allowing an implicit parent table
        # to disappear when its last server is removed.
        servers.clear()
        servers.update(expected)
        if json_servers(checked, keys, True) is None or checked != data:
            return
        write_client(self.real_home, self.app, path, result)

    # The MCP server entry.

    def register(self, home, server, local, is_ours):
        config = self.spec["mcpConfig"]
        for path in dict.fromkeys(self.config_files(home)):
            if config["format"] == "json":
                self.add_json(path, config["key"], server, local, is_ours)
            else:
                self.add_toml(path, config["table"], server, local, is_ours)

    def unregister(self, home, server, is_ours):
        config = self.spec["mcpConfig"]
        for path in dict.fromkeys(self.all_config_files(home)):
            if config["format"] == "json":
                self.remove_json(path, config["key"], server, is_ours)
            else:
                self.remove_toml(path, config["table"], server, is_ours)

    def add_json(self, path, keys, server, local, is_ours):
        data = read_json_object(path)
        servers = None if data is None else json_servers(data, keys, True)
        if servers is None:
            return False
        current = servers.get(server)
        if current == local or server in servers and not is_ours(current):
            return False
        reason = entry_state(path, servers, server)
        servers[server] = local
        written = write_client(self.real_home, self.app, path, json.dumps(data, indent=2) + "\n")
        if written:
            note_repair(path, self.app, reason)
        return written

    def remove_json(self, path, keys, server, is_ours):
        data = read_json_object(path)
        servers = None if not data else json_servers(data, keys, False)
        if not servers or server not in servers or not is_ours(servers[server]):
            return False
        del servers[server]
        return write_client(self.real_home, self.app, path, json.dumps(data, indent=2) + "\n")

    def add_toml(self, path, table, server, local, is_ours):
        text, data = read_toml(path)
        if text is None:
            return False
        current = toml_get(data, table.split(".") + [server])
        wanted = {"command": local["command"], "args": local["args"]}
        if current == wanted or current is not None and not is_ours(current):
            return False
        lines = text.splitlines()
        header = "[%s.%s]" % (table, server)
        section = toml_section(lines, header)
        body = [header, "command = " + toml_value(local["command"]), "args = " + toml_value(local["args"])]
        if section:
            body += toml_comments(lines[section[0]:section[1]])
            lines[section[0]:section[1]] = body + ([""] if section[1] < len(lines) else [])
        elif current is None:
            lines += ([""] if lines and lines[-1].strip() else []) + body
        else:
            return False  # Written some other way than as its own table.
        result = "\n".join(lines) + "\n"
        try:
            if toml_get(tomllib.loads(result), table.split(".") + [server]) != wanted:
                return False
        except tomllib.TOMLDecodeError:
            return False
        reason = "missing-file" if not path.exists() else "empty-file" if not text.strip() else "missing-entry" if current is None else "outdated-entry"
        written = write_client(self.real_home, self.app, path, result)
        if written:
            note_repair(path, self.app, reason)
        return written

    def remove_toml(self, path, table, server, is_ours):
        text, data = read_toml(path)
        current = toml_get(data, table.split(".") + [server]) if text else None
        if current is None or not is_ours(current):
            return False
        lines = text.splitlines()
        section = toml_section(lines, "[%s.%s]" % (table, server))
        if not section:
            return False
        start, end = section
        while end > start + 1 and not lines[end - 1].strip():
            end -= 1
        lines[start:end] = toml_comments(lines[start:end])
        while lines and not lines[-1].strip():
            lines.pop()
        result = "\n".join(lines) + ("\n" if lines else "")
        try:
            if toml_get(tomllib.loads(result), table.split(".") + [server]) is not None:
                return False
        except tomllib.TOMLDecodeError:
            return False
        return write_client(self.real_home, self.app, path, result)

    # Routing: the instructions block and the client's own switch.

    def block(self):
        status = search_status_file(self.real_home)
        return "\n".join([
            BLOCK_BEGIN,
            "## Searching shared project folders",
            "Shared project folders are on another computer and slow to read file by file. To search them, use the tools of the `computer` MCP server: `search_files` (file contents), `find_files` (names or path globs) and `search_excludes` (exclude rules). Do not use your own grep, glob or file search tools, or shell `grep -r`, `rg`, `find`, `fd`, `ag` or `git grep`, on those folders.",
            "Use your own tools only when those tools are missing or answer that they are unavailable, or for folders that are not shared projects. Their current state, with the shared folders under `roots`, is in `%s`." % status,
            BLOCK_END,
        ])

    def route(self, home, server, managed):
        for path in dict.fromkeys(self.files(home, self.spec["route"]["instructions"])):
            self.set_block(path, self.block())
        switch = self.spec["route"].get("disableTools")
        if switch:
            for path in dict.fromkeys(self.files(home, switch["file"])):
                self.set_switch(path, switch, True)

    def unroute(self, home, managed):
        for path in dict.fromkeys(self.files(home, self.spec["route"]["instructions"], every=True)):
            self.set_block(path, None)
        switch = self.spec["route"].get("disableTools")
        if switch:
            for path in dict.fromkeys(self.files(home, switch["file"], every=True)):
                self.set_switch(path, switch, False)

    def set_block(self, path, block):
        try:
            text = path.read_text(encoding="utf-8")
        except FileNotFoundError:
            text = ""
        except (OSError, ValueError):
            return False
        begin, end = text.find(BLOCK_BEGIN), text.find(BLOCK_END)
        if begin >= 0 and end > begin:
            rest = (text[:begin].rstrip("\n") + "\n\n" if text[:begin].strip() else "") + text[end + len(BLOCK_END):].lstrip("\n")
        else:
            rest = text
        if block is None:
            result = rest.rstrip("\n") + "\n" if rest.strip() else ""
            if not path.exists() or result == text:
                return False
        else:
            result = (rest.rstrip("\n") + "\n\n" if rest.strip() else "") + block + "\n"
        return write_client(self.real_home, self.app, path, result)

    def switch_record(self):
        record = read_json_object(state_dir(self.real_home) / CLIENT_RECORD) or {}
        switches = record.get("switches")
        return record, switches if isinstance(switches, dict) else {}

    def set_switch(self, path, switch, on):
        """Turns the client's own search off, remembering what it was, or
        back to what it was while it still has the value set here."""
        keys, value = switch["key"], switch["value"]
        record, switches = self.switch_record()
        slot = "%s\n%s" % (path, ".".join(keys))
        if switch["format"] == "json":
            data = read_json_object(path)
            if data is None:
                return False
            parent = json_servers(data, keys[:-1], on) if len(keys) > 1 else data
            if parent is None:
                return False
            current = parent.get(keys[-1], None)
            if on:
                if current == value:
                    return False
                switches[slot] = {"had": keys[-1] in parent, "previous": current}
                parent[keys[-1]] = value
            else:
                previous = switches.pop(slot, None)
                if previous is None or current != value:
                    self.save_switches(record, switches)
                    return False
                if previous.get("had"):
                    parent[keys[-1]] = previous.get("previous")
                else:
                    del parent[keys[-1]]
            self.save_switches(record, switches)
            return write_client(self.real_home, self.app, path, json.dumps(data, indent=2) + "\n")
        text, data = read_toml(path)
        if text is None:
            return False
        current = toml_get(data, keys)
        lines = text.splitlines()
        table, key = "[%s]" % ".".join(keys[:-1]), keys[-1]
        section = toml_section(lines, table)
        line_at = None
        if section:
            for i in range(section[0] + 1, section[1]):
                name = lines[i].split("=", 1)[0].strip()
                if "=" in lines[i] and name == key:
                    line_at = i
        if on:
            if current == value:
                return False
            if current is not None and line_at is None:
                return False  # Set some other way; left to the user.
            switches[slot] = {"had": current is not None, "previous": current}
            assignment = "%s = %s" % (key, toml_value(value))
            if line_at is not None:
                lines[line_at] = assignment
            elif section:
                lines.insert(section[0] + 1, assignment)
            else:
                lines += ([""] if lines and lines[-1].strip() else []) + [table, assignment]
        else:
            previous = switches.pop(slot, None)
            if previous is None or current != value or line_at is None:
                self.save_switches(record, switches)
                return False
            if previous.get("had"):
                lines[line_at] = "%s = %s" % (key, toml_value(previous.get("previous")))
            else:
                del lines[line_at]
        result = "\n".join(lines) + "\n"
        try:
            check = toml_get(tomllib.loads(result), keys)
        except tomllib.TOMLDecodeError:
            return False
        if on and check != value:
            return False
        self.save_switches(record, switches)
        return write_client(self.real_home, self.app, path, result)

    def save_switches(self, record, switches):
        record["switches"] = switches
        write_private(state_dir(self.real_home) / CLIENT_RECORD, json.dumps(record, indent=2))


def configure_clients(home, server, local, is_ours, clients, routed, managed="", projects=None):
    """Brings the declared clients in line with clients (None leaves them
    as they are): registers and routes those wanted, in every home, and
    takes back what was written for clients no longer declared."""
    if clients is None:
        return
    path = state_dir(home) / CLIENT_RECORD
    record = read_json_object(path) or {}
    before = record.get("apps") if isinstance(record.get("apps"), dict) else {}
    wanted = {}
    for spec in clients:
        if valid_client(spec) and spec["app"] not in wanted:
            wanted[spec["app"]] = spec
    for app, spec in before.items():
        if valid_client(spec) and wanted.get(app) != spec:
            old = DeclaredClient(spec, home)
            old.unroute(home, managed)
            old.unregister(home, server, is_ours)
            old.sync_forwarded(home, {})
    for spec in wanted.values():
        client = DeclaredClient(spec, home)
        client.register(home, server, local, is_ours)
        client.sync_forwarded(home, projects)
        if routed:
            client.route(home, server, managed)
    record = read_json_object(path) or {}
    record["apps"] = wanted
    write_private(path, json.dumps(record, indent=2))



# Kept for callers and tests of earlier versions.
def profile_files(home):
    return ClaudeCode().profile_files(home)


def desktop_config_dirs(home):
    return ClaudeDesktop().config_dirs(home)


def configure_proxies(home, entry, proxies):
    """Writes an endpoint file for each forwarded plugin in each project,
    gives each project's clients the plugin and removes what is no longer
    wanted. proxies None leaves them all as they are."""
    if proxies is None:
        return
    status = str(status_file(home, "computer"))
    wanted, flat, projects, files = {}, {}, {}, set()
    for proxy in proxies:
        name, key, project, url = proxy.get("name"), proxy.get("key"), proxy.get("project"), proxy.get("url")
        if not all(isinstance(v, str) and v for v in (name, key, project, url)) or not re.fullmatch(r"[a-z0-9]+(?:-[a-z0-9]+)*", name) or not re.fullmatch(r"[A-Za-z0-9_-]+", key):
            continue
        endpoint = proxy_endpoint(home, name, key)
        write_private(endpoint, json.dumps({"url": url, "headers": entry.get("headers", {}), "status": status}))
        files.add(endpoint.name)
        relay = proxy_entry(home, name, key)
        wanted.setdefault(project, {})[name] = relay
        local = {"command": relay["command"], "args": relay["args"]}
        flat[name + "-" + key] = local
        projects.setdefault(project, {})[name] = local
    is_ours = ours_proxy(home)
    for adapter in ADAPTERS:
        adapter.sync_projects(home, wanted, is_ours)
    folder = home / ".config/mcp-relay"
    for stale in folder.glob("proxy.*.json") if folder.is_dir() else []:
        if stale.name not in files:
            stale.unlink()
    return {"global": flat, "project": projects}


def configure(home, name, entry, relay, search=None, route=None, managed="", proxies=None, clients=None):
    program, endpoint = relay_files(home, name)
    write_private(program, relay)
    endpoint_data = {"url": entry["url"], "headers": entry.get("headers", {}), "status": str(status_file(home, name))}
    if search is not None:
        write_private(search_status_file(home), search, 0o644)
        endpoint_data["search"] = str(search_status_file(home))
    if route is not None:
        write_private(route_program(home), route, 0o644)
    write_private(endpoint, json.dumps(endpoint_data))
    local = relay_entry(home, name)
    is_ours = ours(entry, local)
    for adapter in ADAPTERS:
        adapter.register(home, name, local, is_ours)
        if route is not None:
            adapter.route(home, name, managed)
    projects = configure_proxies(home, entry, proxies)
    configure_clients(home, name, local, is_ours, clients, route is not None, managed, projects)


def unconfigure(home, name, entry, managed=""):
    """Takes back what configure wrote, leaving the user's own servers."""
    program, endpoint = relay_files(home, name)
    local = relay_entry(home, name)
    is_ours = ours(entry, local)
    configure_proxies(home, entry, [])
    configure_clients(home, name, local, is_ours, [], True, managed)
    for adapter in ADAPTERS:
        adapter.unroute(home, managed)
        adapter.unregister(home, name, is_ours)
    # The endpoint file holds the token; the relay program has no other user.
    for file in (endpoint, program, status_file(home, name), search_status_file(home), route_program(home), state_dir(home) / CLIENT_RECORD):
        try:
            file.unlink()
        except FileNotFoundError:
            pass
    for directory in (endpoint.parent, program.parent):
        try:
            directory.rmdir()
        except OSError:
            pass


if __name__ == "__main__":
    search_state = globals().get("SEARCH")
    route_source = globals().get("ROUTE")
    managed_dir = globals().get("MANAGED", "")
    proxy_list = json.loads(globals()["PROXIES"]) if "PROXIES" in globals() else None
    client_list = json.loads(globals()["CLIENTS"]) if "CLIENTS" in globals() else None
    if sys.argv[2] == "remove":
        unconfigure(Path.home(), sys.argv[1], json.loads(ENTRY), managed_dir)  # noqa: F821
    else:
        configure(Path.home(), sys.argv[1], json.loads(ENTRY), RELAY, search_state, route_source, managed_dir, proxy_list, client_list)  # noqa: F821
        print(REPORT_PREFIX + json.dumps(REPAIRS))
