#!/usr/bin/env python3
"""MCP server for authoring, validating, and submitting custom extensions."""

from __future__ import annotations

import datetime
import hashlib
import json
import os
import re
import shutil
import stat
import subprocess
import sys
import tempfile
from pathlib import Path
from typing import Any

NAME_RE = re.compile(r"^[a-z0-9]+(-[a-z0-9]+)*$")
VERSION_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$")
ENV_RE = re.compile(r"^[A-Z][A-Z0-9_]{0,63}$")
OPEN_URL_RE = re.compile(r"^(https?)://([a-z0-9.-]+)(?::(\*|\d{1,5}))?(/[^\s#]*)$", re.IGNORECASE)

KNOWN_PERMISSIONS = ("files", "commands", "screen", "input", "network")
KNOWN_CATEGORIES = ("desktop", "developer", "system", "network", "files", "productivity", "example")
KNOWN_PLATFORMS = ("darwin", "linux", "windows")
KNOWN_TARGETS = ("workspace", "local")
RESERVED_ENV = {"HOME", "USER", "LOGNAME", "SHELL", "PATH", "LANG", "LC_ALL", "TZ"}
RESERVED_TOOL_NAMES = {"run_command", "command_job"}
# The accounts role: tools the app calls for an account adapter.
ACCOUNT_ROLE = "accounts"
ACCOUNT_REQUIRED_TOOLS = ("account_identity", "account_quota")
ACCOUNT_EXTENSION_TOOLS = {"handoff": ("account_handoff_prepare", "account_handoff_apply"), "token_stats": ("account_token_stats",)}
# Words the terminal already uses; an app's command cannot be one of them.
RESERVED_COMMANDS = {
    "auto", "help", "version", "licenses", "agent", "verify-web-assets", "verify-vm-assets", "guest-os", "interface-language",
    "container-runtime", "container-configure", "container-install-script", "container-network", "container-tap", "server-entry",
    "diagnostic-event", "diagnostics", "log-relay", "app-update", "clipboard-files", "upload-files", "browser-file", "desktop-file",
    "share-project", "serve-desktop", "serve", "desktop", "prepare-update", "init", "stop", "list", "info", "proxy-start", "proxy-stop",
    "vm-start", "up", "login", "shell", "run", "claude", "doctor", "access", "name", "check", "setup", "update", "update-tools",
    "hostagent", "start", "restart", "status", "install-cli", "account",
}
DEFAULT_PASSTHROUGH = ("~/.gitconfig", "~/.config/git", "~/.ssh")
PROTECTED_HOME_PATHS = (
    ".local/share/workbench", ".local/share/cage", ".local/share/desktop-profiles", ".local/share/desktop-apps",
    ".local/share/keyrings", ".local/share/mcp-relay", ".local/share/plugins",
    ".local/share/plugin-drafts", ".config/mcp-relay", ".config/Claude", ".claude", ".claude.json",
)
CLI_PROGRAM_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$")
CONFIG_KEY_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_-]{0,63}$")
APP_REF_RE = re.compile(r"^(?:([a-z0-9]+(?:-[a-z0-9]+)*)/)?([a-z0-9]+(?:-[a-z0-9]+)*)$")
LAUNCH_ENV_RE = re.compile(r"^[A-Z][A-Z0-9_]{0,63}$")
ALLOWED_VIEW_EXTS = {
    ".html", ".htm", ".js", ".mjs", ".css", ".json", ".txt",
    ".svg", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico",
    ".woff", ".woff2", ".ttf", ".otf", ".wasm",
}

MAX_FILES = 2000
MAX_TOTAL_BYTES = 100 * 1024 * 1024
MAX_VIEW_FILE_BYTES = 20 * 1024 * 1024
MAX_ICON_BYTES = 256 * 1024
IGNORED_DIR_NAMES = {"__pycache__", ".git", ".pytest_cache"}


def drafts_root() -> Path:
    custom = os.environ.get("PLUGIN_DRAFTS_DIR", "").strip()
    if custom:
        return Path(custom)
    return Path.home() / ".local" / "share" / "plugin-drafts"


def submissions_root() -> Path:
    custom = os.environ.get("PLUGIN_SUBMISSIONS_DIR", "").strip()
    if custom:
        return Path(custom)
    return Path.home() / ".local" / "share" / "plugin-submissions"


def market_catalog_path() -> Path:
    custom = os.environ.get("PLUGIN_MARKET_CATALOG", "").strip()
    if custom:
        return Path(custom)
    return Path(__file__).resolve().parent / "market-catalog.json"


GUIDE_SECTIONS: dict[str, str] = {
    "overview": """# Custom Plugin Authoring Guide

A plugin is a folder containing `extension.json`, an optional stdio MCP server, and an optional sandboxed sidebar HTML view.

## Workflow
0. First call `search_plugins` to check whether a ready-made plugin already exists in the plugin market or is already installed. If a good match exists, recommend installing or using it instead of rebuilding from scratch.
1. If no existing plugin fits the need, call `plugin_scaffold` to create a working draft under the drafts directory.
2. Edit files inside the draft directory (write `extension.json`, your MCP server, and optional `view/` files).
3. Call `plugin_validate` to run manifest checks, file/CSP checks, and a live MCP `initialize` + `tools/list` smoke test. A draft with target `"workspace"` is then started once more by the app, in this workspace, and checked exactly as installing it would check it (tool and prompt wording, schemas, names already in use); a draft with target `"local"` is checked from its tool declaration only and never run before the user reviews it (see the `mcp` topic).
4. Fix any reported errors and call `plugin_submit_draft`. The user will review the files and permissions in the workbench and click Install & Reload.
5. Updating a draft the user installed: every new version waits for the user's review by default. After the user has reviewed and installed a `"workspace"` draft once, they can turn on development mode for it on the plugin's page; while it is on, submitting a new version of the same draft installs it automatically while its permissions, target, settings, view `openUrls` and desktop apps stay the same, and any change to those waits for the user's review. Drafts with target `"local"` are reviewed for every version. A failed version is replaced by the next one without uninstalling.

## Neutral Manifest (`extension.json`)
Required fields:
- `name`: lowercase letters, digits, hyphens (`^[a-z0-9]+(-[a-z0-9]+)*$`, max 40 chars, must match folder name).
- `version`: semantic version like `"0.1.0"`.
- `description`: concise one-sentence functional summary.
- `target`: `"workspace"` (the default; runs beside the current session without a confirmation per call) or `"local"` (for tools that need the user's desktop apps, screen or input; the user confirms each call).
- `permissions`: array of required capabilities from `["files", "commands", "screen", "input", "network"]`, or `[]`.
- `contributes`: object containing `mcpServers` (at most 1 server), optional `views`, optional `settings`, optional `accounts`, `desktopApps`, `conversations` and `platform`.

For API keys, prefer the vault over `secret` settings: declare `contributes.platform` and let the app keep the key and fill it into each request, so the key never reaches the workspace. The same declaration lets each credential use its own proxy node. See the `platform` topic.

To let the user keep several accounts of another app (a desktop or terminal assistant app), write an account adapter: see the `accounts` topic.

To bring an MCP service that already runs on the user's computer (an IDE, a database client, a design tool) to the assistant, do not write a server that relays it: use the `proxy-mcp` template, a manifest only. See the `proxy` topic.

Optional fields: `roles` (`accounts` or `conversations` for workspace servers, see the `accounts` topic), `displayName` (max 80 chars), `icon` (`.svg` or `.png` <= 256 KB), `categories` (up to 3 from `desktop`, `developer`, `system`, `network`, `files`, `productivity`, `example`), `platforms` (only when `target` is `"local"`: `darwin`, `linux`, `windows`).
For phone conversations declare the `conversations` role and `contributes.conversations`. Each app names its sources (id and kind `cli` or `desktop`). Provide conversations_list and conversation_read, plus conversation_send, conversation_stop and conversation_respond when continue.send is true. A desktopApps entry with cliPathEnv also needs desktop-cli.py.
No unknown fields are allowed anywhere in `extension.json`.
""",
    "mcp": """# MCP Server Rules

- Communicate via newline-delimited JSON-RPC 2.0 over stdin/stdout. Never print logs to stdout (use stderr).
- Implement `initialize`, `tools/list`, `tools/call`, and `ping`. Notifications (messages without `id`) must not produce a reply.
- Tool names and descriptions must describe ONLY what the tool does (avoid internal/environment jargon). Do not reuse reserved tool names `run_command`, `command_job`, `search_files`, `find_files` or `search_excludes`.
- Tool visibility (`_meta.ui.visibility`):
  - Omit or `["model", "app"]`: available to both the assistant and the extension's sidebar view.
  - `["app"]`: only callable by the extension's sidebar view (for user-clicked actions).
  - `["model"]`: only callable by the assistant.
- Parameter length limit: keep tool call arguments concise (local calls reject arguments > 4000 bytes or containing invisible control characters; write large content to files and pass file paths instead).
- Command arguments may use `${PROJECT_DIR}` to receive the currently active project folder path.

## Declaring tools (`contributes.mcpServers[0].tools`)
List every tool the server offers, exactly as its `tools/list` answers them: `name`, optional `title` and `description`, `inputSchema` (an object schema, `"type": "object"`), optional `outputSchema`, `annotations` and `_meta` (only `_meta.ui.visibility` is compared).
- Required for target `"local"`: the user reviews what the tools are from the declaration, and the app refuses to load the plugin whenever the tools it offers differ from it (added, missing or changed tools are listed).
- Optional but recommended for `"workspace"`: if present it is enforced the same way. `plugin_scaffold` writes it for the template tool.
- `plugin_validate` with `update_declaration: true` starts the server here and writes its `tools/list` into `extension.json`. A server that cannot run in this workspace needs its declaration written by hand.
- An empty list (`"tools": []`) declares a server that offers no tools.

## Errors from the checks
Wording problems name the tool, the field (such as `inputSchema.properties.path.description`) and the word, with a suggested rewording. One such tool or prompt refuses the whole plugin.
""",
    "view": """# Sandboxed Sidebar View Rules

Views run inside a `sandbox="allow-scripts"` iframe without `allow-same-origin`.

## Strict CSP Restrictions
- All scripts must be in separate `.js` / `.mjs` files inside the entry HTML's directory (NO inline `<script>...</script>`, NO inline `onclick="..."` handlers).
- Inline `<style>` and `data:` images are allowed; external network requests (`fetch`, `XMLHttpRequest`), `eval`, `new Function`, `Worker`, `localStorage`, `alert`, and `window.open` are NOT available.
- Only static files with allowed extensions (`.html`, `.js`, `.mjs`, `.css`, `.json`, `.txt`, `.svg`, `.png`, `.jpg`, `.jpeg`, `.gif`, `.webp`, `.ico`, `.woff`, `.woff2`, `.ttf`, `.otf`, `.wasm`) up to 20 MiB each are served.

## JSON-RPC 2.0 Bridge (`window.parent.postMessage`)
Call `ui/initialize` (`{"protocolVersion": 1}`) first. It returns `{protocolVersion, plugin, view, presentation, theme: {scheme, tokens}, locale, state}`.
Set `"presentation": "floating"` (with optional `"width"` 220..720 and `"height"` 100..720) in `contributes.views[]` to open the view as a draggable translucent floating overlay instead of a full page.
Available methods:
- `tools/list`, `tools/call` (`{name, arguments}`)
- `ui/setState` (`{state}`, max 64 KiB) to persist view state across reopen
- `ui/resize` (`{width?, height?}`) to adjust a floating view's dimensions
- `ui/notify` (`{message, tone?: "info"|"error"}`)
- `ui/confirm` (`{title, message, confirmLabel?, danger?}`)
- `ui/copy` (`{text}`, max 64 KiB)
- `ui/openUrl` (`{url}`, must match `views[].openUrls`)
Notifications from host: `ui/themeChanged` (`{scheme, tokens}`), `ui/visibilityChanged` (`{visible}`).
Theme token names: `paper`, `ink`, `strong`, `muted`, `line`, `chrome`, `hover`, `selected`, `accent`, `link`, `focus`, `input`, `button`, `button-ink`, `success`, `danger`.
""",
    "search": """# Project Search (the search role)

Searching shared project folders is served by one search role with three tools on the `computer` server: `search_files` (contents), `find_files` (names or path globs) and `search_excludes` (view or change exclude rules). Never build another project search tool; reading shared projects file by file or with recursive grep, rg or find is far slower.

## Client adapters and app plugins (Codex, Antigravity, ...)
A plugin or adapter that brings another assistant app into the environment MUST:
1. Register the search tools for that client (its MCP configuration gets the same `computer` server through the relay), and
2. Route that client's own recursive searches (its built-in grep/glob tools and shell `grep -r`, `rg`, `find`, `fd`, `ag`, `git grep`) to the search tools, falling back to the client's own tools exactly where the search tools cannot be used: for a shared project path when the channel to the computer is not healthy, the role is unavailable or its program is missing; for any other path when `rg` is missing in the environment.
An account adapter (see the `accounts` topic) does both by declaring `searchClient`; the workbench writes the entries.
The role's live state is in `~/.local/share/mcp-relay/search.status.json` (`available`, `reason`, `roots`, `tools`, `server`) and the channel's in `computer.status.json`; read both on every decision.

## Third-party search providers
A provider is a host plugin (`plugin.json` with `"roles": ["search"]`, published through the market) implementing `search_files` and `find_files` with the same parameters, given an absolute path on the computer and the full merged `exclude` list, and returning the same structured results with absolute paths. Those two tools are called by the app only and never shown to the assistant. The user picks the provider in settings; calls go through the plugin's normal approval, and every returned path outside the shared projects is dropped.
""",
    "proxy": """# Forwarding an MCP Service on the Computer (`proxy`)

When the tool the user wants is already an MCP service running on their own computer, the plugin is a manifest only: the app connects to the service itself, once per shared project, and offers its tools to the assistant under the plugin's own name (so `"name": "local-tool"` gives tools named like `mcp__local-tool__get_state`). No code of the plugin runs. Scaffold it with `plugin_scaffold` and `"template": "proxy-mcp"`.

```json
{
  "name": "local-tool",
  "version": "0.1.0",
  "description": "Forwards a local tool's MCP service for each open project.",
  "target": "local",
  "permissions": [],
  "contributes": {
    "mcpServers": [{
      "id": "local-tool",
      "proxy": {
        "host": "127.0.0.1",
        "path": "/mcp",
        "portFile": {"path": "service/port.json", "field": "port"},
        "waitSeconds": 15
      }
    }]
  }
}
```

Rules:
- `target` is `"local"`, `permissions` is `[]`, and the server is the only contribution: no `views` or `settings`, exactly one `mcpServers` entry with `proxy` instead of `command`.
- `host` is `127.0.0.1`, `::1` or `localhost`; any other address is refused. `path` is the service's MCP endpoint (default `/`).
- The port is either fixed (`"port": 18080`) or read from a JSON file inside each shared project before every connection (`portFile.path` relative to the project folder, written with `/`; `portFile.field` the field holding the port, dotted for nested objects). Use the file when the service moves to another port when its own is taken.
- `waitSeconds` (0-50, default 15) is how long a call waits for the service to come back, as after the tool restarts, before it answers that the service is unavailable and reconnecting.
- Every forwarded tool must describe only what it does: one tool whose name, description or schema uses a reserved word refuses the whole plugin.
- The service is reached over streamable HTTP; one that answers plain JSON to POST requests works.

Checking: this environment cannot reach the computer's ports, so `plugin_validate` checks the manifest only and skips the live test. When the user installs the plugin, the app connects once and runs the full checks; if the service is not running then, the plugin is installed and waits for it.
""",
    "accounts": """# Account Adapters (the accounts role)

An account adapter lets the user keep several signed-in accounts of another app (a desktop app, a terminal app, or both) side by side, the way the workbench keeps several assistant accounts. Each account runs with a home folder of its own, so its sign-in, keyring and data stay apart; the app's default instance keeps the real home folder and is never changed. The workbench creates the folders, opens and stops each account's window or terminal, links the shared paths, picks accounts for new work, and moves on to another account only when a quota reading confirms the current one is used up (never on a stale reading, an overload or an unknown error). The adapter only reads. Scaffold one with `plugin_scaffold` and `"template": "accounts-adapter"`.

## Manifest
Top level: `"target": "workspace"`, `"roles": ["accounts"]`, exactly one `mcpServers` entry with a `command`. Then `contributes.accounts`, one entry per app (at most 4):
```json
{
  "app": "example",
  "title": "Example",
  "command": "example",
  "desktopApp": "example-app/example",
  "cli": {"command": ["example"]},
  "login": {"kind": "desktop"},
  "home": {
    "shared": [{"path": "~/.example/RULES.md", "kind": "file"}, {"path": "~/.example/extensions", "kind": "dir"}],
    "passthrough": ["~/.npmrc"]
  },
  "launch": {"args": [], "env": {"EXAMPLE_HOME": "${ACCOUNT_HOME}/.example"}},
  "quota": {"kinds": ["model"]},
  "extensions": [],
  "searchClient": {
    "mcpConfig": {"format": "json", "file": "~/.example/mcp_config.json", "key": ["mcpServers"]},
    "route": {"instructions": "~/.example/RULES.md"}
  }
}
```
- `app`: the id of the app's accounts. `command`: the word that opens an account from the terminal, as `<command> <account name>`; `app` when omitted. A word the terminal already uses is refused, and when the user already has an assistant account of that name, that account wins and the app is reached with `--app <command> <account name>`.
- `desktopApp`: a desktop app another plugin brings, written `<plugin>/<id>`; each account gets its own window of it. `cli`: the app's terminal program, a name on the PATH or an absolute path under /usr or /opt. At least one of the two. With a `cli` the app is offered where the user opens a new terminal, beside the built-in assistant, and each account's terminal runs in that account's home.
- `cli.resume` (optional, workbench 0.2.12 and later): the arguments that make the program continue the most recent conversation of the folder it starts in, such as `["resume", "--last"]`. With it a new terminal can be asked to continue instead of starting afresh.
- `login`: `{"kind": "desktop"}` signs in inside the account's own window (needs `desktopApp`); `{"kind": "cli", "command": ["example", "login"]}` runs a sign-in command in a terminal with the account's home.
- `home.shared`: paths every account and the default instance see as one copy (global instructions, extensions); `kind` is `file` or `dir`. `home.passthrough`: the user's own files the app reads; `~/.gitconfig`, `~/.config/git` and `~/.ssh` always are. Everything else in an account's home is its own. Paths are written `~/...`, must not overlap, and can never be the keyring or the workbench's or assistant's own folders.
- `launch`: optional `args` and `env` added when an account starts. The only variable is `${ACCOUNT_HOME}`; `HOME` and `XDG_*` are set by the workbench.
- `quota.kinds`: `window` (time windows such as five hours) and/or `model` (a quota per model). Omit `quota` for an app without one.
- `extensions`: optional `handoff` (move a conversation to another account) and `token_stats` (daily token counts).

## searchClient (required)
Without it the draft is refused: every assistant app must use the project search tools (see the `search` topic). The workbench itself writes, in every account's home and the real one, and only entries it owns:
- `mcpConfig`: the app's MCP server file. JSON: `"key"` is the path to the servers object (`["mcpServers"]`); TOML: `"table"` is the servers table (`"mcp_servers"`). The `computer` server is added there.
- Apps that need no accounts: any plugin may declare the same `mcpConfig` and `route` as `contributes.clients` (workbench 0.2.9 and later), `[{"app": "<id>", "desktopApp": "<plugin>/<id>", "mcpConfig": {...}, "route": {...}}]`, at most 4. The workbench writes them once that desktop app is installed, or in a home that already has the app's configuration folder. The workbench already knows Codex and Antigravity; a plugin declaration of the same app replaces its own.
- An agent without accounts (workbench 0.2.12 and later): a `contributes.clients` entry may also give `"title"` (the app's name), `"cli": {"command": [...], "resume": [...]}` (its terminal program) and `"command"` (the word that starts it from the terminal; `app` when omitted). The app is then offered where the user opens a new terminal and answers that command, with the sign-in of the real home, and needs no adapter. An accounts adapter for the same app replaces the entry and adds the accounts.
- `mcpConfig.proxyScope` (optional, workbench 0.2.16 and later): "global" registers each forwarded server as <plugin>-<project key>, "project" uses projects[folder] and the declared JSON key, "off" disables forwarding. Without this field, the client gets global entries.
- `mcpConfig.fallbackFiles` (optional, workbench 0.2.9 and later): where older or newer versions of the app keep the same file, when the app has moved it, newest first after `file`. In each home the workbench writes the first of `file` and these whose folder exists, and `file` when none does. Antigravity, for example, moved `~/.gemini/antigravity/mcp_config.json` to `~/.gemini/config/mcp_config.json`.
- `route.instructions`: the app's global instructions file. A managed block there tells the app to use `search_files`, `find_files` and `search_excludes` for shared projects, and when it may fall back to its own tools.
- `route.disableTools` (optional): one setting that turns the app's own search tool off, as `{"format": "json"|"toml", "file": "~/...", "key": [...], "value": false}` (for TOML, the table then the key). Only apps whose configuration has such a setting.
Never write these entries from the adapter's own code.

## Tools
Called by the workbench only, never shown to the assistant or a view. Every call receives `account`: `{"id": "...", "home": "/path/of/its/home", "default": false}`; `default` is true for the app's own instance, whose home is the real one. Read the app's files under `home` only; never start the app, sign in, or change its data.
- `account_identity` (required) returns `{"logged_in": true, "email": "a@example.com", "organization": "", "plan": "", "display": ""}`. `email` must be a plain address.
- `account_quota` (required) returns `{"status": "reported", "scope": "<model in use, or empty>", "windows": [{"key": "model-a", "label": "Model A", "kind": "model", "remaining_percent": 42.5, "resets_at": 1767225600, "observed_at": 1767222000}]}`. `status` is `reported`, `partial`, `unavailable`, `not_applicable` or `error`; percentages are 0-100 left; times are Unix seconds (`resets_at` 0 when unknown) and never in the future for `observed_at`. `reported` lists every window the account has, and windows it no longer lists are dropped; `partial` only updates the windows it lists.
- `account_events` (optional) returns `{"events": [{"kind": "quota", "model": "model-a", "at": 1767222000}]}`: failures the app reported recently. `kind` is `quota`, `overloaded`, `auth` or `unknown`; only `quota` can lead to switching accounts.
- `account_token_stats` for `token_stats` (called by workbench 0.2.12 and later). Also receives `since` (Unix seconds, when the user last cleared the statistics; 0 when never). Returns `{"days": [{"date": "2026-01-01", "model": "model-a", "input_tokens": 0, "output_tokens": 0, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0, "requests": 0}]}`: every day the account's local records still hold, in the environment's local dates, not only the new ones. From the earliest day of an answer on, the answer replaces what the workbench saved for the account; earlier saved days stay, and an empty answer changes nothing. Rows with an impossible date or count are dropped.
- `account_handoff_prepare` and `account_handoff_apply` for `handoff` (called by workbench 0.2.12 and later). `account_handoff_prepare` is called for the account a conversation is in, with `workspace` (the project's path in the environment, or empty): return `{"conversation": "<id>", "title": "<optional>"}`, the latest conversation of that folder, or an empty `conversation` when there is none; read only. `account_handoff_apply` is called for the account it goes to, with `source` (the account it comes from, shaped as `account`), `conversation` and `workspace`: copy the conversation into `account.home` and return `{"resume": ["resume", "<id>"]}`, the terminal program's arguments that continue it there (at most 8, each at most 200 characters; empty to use the manifest's `cli.resume`). Write under the target `home` only and leave the source account's history as it is.
""",
    "settings": """# User Settings & Secrets (`contributes.settings`)

Declare up to 20 user-configurable settings. Values are passed to your MCP server as environment variables (never on argv):
```json
"settings": [
  {"id": "endpoint", "title": "Service URL", "type": "string", "env": "MY_EXT_URL", "required": true},
  {"id": "api-key", "title": "API Token", "type": "secret", "env": "MY_EXT_TOKEN", "required": true}
]
```
- `type`: `"string"`, `"secret"` (encrypted at rest, cannot have `default`), `"boolean"` (`"true"`/`"false"`), or `"choice"` (requires 1..20 unique `choices`).
- `env`: `^[A-Z][A-Z0-9_]{0,63}$`, unique per extension, cannot be `HOME`, `USER`, `LOGNAME`, `SHELL`, `PATH`, `LANG`, `LC_ALL`, `TZ`, or start with `LD_` / `DYLD_`.

A `secret` setting is handed to the program as an environment variable, so for a plugin with target `"workspace"` it is readable in the workspace. For API keys use the vault instead: see the `platform` topic.
""",
    "platform": """# Secret Vault & Per-Credential Egress (`contributes.platform`)

The app can keep a plugin's API keys in its vault on the user's computer and fill them into requests there, so the plugin (and the workspace) holds only a name such as `my-plugin/key-1`. It can also send each credential's traffic through a proxy node of its own. Nothing here is specific to one plugin.

```json
"contributes": {
  "mcpServers": [{"id": "main", "command": ["python3", "server.py"]}],
  "platform": {
    "secrets": {"hosts": ["api.example.com", "*.example.net"], "release": false},
    "egress": true
  }
}
```
- `secrets.hosts`: 1-64 host patterns, the most any of the plugin's keys may ever be sent to. `api.example.com` matches that name; `*.example.net` matches names exactly one label below it (`a.example.net`, not `a.b.example.net`); `**.example.net` matches any depth below; neither matches `example.net` itself. Add `:port` for a port other than 443. No IP addresses, local names, or public suffixes (such as `co.uk`, `github.io`, `workers.dev`, `googleapis.com`) alone or as a wildcard base: list the exact hosts below them. A key or sign-in may also ask for hosts outside this list (the `extra_hosts` feature): the user ticks each one in the app's window, so a new provider needs no new plugin version; such a host may not use `**.`.
- `secrets.release`: optional; lets the plugin ask for a key's value itself (the user approves each key once). Avoid it unless a program truly needs the value.
- `egress`: optional; lets the plugin list proxy nodes, bind a credential to one, and run a program whose traffic goes only through that node.
- The installed plugin needs app version 0.2.5 or later. A change to `platform` always goes back to the user's review.

## Reaching the API
The program receives `PLUGIN_PLATFORM_TOKEN` and `PLUGIN_PLATFORM_URL`; with target `"workspace"` also `PLUGIN_PLATFORM_SOCKET`, a Unix socket to connect to (send HTTP with `Host: platform.invalid`). Send `Authorization: Bearer <token>`. Without these variables the app does not offer the API: fall back to the plugin's own storage, so the plugin also runs on its own.

```python
import http.client, json, os, socket
class Conn(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.connect(os.environ["PLUGIN_PLATFORM_SOCKET"])
def api(method, path, body=None, headers=None):
    c = Conn("platform.invalid", timeout=660)
    c.request(method, path, json.dumps(body) if body is not None else None,
              {"Authorization": "Bearer " + os.environ["PLUGIN_PLATFORM_TOKEN"], **(headers or {})})
    return c.getresponse()
```

## Endpoints (all under `/v1`)
- `GET /capabilities` -> `{"api": 1, "features": [...]}`: `secrets`, `inject`, `release`, `nodes`, `egress`, `netns`, `events` as declared and supported.
- `POST /secrets/request` `{"id"?, "label", "hint"?, "hosts": [...], "inject": {...}, "node"?}` opens the app's own add-key window (the user types the value there; the call waits up to 10 minutes) -> `{"handle", "created"}`. `inject` is `{"type": "header", "name": "Authorization", "prefix": "Bearer "}`, `{"type": "query", "name": "key"}` or `{"type": "json", "field": "api_key"}`. With an existing `id` the window replaces the value only. A view can do the same with the page method `ui/requestSecret`.
- `POST /http`: send a request without the key. Header `X-Plugin-Request` = base64url of `{"credential": "key-1", "method": "POST", "url": "https://api.example.com/v1/x", "headers": {...}, "timeout": 600}`; the body is passed on as it is. The app fills the key in, sends it through the credential's node and streams the answer back (Server-Sent Events arrive as they come), with the key's value replaced by `[secret:<handle>]`. A failure of the app itself carries `X-Plugin-Error: <code>`; the provider's own answer carries `X-Plugin-Upstream: 1`. Redirects are returned, not followed. `Accept-Encoding`, `Range` and `If-Range` from the plugin are dropped (the app decompresses itself before checking the answer for the key).
- `GET /nodes` -> `{"nodes": [{"id", "name", "region", "online", "environment"}]}`.
- `PUT /credentials/{id}` `{"label"}` makes a network-only credential (for a login that lives in the workspace). `PUT /credentials/{id}/node` `{"node": "<id>" or ""}` binds it; the first use of each node asks the user.
- `POST /credentials/{id}/netns` `{}` -> `{"mode": "node", "exec": [...]}`: run `exec + [program, args...]` and all its traffic goes through the node, never elsewhere. `{"mode": "environment", "exec": []}`: run it directly.
- `POST /secrets/{id}/release` -> `{"value"}` (needs `release`; asks the user once per key).
- `POST /oauth/login` `{"recipe" or "inline_recipe": {...same fields as a platform.oauth entry...}, "id"?, "label"?, "hosts": [...], "inject"?, "node"?}` -> `{"handle", "created"}`: sign in to a provider's subscription. Needs a recipe in `platform.oauth` (see below). The app shows its window, opens the provider's sign-in page in its browser inside the workspace, in a profile of that credential's own (through the credential's node when it is bound to one), takes the redirect there, exchanges the code itself and keeps the access and refresh tokens. Use the handle with `POST /http` like any key (`inject` defaults to `Authorization: Bearer`); the app refreshes the token when it is about to expire, or once when the provider answers 401, and retries. When refreshing fails the error is `relogin_required`: call `/oauth/login` again with the same `id`. The refresh token never leaves the computer; `release` gives the access token only.

## OAuth recipes (`platform.oauth`, needs `platform.secrets`)
```json
"oauth": [{"id": "vendor", "title": "Vendor", "authorizeUrl": "https://auth.example.com/oauth/authorize", "tokenUrl": "https://auth.example.com/oauth/token",
  "clientId": "app_123", "scopes": ["openid", "offline_access"], "redirect": {"host": "localhost", "port": 1455, "path": "/auth/callback"},
  "authorizeParams": {"prompt": "login"}, "tokenFormat": "form"}]
```
PKCE (S256) is always used unless `"pkce": false`. `redirect.port` 0 takes any free port, for providers that accept any loopback port; otherwise give the port the provider registered. `clientSecret` only for providers whose desktop clients ship one. `tokenFormat` is `form` (default) or `json`.
- `POST /credentials/{id}/browser` `{"url"}` (needs `egress`): open a page in the credential's own browser profile, through its node when bound: for an official program's own sign-in. Point the program's `BROWSER` at a helper that calls this. https to a declared host (secrets hosts or view `openUrls`), or one the user allows in the app's window; or `http://localhost:<port>`/`http://127.0.0.1:<port>` pages. While such a tab is open, what the user copies in the browser stays in the browser (it is not shared to Claude Desktop or the computer), and the profile accepts no downloads: a provider that hands over a key as a file or by a copy button cannot be used this way; ask for the key with `/secrets/request` instead.
- `GET /credentials`, `GET`/`DELETE /credentials/{id}`; `GET /events` (Server-Sent Events: `node` online/offline, `credential` revoked/rotated/rebound/..., `lock`).

Error bodies are `{"error": {"code", "message"}}`. Branch on `code`: `relogin_required` (sign in again), `node_offline` (the bound node is down; nothing fell back to another way out: switch to the next account), `node_not_approved`, `host_not_allowed`, `url_not_allowed`, `vault_locked`, `user_cancelled`, `user_denied`, `approval_timeout`, `not_found`, `not_supported`, `busy`, `upstream_unreachable`, `upstream_timeout`, `egress_closed`, `netns_failed`.
""",
}

TOOLS: list[dict[str, Any]] = [
    {
        "name": "search_plugins",
        "description": "Search available plugins in the plugin market and currently installed plugins by keyword or category. Call this first when the user asks for a new capability; if no existing plugin matches, build one with plugin_scaffold.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "query": {
                    "type": "string",
                    "description": "Search keywords matching plugin name, title, description, or category (e.g. 'excel', 'blender', 'pdf', 'browser'). Omit to list available plugins.",
                },
                "category": {
                    "type": "string",
                    "enum": ["desktop", "developer", "system", "network", "files", "productivity", "example"],
                    "description": "Optional category filter.",
                },
                "installed_only": {
                    "type": "boolean",
                    "description": "When true, return only plugins that are already installed.",
                },
                "limit": {
                    "type": "integer",
                    "minimum": 1,
                    "maximum": 30,
                    "description": "Maximum number of matches to return (default 10).",
                },
            },
        },
        "_meta": {"ui": {"visibility": ["model"]}},
    },
    {
        "name": "plugin_get_guide",
        "description": "Read the concise specification for authoring custom MCP tools, sandboxed sidebar views, and settings.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "topic": {
                    "type": "string",
                    "enum": ["overview", "mcp", "view", "settings", "search", "proxy", "accounts", "platform"],
                    "description": "Optional section to read. Omit for the full guide.",
                }
            },
        },
        "_meta": {"ui": {"visibility": ["model"]}},
    },
    {
        "name": "plugin_scaffold",
        "description": "Create a new custom plugin draft folder with starter manifest, MCP server, and optional sandboxed view.",
        "inputSchema": {
            "type": "object",
            "required": ["name"],
            "properties": {
                "name": {
                    "type": "string",
                    "description": "Plugin identifier: lowercase letters, digits, and hyphens (max 40 chars).",
                },
                "template": {
                    "type": "string",
                    "enum": ["mcp-python", "mcp-node", "mcp-with-view-python", "proxy-mcp", "accounts-adapter"],
                    "description": "Starter template to generate. Defaults to mcp-python. proxy-mcp forwards an MCP service already running on the user's computer and has no code. accounts-adapter lets the user keep several accounts of another app (see the accounts topic).",
                },
                "desktop_app": {
                    "type": "string",
                    "description": "For accounts-adapter: the desktop app each account opens, as <plugin>/<id> of the plugin that brings it.",
                },
                "cli_program": {
                    "type": "string",
                    "description": "For accounts-adapter: the app's terminal program, such as example. Give it, desktop_app, or both.",
                },
                "proxy_path": {
                    "type": "string",
                    "description": "For proxy-mcp: the service's MCP endpoint path, such as /mcp.",
                },
                "proxy_port": {
                    "type": "integer",
                    "minimum": 1,
                    "maximum": 65535,
                    "description": "For proxy-mcp: a fixed port. Omit when the port is read from a file in the project.",
                },
                "proxy_port_file": {
                    "type": "string",
                    "description": "For proxy-mcp: a JSON file inside each project that holds the port, relative to the project folder, such as service/port.json.",
                },
                "proxy_port_field": {
                    "type": "string",
                    "description": "For proxy-mcp: the field of proxy_port_file holding the port. Defaults to port.",
                },
                "display_name": {
                    "type": "string",
                    "description": "Optional human-friendly display name (max 80 chars).",
                },
                "description": {
                    "type": "string",
                    "description": "Optional one-sentence functional description.",
                },
                "target": {
                    "type": "string",
                    "enum": ["workspace", "local"],
                    "description": "Execution target: workspace (default) or local.",
                },
                "overwrite": {
                    "type": "boolean",
                    "description": "Set true to replace an existing draft folder with the same name.",
                },
            },
        },
        "_meta": {"ui": {"visibility": ["model"]}},
    },
    {
        "name": "plugin_validate",
        "description": "Validate a plugin draft: checks manifest schema, file safety, view CSP rules, and runs a live MCP smoke test.",
        "inputSchema": {
            "type": "object",
            "required": ["name"],
            "properties": {
                "name": {
                    "type": "string",
                    "description": "Draft folder name under the plugin drafts directory.",
                },
                "update_declaration": {
                    "type": "boolean",
                    "description": "Set true to start the server here and write its tools/list into contributes.mcpServers[0].tools before checking.",
                },
            },
        },
        "_meta": {"ui": {"visibility": ["model"]}},
    },
    {
        "name": "plugin_submit_draft",
        "description": "Validate and submit a plugin draft snapshot so the user can review its code and permissions and install it.",
        "inputSchema": {
            "type": "object",
            "required": ["name"],
            "properties": {
                "name": {
                    "type": "string",
                    "description": "Draft folder name to validate and submit for user review.",
                },
                "summary": {
                    "type": "string",
                    "description": "Short summary of what this plugin does or what changed, shown during review.",
                },
            },
        },
        "_meta": {"ui": {"visibility": ["model"]}},
    },
    {
        "name": "plugin_list_drafts",
        "description": "List existing custom plugin drafts and whether each has been submitted for review.",
        "inputSchema": {
            "type": "object",
            "properties": {},
        },
        "_meta": {"ui": {"visibility": ["model"]}},
    },
]


def valid_id(value: Any) -> bool:
    return isinstance(value, str) and 1 <= len(value) <= 40 and bool(NAME_RE.match(value))


def valid_rel_path(value: Any, exts: tuple[str, ...] | None = None) -> bool:
    if not isinstance(value, str) or not value or len(value) > 200:
        return False
    if "\\" in value or value.startswith("/") or value.endswith("/"):
        return False
    parts = value.split("/")
    if any(p in ("", ".", "..") for p in parts):
        return False
    if exts is not None:
        lower = value.lower()
        if not any(lower.endswith(ext) for ext in exts):
            return False
    return True


def valid_open_url(pattern: Any) -> bool:
    if not isinstance(pattern, str) or not pattern or len(pattern) > 200:
        return False
    match = OPEN_URL_RE.match(pattern)
    if not match:
        return False
    scheme, host, port, path_part = match.groups()
    scheme = scheme.lower()
    host = host.lower()
    if "*" in host:
        return False
    if scheme == "http":
        if host not in ("127.0.0.1", "localhost"):
            return False
    elif scheme == "https":
        if host in ("localhost", "127.0.0.1"):
            return False
    else:
        return False
    if port and port != "*":
        try:
            port_num = int(port)
        except ValueError:
            return False
        if not (1 <= port_num <= 65535):
            return False
    if "*" in path_part[:-1]:
        return False
    return True


def is_probably_text(data: bytes) -> bool:
    if b"\x00" in data:
        return False
    try:
        data.decode("utf-8")
        return True
    except UnicodeDecodeError:
        return False


def template_tool(tool_name: str, description: str) -> dict[str, Any]:
    """The tool the server templates offer, as their tools/list answers it."""
    return {
        "name": tool_name,
        "description": description,
        "inputSchema": {
            "type": "object",
            "properties": {
                "message": {
                    "type": "string",
                    "description": "Optional input text.",
                }
            },
        },
    }


NO_DECLARATION_ERROR = 'mcpServers[{idx}]: a plugin with target "local" must declare its tools in "tools"; run plugin_validate with update_declaration=true, or write them by hand (see the mcp topic)'


DECLARED_TOOL_KEYS = {"name", "title", "description", "inputSchema", "outputSchema", "annotations", "_meta"}


def declaration_from_tools(raw_tools: list[Any]) -> list[dict[str, Any]]:
    """Tools as tools/list returned them, kept to the declared fields."""
    out = []
    for tool in raw_tools:
        if isinstance(tool, dict):
            out.append({k: v for k, v in tool.items() if k in DECLARED_TOOL_KEYS and v not in (None, "", {}, [])})
    return out


def comparable_tool(tool: dict[str, Any]) -> dict[str, Any]:
    out = {}
    for key in ("title", "description", "inputSchema", "outputSchema", "annotations"):
        value = tool.get(key)
        if value not in (None, "", {}, []):
            out[key] = value
    meta = tool.get("_meta")
    ui = meta.get("ui") if isinstance(meta, dict) else None
    vis = ui.get("visibility") if isinstance(ui, dict) else None
    if vis not in (None, []):
        out["visibility"] = vis
    return out


def compare_declaration(declared: list[Any], raw_tools: list[Any]) -> list[str]:
    want = {t.get("name"): comparable_tool(t) for t in declared if isinstance(t, dict)}
    got = {t.get("name"): comparable_tool(t) for t in raw_tools if isinstance(t, dict)}
    diffs = []
    for name in sorted(n for n in got if n not in want):
        diffs.append(f"tool {name} is offered but not declared")
    for name, fields in want.items():
        if name not in got:
            diffs.append(f"tool {name} is declared but not offered")
            continue
        for key in sorted(set(fields) | set(got[name])):
            if fields.get(key) != got[name].get(key):
                diffs.append(f"tool {name}: {key} differs from the declaration")
    return diffs


def validate_declaration(tools: Any, where: str) -> list[str]:
    if not isinstance(tools, list):
        return [f"{where} must be an array of tools"]
    errors = []
    names: set[str] = set()
    if len(tools) > 64:
        errors.append(f"{where}: at most 64 tools may be declared")
    for idx, tool in enumerate(tools):
        at = f"{where}[{idx}]"
        if not isinstance(tool, dict):
            errors.append(f"{at} must be an object")
            continue
        unknown = sorted(set(tool.keys()) - DECLARED_TOOL_KEYS)
        if unknown:
            errors.append(f"{at} has unknown fields: {', '.join(unknown)}")
        name = tool.get("name")
        if not isinstance(name, str) or not re.fullmatch(r"[A-Za-z0-9_.-]{1,128}", name):
            errors.append(f"{at}.name must be 1-128 letters, digits, _ . or -")
        elif name in names:
            errors.append(f"{at}: tool {name} is declared twice")
        else:
            names.add(name)
        schema = tool.get("inputSchema")
        if not isinstance(schema, dict) or schema.get("type") != "object":
            errors.append(f'{at}.inputSchema must be an object schema with "type": "object"')
        out_schema = tool.get("outputSchema")
        if out_schema is not None and (not isinstance(out_schema, dict) or out_schema.get("type") != "object"):
            errors.append(f'{at}.outputSchema must be an object schema with "type": "object"')
        for key in ("annotations", "_meta"):
            if key in tool and not isinstance(tool[key], dict):
                errors.append(f"{at}.{key} must be an object")
    return errors


def python_server_template(name: str, tool_name: str, description: str) -> str:
    return f'''#!/usr/bin/env python3
import datetime
import json
import sys

TOOLS = [
    {{
        "name": "{tool_name}",
        "description": {json.dumps(description)},
        "inputSchema": {{
            "type": "object",
            "properties": {{
                "message": {{
                    "type": "string",
                    "description": "Optional input text.",
                }}
            }},
        }},
    }}
]


def handle_call(tool_name, arguments):
    if tool_name == "{tool_name}":
        message = (arguments or {{}}).get("message", "ready")
        now = datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds")
        return {{
            "content": [
                {{"type": "text", "text": f"[{{now}}] {{message}}"}}
            ]
        }}
    return {{
        "isError": True,
        "content": [{{"type": "text", "text": f"unknown tool: {{tool_name}}"}}],
    }}


def answer(message):
    method = message.get("method")
    params = message.get("params") or {{}}
    if method == "initialize":
        return {{
            "protocolVersion": params.get("protocolVersion", "2024-11-05"),
            "capabilities": {{"tools": {{}}}},
            "serverInfo": {{"name": {json.dumps(name)}, "version": "0.1.0"}},
        }}
    if method == "tools/list":
        return {{"tools": TOOLS}}
    if method == "tools/call":
        return handle_call(params.get("name", ""), params.get("arguments") or {{}})
    if method == "ping":
        return {{}}
    return None


def main():
    for raw in sys.stdin:
        line = raw.strip()
        if not line:
            continue
        request = json.loads(line)
        if "id" not in request:
            continue
        result = answer(request)
        reply = {{"jsonrpc": "2.0", "id": request["id"]}}
        if result is None:
            reply["error"] = {{"code": -32601, "message": "method not found"}}
        else:
            reply["result"] = result
        sys.stdout.write(json.dumps(reply) + "\\n")
        sys.stdout.flush()


if __name__ == "__main__":
    main()
'''


def node_server_template(name: str, tool_name: str, description: str) -> str:
    return f'''#!/usr/bin/env node
const readline = require("node:readline");

const TOOLS = [
  {{
    name: {json.dumps(tool_name)},
    description: {json.dumps(description)},
    inputSchema: {{
      type: "object",
      properties: {{
        message: {{ type: "string", description: "Optional input text." }}
      }}
    }}
  }}
];

function answer(msg) {{
  const params = msg.params || {{}};
  if (msg.method === "initialize") {{
    return {{
      protocolVersion: params.protocolVersion || "2024-11-05",
      capabilities: {{ tools: {{}} }},
      serverInfo: {{ name: {json.dumps(name)}, version: "0.1.0" }}
    }};
  }}
  if (msg.method === "tools/list") return {{ tools: TOOLS }};
  if (msg.method === "tools/call") {{
    if (params.name === {json.dumps(tool_name)}) {{
      const text = (params.arguments && params.arguments.message) || "ready";
      return {{ content: [{{ type: "text", text: `[${{new Date().toISOString()}}] ${{text}}` }}] }};
    }}
    return {{ isError: true, content: [{{ type: "text", text: `unknown tool: ${{params.name}}` }}] }};
  }}
  if (msg.method === "ping") return {{}};
  return null;
}}

const rl = readline.createInterface({{ input: process.stdin, crlfDelay: Infinity }});
rl.on("line", (line) => {{
  const trimmed = line.trim();
  if (!trimmed) return;
  const req = JSON.parse(trimmed);
  if (!Object.prototype.hasOwnProperty.call(req, "id")) return;
  const result = answer(req);
  const reply = result === null
    ? {{ jsonrpc: "2.0", id: req.id, error: {{ code: -32601, message: "method not found" }} }}
    : {{ jsonrpc: "2.0", id: req.id, result }};
  process.stdout.write(JSON.stringify(reply) + "\\n");
}});
'''


def view_html_template(title: str) -> str:
    return f'''<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>{title}</title>
  <link rel="stylesheet" href="style.css" />
</head>
<body>
  <main class="panel">
    <header class="header">
      <h1>{title}</h1>
      <button id="refresh" type="button">Refresh</button>
    </header>
    <pre id="output" class="output">Loading...</pre>
  </main>
  <script type="module" src="app.js"></script>
</body>
</html>
'''


def view_css_template() -> str:
    return '''* { box-sizing: border-box; }
body {
  margin: 0;
  padding: 20px;
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  background: var(--paper, #ffffff);
  color: var(--ink, #1f2937);
}
.panel {
  max-width: 760px;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
h1 {
  margin: 0;
  font-size: 18px;
  color: var(--strong, #111827);
}
button {
  padding: 6px 12px;
  border-radius: 8px;
  border: 1px solid var(--line, #d1d5db);
  background: var(--button, #2563eb);
  color: var(--button-ink, #ffffff);
  cursor: pointer;
}
.output {
  margin: 0;
  padding: 12px;
  border-radius: 8px;
  border: 1px solid var(--line, #e5e7eb);
  background: var(--chrome, #f9fafb);
  white-space: pre-wrap;
  word-break: break-word;
}
'''


def view_js_template(tool_name: str) -> str:
    return f'''const pending = new Map();
let nextId = 1;

function request(method, params) {{
  return new Promise((resolve, reject) => {{
    const id = nextId++;
    pending.set(id, {{ resolve, reject }});
    window.parent.postMessage({{ jsonrpc: "2.0", id, method, params }}, "*");
  }});
}}

function applyTheme(theme) {{
  if (!theme || !theme.tokens) return;
  for (const [key, value] of Object.entries(theme.tokens)) {{
    document.documentElement.style.setProperty(`--${{key}}`, value);
  }}
}}

window.addEventListener("message", (event) => {{
  const message = event.data;
  if (event.source !== window.parent || !message || message.jsonrpc !== "2.0") return;
  if (message.method === "ui/themeChanged") {{
    applyTheme(message.params);
    return;
  }}
  const entry = pending.get(message.id);
  if (!entry) return;
  pending.delete(message.id);
  if (message.error) entry.reject(new Error(message.error.message || "request failed"));
  else entry.resolve(message.result);
}});

const output = document.getElementById("output");
const refreshButton = document.getElementById("refresh");

async function load() {{
  output.textContent = "Running...";
  try {{
    const result = await request("tools/call", {{ name: {json.dumps(tool_name)}, arguments: {{ message: "view refresh" }} }});
    const text = (result.content || []).map((item) => item.text || "").join("\\n");
    output.textContent = text || JSON.stringify(result, null, 2);
  }} catch (err) {{
    output.textContent = `Error: ${{err.message}}`;
  }}
}}

refreshButton.addEventListener("click", load);

const init = await request("ui/initialize", {{ protocolVersion: 1 }});
applyTheme(init.theme);
await load();
'''


def default_icon_svg() -> str:
    return '''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" fill="none">
  <rect width="64" height="64" rx="14" fill="#1E293B"/>
  <rect x="16" y="16" width="32" height="32" rx="8" stroke="#38BDF8" stroke-width="3"/>
  <circle cx="32" cy="32" r="6" fill="#38BDF8"/>
</svg>
'''


def tool_scaffold(args: dict[str, Any]) -> dict[str, Any]:
    name = args.get("name", "")
    if not valid_id(name):
        return err_result("name must be 1-40 lowercase letters, digits, or hyphens (e.g. my-tool)")
    template = args.get("template") or "mcp-python"
    if template not in ("mcp-python", "mcp-node", "mcp-with-view-python", "proxy-mcp", "accounts-adapter"):
        return err_result("template must be one of mcp-python, mcp-node, mcp-with-view-python, proxy-mcp, accounts-adapter")
    if template == "proxy-mcp":
        return proxy_scaffold(name, args)
    if template == "accounts-adapter":
        return accounts_scaffold(name, args)
    target = args.get("target") or "workspace"
    if target not in KNOWN_TARGETS:
        return err_result("target must be workspace or local")
    display_name = (args.get("display_name") or " ".join(p.capitalize() for p in name.split("-")))[:80]
    description = (args.get("description") or f"Custom extension for {display_name}.").strip()
    overwrite = bool(args.get("overwrite"))

    root = drafts_root()
    root.mkdir(parents=True, exist_ok=True)
    draft_dir = root / name
    if draft_dir.exists():
        if not overwrite:
            return err_result(f"draft '{name}' already exists at {draft_dir}; pass overwrite=true to replace it")
        shutil.rmtree(draft_dir)

    draft_dir.mkdir(parents=True, exist_ok=True)
    tool_name = name.replace("-", "_") + "_run"
    server_cmd = ["node", "server.js"] if template == "mcp-node" else ["python3", "server.py"]
    contributes: dict[str, Any] = {
        "mcpServers": [{"id": "main", "command": server_cmd, "tools": [template_tool(tool_name, description)]}],
    }
    if template == "mcp-with-view-python":
        contributes["views"] = [
            {
                "id": "panel",
                "title": display_name,
                "icon": "icon.svg",
                "entry": "view/index.html",
                "server": "main",
            }
        ]
    manifest = {
        "name": name,
        "displayName": display_name,
        "version": "0.1.0",
        "description": description,
        "icon": "icon.svg",
        "target": target,
        "permissions": [],
        "categories": ["developer"],
        "contributes": contributes,
    }
    (draft_dir / "extension.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    (draft_dir / "icon.svg").write_text(default_icon_svg(), encoding="utf-8")

    created_files = ["extension.json", "icon.svg"]
    if template == "mcp-node":
        server_path = draft_dir / "server.js"
        server_path.write_text(node_server_template(name, tool_name, description), encoding="utf-8")
        server_path.chmod(0o755)
        created_files.append("server.js")
    else:
        server_path = draft_dir / "server.py"
        server_path.write_text(python_server_template(name, tool_name, description), encoding="utf-8")
        server_path.chmod(0o755)
        created_files.append("server.py")

    if template == "mcp-with-view-python":
        view_dir = draft_dir / "view"
        view_dir.mkdir(parents=True, exist_ok=True)
        (view_dir / "index.html").write_text(view_html_template(display_name), encoding="utf-8")
        (view_dir / "style.css").write_text(view_css_template(), encoding="utf-8")
        (view_dir / "app.js").write_text(view_js_template(tool_name), encoding="utf-8")
        created_files.extend(["view/index.html", "view/style.css", "view/app.js"])

    return ok_json({
        "name": name,
        "draft_dir": str(draft_dir),
        "template": template,
        "files": created_files,
        "next_step": "Edit the files in draft_dir, then run plugin_validate and plugin_submit_draft.",
    })


def proxy_scaffold(name: str, args: dict[str, Any]) -> dict[str, Any]:
    """A manifest-only draft that forwards an MCP service on the computer."""
    display_name = (args.get("display_name") or " ".join(p.capitalize() for p in name.split("-")))[:80]
    description = (args.get("description") or f"Forwards the tools of {display_name} for each open project.").strip()
    proxy: dict[str, Any] = {"host": "127.0.0.1", "path": args.get("proxy_path") or "/mcp"}
    if args.get("proxy_port_file"):
        proxy["portFile"] = {"path": args["proxy_port_file"], "field": args.get("proxy_port_field") or "port"}
    else:
        proxy["port"] = args.get("proxy_port") or 18080
    proxy["waitSeconds"] = 15
    manifest = {
        "name": name,
        "displayName": display_name,
        "version": "0.1.0",
        "description": description,
        "target": "local",
        "permissions": [],
        "categories": ["developer"],
        "contributes": {"mcpServers": [{"id": name, "proxy": proxy}]},
    }
    errors = validate_proxy(proxy, "mcpServers[0].proxy")
    if errors:
        return err_result("; ".join(errors))
    root = drafts_root()
    root.mkdir(parents=True, exist_ok=True)
    draft_dir = root / name
    if draft_dir.exists():
        if not args.get("overwrite"):
            return err_result(f"draft '{name}' already exists at {draft_dir}; pass overwrite=true to replace it")
        shutil.rmtree(draft_dir)
    draft_dir.mkdir(parents=True)
    (draft_dir / "extension.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    return ok_json({
        "name": name,
        "draft_dir": str(draft_dir),
        "template": "proxy-mcp",
        "files": ["extension.json"],
        "next_step": "Check host, path and the port source in extension.json, then run plugin_validate and plugin_submit_draft. The service is reached and its tools checked when the user installs it.",
    })


def account_tool(name: str, description: str) -> dict[str, Any]:
    return {
        "name": name,
        "description": description,
        "inputSchema": {
            "type": "object",
            "required": ["account"],
            "properties": {
                "account": {
                    "type": "object",
                    "description": "The account: id, its home folder, and whether it is the app's default instance.",
                    "properties": {"id": {"type": "string"}, "home": {"type": "string"}, "default": {"type": "boolean"}},
                }
            },
        },
    }


ACCOUNT_TEMPLATE_TOOLS = [
    ("account_identity", "Reports who is signed in to the account, read from the app's files in its home folder."),
    ("account_quota", "Reports how much of the account's quota is left, read from the app's files in its home folder."),
]


def accounts_server_template(tools: list[dict[str, Any]]) -> str:
    return """#!/usr/bin/env python3
# Account adapter: reads who is signed in and what quota is left from the
# app's own files under the account's home folder. It never starts the app,
# signs in or changes its data.
import json
import pathlib
import sys

TOOLS = """ + json.dumps(tools, indent=4) + """


def identity(home: pathlib.Path) -> dict:
    # TODO: read the app's sign-in record under home, for example
    # home / ".example" / "account.json".
    return {"logged_in": False, "email": "", "organization": "", "plan": "", "display": ""}


def quota(home: pathlib.Path) -> dict:
    # TODO: return the app's quota readings, one window per time window or
    # model: {"key", "label", "kind": "window"|"model", "remaining_percent",
    # "resets_at", "observed_at"} (Unix seconds).
    return {"status": "not_applicable", "scope": "", "windows": []}


def handle_call(name, arguments):
    account = (arguments or {}).get("account") or {}
    home = pathlib.Path(str(account.get("home") or pathlib.Path.home()))
    if name == "account_identity":
        payload = identity(home)
    elif name == "account_quota":
        payload = quota(home)
    else:
        return {"isError": True, "content": [{"type": "text", "text": "unknown tool: " + str(name)}]}
    return {"content": [{"type": "text", "text": json.dumps(payload)}], "structuredContent": payload}


def answer(message):
    method = message.get("method")
    params = message.get("params") or {}
    if method == "initialize":
        return {"protocolVersion": params.get("protocolVersion", "2024-11-05"), "capabilities": {"tools": {}}, "serverInfo": {"name": "account-adapter", "version": "0.1.0"}}
    if method == "tools/list":
        return {"tools": TOOLS}
    if method == "tools/call":
        return handle_call(params.get("name"), params.get("arguments"))
    if method == "ping":
        return {}
    return None


def main():
    for raw in sys.stdin:
        line = raw.strip()
        if not line:
            continue
        request = json.loads(line)
        if "id" not in request:
            continue
        result = answer(request)
        reply = {"jsonrpc": "2.0", "id": request["id"]}
        if result is None:
            reply["error"] = {"code": -32601, "message": "method not found"}
        else:
            reply["result"] = result
        sys.stdout.write(json.dumps(reply) + "\\n")
        sys.stdout.flush()


if __name__ == "__main__":
    main()
"""


def accounts_scaffold(name: str, args: dict[str, Any]) -> dict[str, Any]:
    """A draft that lets the user keep several accounts of another app."""
    desktop_app = args.get("desktop_app")
    cli_program = args.get("cli_program")
    if not desktop_app and not cli_program:
        return err_result("accounts-adapter needs desktop_app (<plugin>/<id> of the plugin that brings the app), cli_program, or both")
    app_id = name[: -len("-accounts")] if name.endswith("-accounts") and len(name) > len("-accounts") else name
    display_name = (args.get("display_name") or " ".join(p.capitalize() for p in app_id.split("-")))[:80]
    description = (args.get("description") or f"Keeps several accounts of {display_name} side by side.").strip()
    tools = [account_tool(n, d) for n, d in ACCOUNT_TEMPLATE_TOOLS]
    app: dict[str, Any] = {"app": app_id, "title": display_name}
    if desktop_app:
        app["desktopApp"] = desktop_app
    if cli_program:
        app["cli"] = {"command": [cli_program]}
    app["login"] = {"kind": "desktop"} if desktop_app else {"kind": "cli", "command": [cli_program, "login"]}
    app["home"] = {"shared": [], "passthrough": []}
    app["searchClient"] = {
        "mcpConfig": {"format": "json", "file": f"~/.{app_id}/mcp_config.json", "key": ["mcpServers"]},
        "route": {"instructions": f"~/.{app_id}/INSTRUCTIONS.md"},
    }
    manifest = {
        "name": name,
        "displayName": f"{display_name} Accounts"[:80],
        "version": "0.1.0",
        "description": description,
        "target": "workspace",
        "permissions": [],
        "categories": ["productivity"],
        "roles": ["accounts"],
        "contributes": {
            "mcpServers": [{"id": "adapter", "command": ["python3", "server.py"], "tools": tools}],
            "accounts": [app],
        },
    }
    errors, _, _ = validate_manifest_dict(manifest, name)
    if errors:
        return err_result("; ".join(errors))
    root = drafts_root()
    root.mkdir(parents=True, exist_ok=True)
    draft_dir = root / name
    if draft_dir.exists():
        if not args.get("overwrite"):
            return err_result(f"draft '{name}' already exists at {draft_dir}; pass overwrite=true to replace it")
        shutil.rmtree(draft_dir)
    draft_dir.mkdir(parents=True)
    (draft_dir / "extension.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    server_path = draft_dir / "server.py"
    server_path.write_text(accounts_server_template(tools), encoding="utf-8")
    server_path.chmod(0o755)
    return ok_json({
        "name": name,
        "draft_dir": str(draft_dir),
        "template": "accounts-adapter",
        "files": ["extension.json", "server.py"],
        "next_step": "Set the app's real paths in extension.json (home.shared, searchClient), implement identity() and quota() in server.py from the app's own files, then run plugin_validate and plugin_submit_draft. See the accounts topic.",
    })


PROXY_HOSTS = ("127.0.0.1", "::1", "localhost")
PROXY_PATH_RE = re.compile(r"^(/[A-Za-z0-9._~!$&'()*+,;=:@%-]*)*$")
PORT_FIELD_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_-]{0,63}(\.[A-Za-z_][A-Za-z0-9_-]{0,63}){0,3}$")


def validate_proxy(proxy: Any, where: str) -> list[str]:
    """The same rules the app applies to a forwarded service."""
    if not isinstance(proxy, dict):
        return [f"{where} must be an object"]
    errors: list[str] = []
    unknown = sorted(set(proxy.keys()) - {"host", "path", "port", "portFile", "waitSeconds"})
    if unknown:
        errors.append(f"{where} has unknown fields: {', '.join(unknown)}")
    if proxy.get("host") not in PROXY_HOSTS:
        errors.append(f"{where}.host must be 127.0.0.1, ::1 or localhost; other addresses are refused")
    path = proxy.get("path", "")
    if not isinstance(path, str) or len(path) > 200 or not PROXY_PATH_RE.match(path):
        errors.append(f"{where}.path must start with / and hold no query, fragment or spaces")
    port, port_file = proxy.get("port"), proxy.get("portFile")
    if (port is None) == (port_file is None):
        errors.append(f"{where} needs either port or portFile")
    if port is not None and (not isinstance(port, int) or isinstance(port, bool) or not 1 <= port <= 65535):
        errors.append(f"{where}.port must be an integer between 1 and 65535")
    if port_file is not None:
        if not isinstance(port_file, dict) or sorted(port_file.keys()) != ["field", "path"]:
            errors.append(f"{where}.portFile must be an object with path and field")
        else:
            if not valid_rel_path(port_file.get("path")):
                errors.append(f"{where}.portFile.path must be a relative path inside the project, written with /")
            if not isinstance(port_file.get("field"), str) or not PORT_FIELD_RE.match(port_file["field"]):
                errors.append(f"{where}.portFile.field must be a field name, optionally dotted")
    wait = proxy.get("waitSeconds")
    if wait is not None and (not isinstance(wait, int) or isinstance(wait, bool) or not 0 <= wait <= 50):
        errors.append(f"{where}.waitSeconds must be an integer between 0 and 50")
    return errors


def paths_overlap(a: str, b: str) -> bool:
    return a == b or a.startswith(b + "/") or b.startswith(a + "/")


def valid_home_path(value: Any) -> bool:
    """A path inside the home folder, written ~/..., that is not the app's own."""
    if not isinstance(value, str) or not value.startswith("~/"):
        return False
    rel = value[2:]
    if not valid_rel_path(rel) or rel in (".", ""):
        return False
    return not any(paths_overlap(rel, p) for p in PROTECTED_HOME_PATHS)


def valid_argument(value: Any) -> bool:
    return isinstance(value, str) and value != "" and len(value) <= 200 and not any(c in value for c in "\x00\r\n")


def validate_program(command: Any, where: str) -> list[str]:
    if not isinstance(command, list) or not command or len(command) > 16 or not all(isinstance(a, str) for a in command):
        return [f"{where} must be a non-empty array of at most 16 strings"]
    program = command[0]
    errors = []
    if program.startswith("/"):
        if not (program.startswith("/usr/") or program.startswith("/opt/")) or os.path.normpath(program) != program or not valid_argument(program):
            errors.append(f"{where} must start with a program name or an absolute path under /usr or /opt")
    elif not CLI_PROGRAM_RE.match(program):
        errors.append(f"{where} must start with a program name or an absolute path under /usr or /opt")
    for arg in command[1:]:
        if not valid_argument(arg) or "${" in arg:
            errors.append(f"{where}: argument {arg!r} is not valid")
    return errors


def validate_cli(cli: Any, where: str) -> list[str]:
    """A terminal program: its command, and optionally the arguments that
    continue the most recent conversation of the folder it starts in."""
    if not isinstance(cli, dict) or "command" not in cli or set(cli.keys()) - {"command", "resume"}:
        return [f'{where} must be {{"command": [...]}}, with an optional "resume": [...]']
    errors = validate_program(cli["command"], f"{where}.command")
    resume = cli.get("resume", [])
    if not isinstance(resume, list) or len(resume) > 8 or not all(valid_argument(a) and "${" not in a for a in resume):
        errors.append(f"{where}.resume must be at most 8 arguments, such as [\"resume\", \"--last\"]")
    return errors


def valid_launch_value(value: Any) -> bool:
    return valid_argument(value) and "${" not in value.replace("${ACCOUNT_HOME}", "")


def validate_client_keys(keys: Any, where: str, at_least: int = 1) -> list[str]:
    if not isinstance(keys, list) or not (at_least <= len(keys) <= 4) or not all(isinstance(k, str) and CONFIG_KEY_RE.match(k) for k in keys):
        return [f"{where} must list {at_least} to 4 names of letters, digits, _ or -"]
    return []


def validate_clients(clients: Any) -> list[str]:
    """contributes.clients: assistant apps to give the computer server to,
    without an accounts adapter. A draft has no desktop apps of its own, so
    desktopApp names another plugin's, as <plugin>/<id>."""
    if clients is None:
        return []
    if not isinstance(clients, list) or not 1 <= len(clients) <= 4:
        return ["contributes.clients must be a list of one to four apps"]
    errors, seen, commands = [], set(), set()
    for i, client in enumerate(clients):
        where = f"contributes.clients[{i}]"
        if not isinstance(client, dict):
            errors.append(f"{where} must be an object")
            continue
        unknown = sorted(set(client.keys()) - {"app", "title", "command", "cli", "desktopApp", "mcpConfig", "route"})
        if unknown:
            errors.append(f"{where} has unknown fields: {', '.join(unknown)}")
        app = client.get("app")
        if not valid_id(app) or app in seen:
            errors.append(f"{where}.app must be a lowercase id, not repeated")
        seen.add(app)
        title = client.get("title")
        if title is not None and (not isinstance(title, str) or not title or title != title.strip() or len(title) > 80):
            errors.append(f"{where}.title must be 1-80 characters, without spaces around it")
        if "cli" in client:
            errors.extend(validate_cli(client["cli"], f"{where}.cli"))
            command = client.get("command", app)
            if not valid_id(command) or command in RESERVED_COMMANDS or command in commands:
                errors.append(f"{where}.command {command!r} must be lowercase letters, digits and hyphens, not repeated, and not a word the terminal already uses")
            commands.add(command)
        elif "command" in client:
            errors.append(f"{where}.command needs a cli, the terminal program it starts")
        ref = client.get("desktopApp")
        if ref is not None and (not isinstance(ref, str) or ref.count("/") != 1 or not all(valid_id(part) for part in ref.split("/"))):
            errors.append(f"{where}.desktopApp must name another plugin's desktop app as <plugin>/<id>")
        errors.extend(validate_search_client({k: v for k, v in client.items() if k in ("mcpConfig", "route")}, where))
    return errors


def validate_search_client(client: Any, where: str) -> list[str]:
    if not isinstance(client, dict):
        return [f"{where} is required, so that the app uses the project search tools (see the accounts topic)"]
    errors = []
    unknown = sorted(set(client.keys()) - {"mcpConfig", "route"})
    if unknown:
        errors.append(f"{where} has unknown fields: {', '.join(unknown)}")
    config = client.get("mcpConfig")
    if not isinstance(config, dict):
        errors.append(f"{where}.mcpConfig is required: the file where the app keeps its MCP servers")
    else:
        unknown = sorted(set(config.keys()) - {"format", "file", "fallbackFiles", "key", "table", "proxyScope"})
        if unknown:
            errors.append(f"{where}.mcpConfig has unknown fields: {', '.join(unknown)}")
        if "proxyScope" in config and (config["proxyScope"] not in ("global", "project", "off")
                                       or config["proxyScope"] == "project" and config.get("format") != "json"):
            errors.append(f"{where}.mcpConfig.proxyScope must be global, project (JSON only) or off")
        if not valid_home_path(config.get("file")):
            errors.append(f"{where}.mcpConfig.file must be a path in the home folder, written ~/...")
        fallbacks = config.get("fallbackFiles", [])
        if not isinstance(fallbacks, list) or len(fallbacks) > 3 or not all(valid_home_path(f) for f in fallbacks) or len({config.get("file"), *fallbacks}) != len(fallbacks) + 1:
            errors.append(f"{where}.mcpConfig.fallbackFiles must be up to three other paths in the home folder, written ~/...")
        fmt = config.get("format")
        if fmt == "json":
            if "table" in config:
                errors.append(f"{where}.mcpConfig: a json file names the servers object with key, not table")
            errors.extend(validate_client_keys(config.get("key"), f"{where}.mcpConfig.key"))
        elif fmt == "toml":
            if "key" in config or not isinstance(config.get("table"), str) or not PORT_FIELD_RE.match(config["table"]):
                errors.append(f"{where}.mcpConfig: a toml file names the servers table, such as mcp_servers")
        else:
            errors.append(f"{where}.mcpConfig.format must be json or toml")
    route = client.get("route")
    if not isinstance(route, dict):
        errors.append(f"{where}.route is required")
        return errors
    unknown = sorted(set(route.keys()) - {"instructions", "disableTools"})
    if unknown:
        errors.append(f"{where}.route has unknown fields: {', '.join(unknown)}")
    if not valid_home_path(route.get("instructions")):
        errors.append(f"{where}.route.instructions must be the app's global instructions file, written ~/...")
    switch = route.get("disableTools")
    if switch is not None:
        at = f"{where}.route.disableTools"
        if not isinstance(switch, dict):
            errors.append(f"{at} must be an object")
        else:
            unknown = sorted(set(switch.keys()) - {"format", "file", "key", "value"})
            if unknown:
                errors.append(f"{at} has unknown fields: {', '.join(unknown)}")
            if switch.get("format") not in ("json", "toml"):
                errors.append(f"{at}.format must be json or toml")
            if not valid_home_path(switch.get("file")):
                errors.append(f"{at}.file must be a path in the home folder, written ~/...")
            errors.extend(validate_client_keys(switch.get("key"), f"{at}.key", 2 if switch.get("format") == "toml" else 1))
            value = switch.get("value")
            if not isinstance(value, (bool, int, float, str)) or len(json.dumps(value)) > 200:
                errors.append(f"{at}.value must be true, false, a number or a short string")
    return errors


def validate_accounts(apps: Any, data: dict[str, Any], servers: list[Any]) -> list[str]:
    """The same rules the app applies to contributes.accounts."""
    roles = data.get("roles") or []
    has_role = ACCOUNT_ROLE in roles
    if not apps:
        return ["the accounts role needs contributes.accounts"] if has_role else []
    if not isinstance(apps, list):
        return ["contributes.accounts must be an array"]
    errors = []
    if not has_role:
        errors.append('contributes.accounts needs "roles": ["accounts"]')
    if data.get("target") != "workspace":
        errors.append('contributes.accounts is for target "workspace"')
    if len(apps) > 4:
        errors.append("at most 4 entries in contributes.accounts")
    if len(servers) != 1 or not isinstance(servers[0], dict) or "proxy" in servers[0]:
        errors.append("contributes.accounts needs one mcpServers entry with a command that implements the account tools")
    ids: set[str] = set()
    commands: set[str] = set()
    needed = set(ACCOUNT_REQUIRED_TOOLS)
    allowed = {"app", "title", "command", "desktopApp", "cli", "login", "home", "launch", "quota", "extensions", "searchClient"}
    for idx, app in enumerate(apps):
        at = f"accounts[{idx}]"
        if not isinstance(app, dict):
            errors.append(f"{at} must be an object")
            continue
        unknown = sorted(set(app.keys()) - allowed)
        if unknown:
            errors.append(f"{at} has unknown fields: {', '.join(unknown)}")
        app_id = app.get("app")
        if not valid_id(app_id):
            errors.append(f"{at}.app must be 1-40 lowercase letters, digits or hyphens")
        title = app.get("title")
        if not isinstance(title, str) or not title.strip() or len(title) > 80:
            errors.append(f"{at}.title must be 1-80 characters")
        command = app.get("command", app_id)
        if not valid_id(command) or command in RESERVED_COMMANDS:
            errors.append(f"{at}.command {command!r} must be lowercase letters, digits and hyphens, and not a word the terminal already uses")
        if app_id in ids or command in commands:
            errors.append(f"{at}: app or command is repeated")
        ids.add(app_id)
        commands.add(command)
        desktop = app.get("desktopApp")
        if desktop is not None:
            match = APP_REF_RE.match(desktop) if isinstance(desktop, str) else None
            if not match or len(desktop) > 81:
                errors.append(f"{at}.desktopApp must be <plugin>/<id>: a desktop app another plugin brings")
            elif not match.group(1):
                errors.append(f"{at}.desktopApp must name the plugin that brings it, as <plugin>/<id>")
        if "cli" in app:
            errors.extend(validate_cli(app["cli"], f"{at}.cli"))
        if desktop is None and "cli" not in app:
            errors.append(f"{at} must name a desktopApp, a cli, or both")
        login = app.get("login")
        if not isinstance(login, dict) or login.get("kind") not in ("desktop", "cli"):
            errors.append(f'{at}.login.kind must be "desktop" or "cli"')
        else:
            unknown = sorted(set(login.keys()) - {"kind", "command"})
            if unknown:
                errors.append(f"{at}.login has unknown fields: {', '.join(unknown)}")
            if login["kind"] == "desktop" and (desktop is None or "command" in login):
                errors.append(f"{at}: a desktop sign-in needs a desktopApp and no command")
            if login["kind"] == "cli":
                errors.extend(validate_program(login.get("command"), f"{at}.login.command"))
        home = app.get("home")
        if home is not None:
            if not isinstance(home, dict) or set(home.keys()) - {"shared", "passthrough"}:
                errors.append(f"{at}.home may only have shared and passthrough")
            else:
                linked = list(DEFAULT_PASSTHROUGH)
                entries = [(e.get("path") if isinstance(e, dict) else None, "shared", e) for e in home.get("shared") or []]
                entries += [(e, "passthrough", None) for e in home.get("passthrough") or []]
                if len(home.get("shared") or []) > 32 or len(home.get("passthrough") or []) > 32:
                    errors.append(f"{at}.home: at most 32 shared and 32 passthrough paths")
                for path, field, entry in entries:
                    if entry is not None and (set(entry.keys()) != {"path", "kind"} or entry.get("kind") not in ("file", "dir")):
                        errors.append(f'{at}.home.shared entries are {{"path": "~/...", "kind": "file" or "dir"}}')
                    if not valid_home_path(path):
                        errors.append(f"{at}.home.{field} {path!r} must be a path in the home folder, written ~/..., and not one the app keeps (the keyring, the assistant's or the workbench's own folders)")
                        continue
                    clash = next((o for o in linked if paths_overlap(path, o)), None)
                    if clash is not None and not (path == clash and field == "passthrough" and clash in DEFAULT_PASSTHROUGH):
                        errors.append(f"{at}.home.{field} {path!r} overlaps {clash!r}")
                    linked.append(path)
        launch = app.get("launch")
        if launch is not None:
            if not isinstance(launch, dict) or set(launch.keys()) - {"args", "env"}:
                errors.append(f"{at}.launch may only have args and env")
            else:
                args = launch.get("args") or []
                env = launch.get("env") or {}
                if not isinstance(args, list) or not isinstance(env, dict) or len(args) > 16 or len(env) > 16:
                    errors.append(f"{at}.launch: at most 16 args and 16 env")
                else:
                    for arg in args:
                        if not valid_launch_value(arg):
                            errors.append(f"{at}.launch.args {arg!r} is not valid; the only variable is ${{ACCOUNT_HOME}}")
                    for key, value in env.items():
                        if not LAUNCH_ENV_RE.match(key) or key in RESERVED_ENV or key.startswith(("LD_", "XDG_", "CAGE_")):
                            errors.append(f"{at}.launch.env {key!r} must be uppercase letters, digits and underscores, and not one the app sets")
                        elif not valid_launch_value(value):
                            errors.append(f"{at}.launch.env {key} is not valid; the only variable is ${{ACCOUNT_HOME}}")
        quota = app.get("quota")
        if quota is not None:
            kinds = quota.get("kinds") if isinstance(quota, dict) else None
            if not isinstance(kinds, list) or not (1 <= len(kinds) <= 2) or len(set(kinds)) != len(kinds) or not all(k in ("window", "model") for k in kinds):
                errors.append(f'{at}.quota.kinds lists "window", "model" or both')
        extensions = app.get("extensions") or []
        if not isinstance(extensions, list) or len(set(extensions)) != len(extensions) or not all(e in ACCOUNT_EXTENSION_TOOLS for e in extensions):
            errors.append(f'{at}.extensions may list "handoff" and "token_stats"')
        else:
            for extension in extensions:
                needed.update(ACCOUNT_EXTENSION_TOOLS[extension])
        errors.extend(validate_search_client(app.get("searchClient"), f"{at}.searchClient"))
    declared = servers[0].get("tools") if servers and isinstance(servers[0], dict) else None
    if isinstance(declared, list):
        names = {t.get("name") for t in declared if isinstance(t, dict)}
        for tool in sorted(needed - names):
            errors.append(f"mcpServers[0].tools does not declare {tool}, which the accounts role needs")
    return errors


def account_tools_needed(manifest: dict[str, Any]) -> set[str]:
    needed: set[str] = set()
    for app in (manifest.get("contributes") or {}).get("accounts") or []:
        if isinstance(app, dict):
            needed.update(ACCOUNT_REQUIRED_TOOLS)
            for extension in app.get("extensions") or []:
                needed.update(ACCOUNT_EXTENSION_TOOLS.get(extension, ()))
    return needed


def validate_conversation_apps(data: dict[str, Any], servers: list[Any]) -> list[str]:
    """Check the draft shape here. The workbench checks sources and commands before submission."""
    contributes = data["contributes"]
    apps = contributes.get("conversations", [])
    desktops = contributes.get("desktopApps", [])
    role = "conversations" in (data.get("roles") or [])
    if not isinstance(apps, list) or not isinstance(desktops, list):
        return ["conversations and desktopApps must be arrays"]
    if not (apps or desktops or role):
        return []
    errors = []
    if data.get("target") != "workspace":
        errors.append('conversations and desktopApps need target "workspace"')
    if len(apps) > 4 or len(desktops) > 4:
        errors.append("at most four entries each in conversations and desktopApps")
    if role != bool(apps) or (role and (len(servers) != 1 or not isinstance(servers[0], dict) or not servers[0].get("command"))):
        errors.append("conversations needs the matching role, sources and one workspace server")
    for app in apps:
        if not isinstance(app, dict) or set(app) != {"app", "sources"} or not valid_id(app.get("app")):
            errors.append("each conversations entry needs an app id and sources")
            continue
        if not isinstance(app["sources"], list) or not 1 <= len(app["sources"]) <= 4:
            errors.append("a conversation app needs one to four sources")
            continue
        for source in app["sources"]:
            if (not isinstance(source, dict) or set(source) - {"id", "kind", "title", "continue"}
                    or not valid_id(source.get("id")) or source.get("kind") not in ("cli", "desktop")):
                errors.append("a conversation source needs an id and kind cli or desktop")
                continue
            options = source.get("continue", {})
            if not isinstance(options, dict) or set(options) - {"terminal", "desktop", "send"}:
                errors.append("invalid conversation continuation options")
    for app in desktops:
        if (not isinstance(app, dict) or set(app) - {"id", "title", "icon", "command", "source", "schemes", "packages", "cliPathEnv"}
                or not valid_id(app.get("id")) or not app.get("title") or not isinstance(app.get("command"), list) or not app["command"]):
            errors.append("each desktopApps entry needs an id, title, source and command")
            continue
        source = app.get("source")
        if not isinstance(source, dict) or source.get("type") not in ("apt", "deb", "archive"):
            errors.append("desktopApps source must be apt, deb or archive")
        if "cliPathEnv" in app and (not role or not re.fullmatch(r"[A-Z][A-Z0-9_]{0,53}_CLI_PATH", str(app["cliPathEnv"]))):
            errors.append("cliPathEnv needs a *_CLI_PATH name and the conversations role")
    return errors


def conversation_tools_needed(manifest: dict[str, Any]) -> set[str]:
    apps = manifest["contributes"].get("conversations", [])
    if not apps:
        return set()
    needed = {"conversations_list", "conversation_read"}
    if any(source.get("continue", {}).get("send") for app in apps for source in app["sources"]):
        needed.update(("conversation_send", "conversation_stop", "conversation_respond"))
    return needed


def validate_platform(platform: Any) -> list[str]:
    """Checks the shape of contributes.platform; the app checks the rest."""
    if platform is None:
        return []
    if not isinstance(platform, dict):
        return ["contributes.platform must be an object"]
    errors: list[str] = []
    unknown = sorted(set(platform.keys()) - {"secrets", "egress", "oauth"})
    if unknown:
        errors.append(f"contributes.platform has unknown fields: {', '.join(unknown)}")
    if "egress" in platform and not isinstance(platform["egress"], bool):
        errors.append("contributes.platform.egress must be true or false")
    secrets = platform.get("secrets")
    if secrets is not None:
        if not isinstance(secrets, dict):
            errors.append("contributes.platform.secrets must be an object")
        else:
            unknown = sorted(set(secrets.keys()) - {"hosts", "release"})
            if unknown:
                errors.append(f"contributes.platform.secrets has unknown fields: {', '.join(unknown)}")
            hosts = secrets.get("hosts")
            if not isinstance(hosts, list) or not 1 <= len(hosts) <= 64 or not all(isinstance(h, str) and h for h in hosts):
                errors.append("contributes.platform.secrets.hosts must list 1 to 64 host patterns such as api.example.com or *.example.com")
            if "release" in secrets and not isinstance(secrets["release"], bool):
                errors.append("contributes.platform.secrets.release must be true or false")
    oauth = platform.get("oauth")
    if oauth is not None:
        if not isinstance(oauth, list) or not 1 <= len(oauth) <= 8 or not all(isinstance(r, dict) for r in oauth):
            errors.append("contributes.platform.oauth must list 1 to 8 sign-in recipes")
        else:
            allowed = {"id", "title", "authorizeUrl", "tokenUrl", "clientId", "clientSecret", "scopes", "pkce", "redirect", "authorizeParams", "tokenFormat"}
            for idx, recipe in enumerate(oauth):
                unknown = sorted(set(recipe.keys()) - allowed)
                if unknown:
                    errors.append(f"contributes.platform.oauth[{idx}] has unknown fields: {', '.join(unknown)}")
                missing = [k for k in ("id", "title", "authorizeUrl", "tokenUrl", "clientId", "redirect") if k not in recipe]
                if missing:
                    errors.append(f"contributes.platform.oauth[{idx}] is missing: {', '.join(missing)}")
        if secrets is None:
            errors.append("contributes.platform.oauth needs contributes.platform.secrets: its hosts bound where the tokens are sent")
    if secrets is None and platform.get("egress") is not True:
        errors.append("contributes.platform asks for nothing: declare secrets, egress or both")
    return errors


def validate_manifest_dict(data: Any, expected_name: str) -> tuple[list[str], list[str], dict[str, Any] | None]:
    errors: list[str] = []
    warnings: list[str] = []
    if not isinstance(data, dict):
        return ["extension.json must be a JSON object"], warnings, None

    allowed_top = {
        "name", "displayName", "version", "description", "icon",
        "target", "platforms", "permissions", "categories", "contributes", "roles",
    }
    unknown = sorted(set(data.keys()) - allowed_top)
    if unknown:
        errors.append(f"extension.json contains unknown top-level fields: {', '.join(unknown)}")

    name = data.get("name")
    if not valid_id(name):
        errors.append("name must be 1-40 lowercase letters, digits, or hyphens")
    elif name != expected_name:
        errors.append(f"manifest name '{name}' must match draft folder name '{expected_name}'")

    if "displayName" in data:
        dn = data["displayName"]
        if not isinstance(dn, str) or not dn.strip() or len(dn) > 80:
            errors.append("displayName must be a non-empty string up to 80 characters")

    version = data.get("version")
    if not isinstance(version, str) or not VERSION_RE.match(version):
        errors.append("version must be semantic version X.Y.Z (e.g. 0.1.0)")

    desc = data.get("description")
    if not isinstance(desc, str) or not desc.strip() or len(desc) > 600:
        errors.append("description must be a non-empty string up to 600 characters")

    if "icon" in data and data["icon"] != "":
        if not valid_rel_path(data["icon"], (".svg", ".png")):
            errors.append("icon must be a relative .svg or .png path inside the extension folder")

    target = data.get("target")
    if target not in KNOWN_TARGETS:
        errors.append("target must be 'workspace' or 'local'")

    if "platforms" in data:
        if target == "workspace":
            errors.append("platforms is only allowed when target is 'local'")
        elif not isinstance(data["platforms"], list) or not all(p in KNOWN_PLATFORMS for p in data["platforms"]):
            errors.append("platforms must be a list of darwin, linux, or windows")

    perms = data.get("permissions")
    if not isinstance(perms, list) or not all(isinstance(p, str) and p in KNOWN_PERMISSIONS for p in perms):
        errors.append(f"permissions must be a list using only: {', '.join(KNOWN_PERMISSIONS)}")
    elif len(set(perms)) != len(perms):
        errors.append("permissions must not contain duplicates")

    if "categories" in data:
        cats = data["categories"]
        if not isinstance(cats, list) or len(cats) > 3 or not all(isinstance(c, str) and c in KNOWN_CATEGORIES for c in cats):
            errors.append(f"categories may list at most 3 values from: {', '.join(KNOWN_CATEGORIES)}")

    if "roles" in data:
        roles = data["roles"]
        if not isinstance(roles, list) or len(set(map(str, roles))) != len(roles) or not all(r in (ACCOUNT_ROLE, "conversations") for r in roles):
            errors.append('draft roles may include accounts and conversations once each')
            return errors, warnings, None

    contributes = data.get("contributes")
    if not isinstance(contributes, dict):
        errors.append("contributes must be an object")
        return errors, warnings, None

    allowed_contributes = {"mcpServers", "views", "settings", "accounts", "platform", "clients", "conversations", "desktopApps"}
    unknown_c = sorted(set(contributes.keys()) - allowed_contributes)
    if unknown_c:
        errors.append(f"contributes contains unknown fields: {', '.join(unknown_c)}")
    errors.extend(validate_clients(contributes.get("clients")))

    errors.extend(validate_platform(contributes.get("platform")))

    servers = contributes.get("mcpServers") or []
    views = contributes.get("views") or []
    settings = contributes.get("settings") or []
    if not isinstance(servers, list) or not isinstance(views, list) or not isinstance(settings, list):
        errors.append("contributes.mcpServers, views, and settings must be arrays when present")
        return errors, warnings, None

    if len(servers) == 0 and len(views) == 0:
        errors.append("contributes must define at least one mcpServer or one view")
    if len(servers) > 1:
        errors.append("at most one entry in contributes.mcpServers is currently supported")

    server_ids: set[str] = set()
    for idx, srv in enumerate(servers):
        if not isinstance(srv, dict):
            errors.append(f"mcpServers[{idx}] must be an object")
            continue
        unknown_s = sorted(set(srv.keys()) - {"id", "command", "proxy", "tools"})
        if unknown_s:
            errors.append(f"mcpServers[{idx}] has unknown fields: {', '.join(unknown_s)}")
        sid = srv.get("id")
        if not valid_id(sid):
            errors.append(f"mcpServers[{idx}].id is invalid")
        elif sid in server_ids:
            errors.append(f"duplicate mcpServers id '{sid}'")
        else:
            server_ids.add(sid)
        if "tools" in srv:
            if "proxy" in srv:
                errors.append(f"mcpServers[{idx}]: a forwarded service's tools come from the service and are not declared")
            errors.extend(validate_declaration(srv["tools"], f"mcpServers[{idx}].tools"))
        elif target == "local" and "proxy" not in srv:
            errors.append(NO_DECLARATION_ERROR.format(idx=idx))
        if "proxy" in srv:
            if "command" in srv:
                errors.append(f"mcpServers[{idx}] gives both command and proxy; a proxy has no command")
            errors.extend(validate_proxy(srv["proxy"], f"mcpServers[{idx}].proxy"))
            if target != "local":
                errors.append("a proxy forwards a service on the user's computer: target must be 'local'")
            if perms:
                errors.append("a proxy runs no code of its own: permissions must be []")
            if views or settings or len(servers) != 1:
                errors.append("a proxy plugin contributes only its one server: no views or settings")
            continue
        cmd = srv.get("command")
        if not isinstance(cmd, list) or not cmd or not all(isinstance(arg, str) and arg != "" for arg in cmd):
            errors.append(f"mcpServers[{idx}].command must be a non-empty array of strings")
        elif "${PROJECT_DIR}" in cmd[0]:
            errors.append(f"mcpServers[{idx}].command[0] cannot contain ${{PROJECT_DIR}}")

    view_ids: set[str] = set()
    for idx, view in enumerate(views):
        if not isinstance(view, dict):
            errors.append(f"views[{idx}] must be an object")
            continue
        unknown_v = sorted(set(view.keys()) - {"id", "title", "icon", "entry", "server", "openUrls", "presentation", "width", "height"})
        if unknown_v:
            errors.append(f"views[{idx}] has unknown fields: {', '.join(unknown_v)}")
        vid = view.get("id")
        if not valid_id(vid):
            errors.append(f"views[{idx}].id is invalid")
        elif vid in view_ids:
            errors.append(f"duplicate views id '{vid}'")
        else:
            view_ids.add(vid)
        vtitle = view.get("title")
        if not isinstance(vtitle, str) or not vtitle.strip() or len(vtitle) > 80:
            errors.append(f"views[{idx}].title must be a non-empty string up to 80 chars")
        ventry = view.get("entry")
        if not valid_rel_path(ventry, (".html", ".htm")):
            errors.append(f"views[{idx}].entry must be a relative .html/.htm file path")
        if "icon" in view and view["icon"] != "":
            if not valid_rel_path(view["icon"], (".svg", ".png")):
                errors.append(f"views[{idx}].icon must be a relative .svg or .png file path")
        if "server" in view and view["server"] != "":
            if view["server"] not in server_ids:
                errors.append(f"views[{idx}].server '{view['server']}' does not match any mcpServers id")
        if "openUrls" in view:
            open_urls = view["openUrls"]
            if not isinstance(open_urls, list) or not all(valid_open_url(u) for u in open_urls):
                errors.append(f"views[{idx}].openUrls contains an invalid URL pattern")
        vpresentation = view.get("presentation", "")
        if vpresentation != "" and vpresentation not in ("page", "floating"):
            errors.append(f"views[{idx}].presentation must be 'page' or 'floating'")
        for dim, lo, hi in (("width", 220, 720), ("height", 100, 720)):
            if dim in view:
                if vpresentation != "floating":
                    errors.append(f"views[{idx}].{dim} is only allowed when presentation is 'floating'")
                elif not isinstance(view[dim], int) or isinstance(view[dim], bool) or not (lo <= view[dim] <= hi):
                    errors.append(f"views[{idx}].{dim} must be an integer between {lo} and {hi}")

    if len(settings) > 20:
        errors.append("contributes.settings supports at most 20 items")
    setting_ids: set[str] = set()
    setting_envs: set[str] = set()
    for idx, st in enumerate(settings):
        if not isinstance(st, dict):
            errors.append(f"settings[{idx}] must be an object")
            continue
        unknown_st = sorted(set(st.keys()) - {"id", "title", "description", "type", "env", "required", "default", "choices"})
        if unknown_st:
            errors.append(f"settings[{idx}] has unknown fields: {', '.join(unknown_st)}")
        stid = st.get("id")
        if not valid_id(stid) or stid in setting_ids:
            errors.append(f"settings[{idx}].id is invalid or duplicated")
        else:
            setting_ids.add(stid)
        sttitle = st.get("title")
        if not isinstance(sttitle, str) or not sttitle.strip() or len(sttitle) > 80:
            errors.append(f"settings[{idx}].title must be 1-80 characters")
        if "description" in st and (not isinstance(st["description"], str) or len(st["description"]) > 500):
            errors.append(f"settings[{idx}].description must be at most 500 characters")
        sttype = st.get("type")
        if sttype not in ("string", "secret", "boolean", "choice"):
            errors.append(f"settings[{idx}].type must be string, secret, boolean, or choice")
        env_name = st.get("env")
        if (
            not isinstance(env_name, str)
            or not ENV_RE.match(env_name)
            or env_name in RESERVED_ENV
            or env_name.startswith("LD_")
            or env_name.startswith("DYLD_")
            or env_name in setting_envs
        ):
            errors.append(f"settings[{idx}].env '{env_name}' is invalid, reserved, or duplicated")
        else:
            setting_envs.add(env_name)
        default_val = st.get("default", "")
        if default_val != "":
            if not isinstance(default_val, str) or len(default_val) > 8192 or any(c in default_val for c in ("\x00", "\r", "\n")):
                errors.append(f"settings[{idx}].default is invalid")
            if sttype == "secret":
                errors.append(f"settings[{idx}] of type secret cannot define a default value")
            if sttype == "boolean" and default_val not in ("true", "false"):
                errors.append(f"settings[{idx}] of type boolean default must be 'true' or 'false'")
        if sttype == "choice":
            choices = st.get("choices")
            if not isinstance(choices, list) or not (1 <= len(choices) <= 20) or len(set(choices)) != len(choices):
                errors.append(f"settings[{idx}] of type choice requires 1-20 unique choices")
            elif default_val and default_val not in choices:
                errors.append(f"settings[{idx}].default must be one of choices")
        elif "choices" in st and st["choices"]:
            errors.append(f"settings[{idx}].choices is only valid when type is choice")

    errors.extend(validate_conversation_apps(data, servers))
    errors.extend(validate_accounts(contributes.get("accounts"), data, servers))

    return errors, warnings, data


def scan_draft_files(draft_dir: Path) -> tuple[list[dict[str, Any]], list[str]]:
    errors: list[str] = []
    files: list[dict[str, Any]] = []
    total_bytes = 0
    if not draft_dir.exists() or not draft_dir.is_dir() or draft_dir.is_symlink():
        return files, ["draft directory does not exist or is not a plain folder"]

    for dirpath, dirnames, filenames in os.walk(draft_dir, followlinks=False):
        dirnames[:] = sorted(d for d in dirnames if d not in IGNORED_DIR_NAMES)
        for dname in list(dirnames):
            full_d = Path(dirpath) / dname
            if full_d.is_symlink():
                rel = full_d.relative_to(draft_dir).as_posix()
                errors.append(f"symbolic links are not allowed: {rel}")
                dirnames.remove(dname)
        for fname in sorted(filenames):
            full_f = Path(dirpath) / fname
            rel = full_f.relative_to(draft_dir).as_posix()
            st = os.lstat(full_f)
            if not stat.S_ISREG(st.st_mode):
                errors.append(f"only plain files are allowed: {rel}")
                continue
            total_bytes += st.st_size
            if len(files) >= MAX_FILES or total_bytes > MAX_TOTAL_BYTES:
                errors.append("extension exceeds file count (2000) or size limit (100 MiB)")
                return files, errors
            raw = full_f.read_bytes()
            files.append({
                "path": rel,
                "size": len(raw),
                "sha256": hashlib.sha256(raw).hexdigest(),
                "text": is_probably_text(raw),
            })
    return files, errors


def check_view_csp(draft_dir: Path, view: dict[str, Any]) -> tuple[list[str], list[str]]:
    errors: list[str] = []
    warnings: list[str] = []
    entry_rel = view.get("entry", "")
    entry_path = draft_dir / Path(entry_rel)
    if not entry_path.is_file():
        return [f"view entry file not found: {entry_rel}"], warnings

    view_dir = entry_path.parent
    for root_dir, _, filenames in os.walk(view_dir, followlinks=False):
        for fname in sorted(filenames):
            full = Path(root_dir) / fname
            rel = full.relative_to(draft_dir).as_posix()
            ext = full.suffix.lower()
            if ext not in ALLOWED_VIEW_EXTS:
                errors.append(f"view folder contains disallowed file extension: {rel}")
            if full.stat().st_size > MAX_VIEW_FILE_BYTES:
                errors.append(f"view file exceeds 20 MiB limit: {rel}")

    html = entry_path.read_text(encoding="utf-8", errors="replace")
    for match in re.finditer(r"<script\b([^>]*)>(.*?)</script>", html, re.IGNORECASE | re.DOTALL):
        attrs, body = match.group(1), match.group(2)
        if not re.search(r'\bsrc\s*=', attrs, re.IGNORECASE) and body.strip():
            errors.append(f"inline <script> is blocked by sandbox CSP in {entry_rel}; move JS to a separate file")
    if re.search(r'\bon[a-z]+\s*=\s*["\']', html, re.IGNORECASE):
        errors.append(f"inline event handlers (on*=) are blocked by sandbox CSP in {entry_rel}")

    found_init = False
    for root_dir, _, filenames in os.walk(view_dir, followlinks=False):
        for fname in sorted(filenames):
            if not fname.lower().endswith((".js", ".mjs")):
                continue
            full = Path(root_dir) / fname
            rel = full.relative_to(draft_dir).as_posix()
            code = full.read_text(encoding="utf-8", errors="replace")
            if "ui/initialize" in code:
                found_init = True
            for pattern, label in (
                (r"\beval\s*\(", "eval()"),
                (r"\bnew\s+Function\s*\(", "new Function()"),
                (r"\blocalStorage\b", "localStorage (use ui/setState instead)"),
                (r"\bwindow\.open\s*\(", "window.open() (use ui/openUrl instead)"),
                (r"\bfetch\s*\(", "fetch() (sandboxed views cannot access network; call MCP tools instead)"),
                (r"\bXMLHttpRequest\b", "XMLHttpRequest (sandboxed views cannot access network)"),
                (r"\bnew\s+Worker\s*\(", "Worker"),
            ):
                if re.search(pattern, code):
                    errors.append(f"disallowed sandbox API in {rel}: {label}")
    if not found_init:
        warnings.append(f"no script in {view_dir.relative_to(draft_dir).as_posix() or '.'} mentions 'ui/initialize'; views must call ui/initialize first")
    return errors, warnings


def smoke_test_mcp(draft_dir: Path, command: list[str], target: str) -> tuple[list[str], list[str], list[dict[str, Any]]]:
    errors, warnings, discovered, _ = smoke_test_mcp_raw(draft_dir, command, target)
    return errors, warnings, discovered


def smoke_test_mcp_raw(draft_dir: Path, command: list[str], target: str) -> tuple[list[str], list[str], list[dict[str, Any]], list[Any] | None]:
    """smoke_test_mcp, also returning the raw tools/list answer (None if the server did not answer one)."""
    kept: list[Any] = []
    errors, warnings, discovered = _smoke_test(draft_dir, command, target, kept.append)
    return errors, warnings, discovered, (kept[0] if kept else None)


def _smoke_test(draft_dir: Path, command: list[str], target: str, keep) -> tuple[list[str], list[str], list[dict[str, Any]]]:
    errors: list[str] = []
    warnings: list[str] = []
    discovered_tools: list[dict[str, Any]] = []

    program = command[0]
    args = command[1:]
    if any("${PROJECT_DIR}" in a for a in args):
        args = [a.replace("${PROJECT_DIR}", str(draft_dir)) for a in args]

    resolved = program
    if "/" not in program and (draft_dir / program).is_file():
        resolved = str(draft_dir / program)
    elif "/" in program and not os.path.isabs(program):
        resolved = str(draft_dir / program)
    elif shutil.which(program) is None:
        if target == "local":
            warnings.append(f"program '{program}' is not installed in this workspace; smoke test deferred until installation")
            return errors, warnings, discovered_tools
        return [f"MCP command program not found: {program}"], warnings, discovered_tools

    clean_env = {
        key: os.environ[key]
        for key in ("HOME", "USER", "LOGNAME", "SHELL", "PATH", "LANG", "LC_ALL", "TZ")
        if key in os.environ
    }
    proc = None
    try:
        proc = subprocess.Popen(
            [resolved, *args],
            cwd=str(draft_dir),
            env=clean_env,
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )
        assert proc.stdin is not None and proc.stdout is not None
        messages = [
            {
                "jsonrpc": "2.0",
                "id": 1,
                "method": "initialize",
                "params": {
                    "protocolVersion": "2024-11-05",
                    "capabilities": {},
                    "clientInfo": {"name": "validator", "version": "1"},
                },
            },
            {"jsonrpc": "2.0", "method": "notifications/initialized"},
            {"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": {}},
        ]
        payload = "\n".join(json.dumps(m) for m in messages) + "\n"
        stdout, stderr = proc.communicate(payload, timeout=10)
    except subprocess.TimeoutExpired:
        if proc is not None:
            proc.kill()
            proc.communicate()
        return ["MCP server timed out during initialize/tools/list (10s limit)"], warnings, discovered_tools
    except Exception as exc:
        return [f"failed to start MCP server: {exc}"], warnings, discovered_tools

    replies: dict[Any, dict[str, Any]] = {}
    for line in stdout.splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            obj = json.loads(line)
        except json.JSONDecodeError:
            errors.append(f"MCP server wrote non-JSON output to stdout: {line[:120]}")
            continue
        if isinstance(obj, dict) and "id" in obj:
            replies[obj["id"]] = obj

    init_reply = replies.get(1)
    if not init_reply or "error" in init_reply or "result" not in init_reply:
        detail = stderr.strip()[:300]
        errors.append(f"MCP server did not return a valid initialize response{': ' + detail if detail else ''}")
        return errors, warnings, discovered_tools

    list_reply = replies.get(2)
    if not list_reply or "error" in list_reply or not isinstance(list_reply.get("result"), dict):
        errors.append("MCP server did not return a valid tools/list response")
        return errors, warnings, discovered_tools

    raw_tools = list_reply["result"].get("tools")
    if not isinstance(raw_tools, list):
        errors.append("tools/list result.tools must be an array")
        return errors, warnings, discovered_tools

    keep(raw_tools)
    seen_names: set[str] = set()
    for tool in raw_tools:
        if not isinstance(tool, dict) or not isinstance(tool.get("name"), str) or not tool["name"].strip():
            errors.append("each tool must have a non-empty string name")
            continue
        tname = tool["name"]
        if tname in seen_names:
            errors.append(f"duplicate tool name '{tname}'")
        seen_names.add(tname)
        ui_meta = (tool.get("_meta") or {}).get("ui") if isinstance(tool.get("_meta"), dict) else None
        vis = ui_meta.get("visibility") if isinstance(ui_meta, dict) else None
        page_only = isinstance(vis, list) and "model" not in vis and "app" in vis
        if not page_only and tname in RESERVED_TOOL_NAMES:
            errors.append(f"tool name '{tname}' is reserved; choose a distinct name")
        discovered_tools.append({
            "name": tname,
            "description": tool.get("description", ""),
            "page_only": page_only,
        })

    return errors, warnings, discovered_tools


def run_validation(name: str, update_declaration: bool = False) -> dict[str, Any]:
    if not valid_id(name):
        return {"ok": False, "errors": ["invalid draft name"], "warnings": [], "tools": [], "files": []}
    draft_dir = drafts_root() / name
    files, file_errors = scan_draft_files(draft_dir)
    if file_errors:
        return {"ok": False, "errors": file_errors, "warnings": [], "tools": [], "files": files}

    manifest_path = draft_dir / "extension.json"
    if not manifest_path.is_file():
        return {"ok": False, "errors": ["missing extension.json in draft directory"], "warnings": [], "tools": [], "files": files}

    try:
        manifest_raw = json.loads(manifest_path.read_text(encoding="utf-8"))
    except Exception as exc:
        return {"ok": False, "errors": [f"extension.json is not valid JSON: {exc}"], "warnings": [], "tools": [], "files": files}

    errors, warnings, manifest = validate_manifest_dict(manifest_raw, name)
    if update_declaration:
        # The declaration about to be written is the fix for a missing one.
        errors = [e for e in errors if e != NO_DECLARATION_ERROR.format(idx=0)]
        if not errors and manifest is None:
            errors = ["extension.json could not be checked"]
    discovered_tools: list[dict[str, Any]] = []
    if manifest:
        icon = manifest.get("icon")
        if icon:
            icon_path = draft_dir / Path(icon)
            if not icon_path.is_file():
                warnings.append(f"icon file '{icon}' was not found")
            elif icon_path.stat().st_size > MAX_ICON_BYTES:
                errors.append(f"icon file '{icon}' exceeds 256 KB")

        contributes = manifest.get("contributes") or {}
        if not errors and any(app.get("cliPathEnv") for app in contributes.get("desktopApps", [])):
            launcher = draft_dir / "desktop-cli.py"
            if not launcher.is_file() or not launcher.stat().st_size:
                errors.append("cliPathEnv needs a non-empty desktop-cli.py in the draft")
        for view in contributes.get("views") or []:
            v_err, v_warn = check_view_csp(draft_dir, view)
            errors.extend(v_err)
            warnings.extend(v_warn)

        servers = contributes.get("mcpServers") or []
        if servers and not errors and "proxy" in servers[0]:
            warnings.append("the service is on the user's computer, which this environment cannot reach: only the manifest was checked here. The app connects and checks the forwarded tools when the user installs the plugin.")
        elif servers and not errors:
            m_err, m_warn, discovered_tools, raw_tools = smoke_test_mcp_raw(draft_dir, servers[0]["command"], manifest.get("target", "workspace"))
            if update_declaration:
                if raw_tools is None or m_err:
                    m_err = m_err or ["the server could not be started in this workspace, so its declaration cannot be written from tools/list; write contributes.mcpServers[0].tools by hand (see the mcp topic)"]
                    errors.extend(m_err)
                else:
                    manifest_raw["contributes"]["mcpServers"][0]["tools"] = declaration_from_tools(raw_tools)
                    manifest_path.write_text(json.dumps(manifest_raw, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
                    report = run_validation(name)
                    report["warnings"].insert(0, "the tool declaration in extension.json was written from tools/list")
                    return report
            else:
                errors.extend(m_err)
                offered = {t.get("name") for t in raw_tools or [] if isinstance(t, dict)}
                if raw_tools is not None:
                    for tool in sorted(conversation_tools_needed(manifest) - offered):
                        errors.append(f"the server does not offer {tool}, which the conversations role needs")
                    for tool in sorted(account_tools_needed(manifest) - offered):
                        errors.append(f"the server does not offer {tool}, which the accounts role needs (see the accounts topic)")
                if raw_tools is not None and "tools" in servers[0]:
                    for diff in compare_declaration(servers[0]["tools"], raw_tools):
                        errors.append(f"the tool declaration is out of date ({diff}); run plugin_validate with update_declaration=true or fix contributes.mcpServers[0].tools")
            warnings.extend(m_warn)

    return {
        "ok": len(errors) == 0,
        "name": name,
        "draft_dir": str(draft_dir),
        "manifest": manifest,
        "errors": errors,
        "warnings": warnings,
        "tools": discovered_tools,
        "files": files,
    }


def tool_submit_draft(args: dict[str, Any]) -> dict[str, Any]:
    name = args.get("name", "")
    summary = str(args.get("summary") or "").strip()[:500]
    report = run_validation(name)
    if not report["ok"]:
        return err_result("validation failed; fix errors before submitting:\n" + json.dumps(report, indent=2))

    draft_dir = drafts_root() / name
    sub_root = submissions_root()
    sub_root.mkdir(parents=True, exist_ok=True)
    target_dir = sub_root / name

    staging = Path(tempfile.mkdtemp(prefix=f".submitting-{name}-", dir=str(sub_root)))
    try:
        files_out = staging / "files"
        files_out.mkdir(parents=True, exist_ok=True)
        for item in report["files"]:
            rel = item["path"]
            src = draft_dir / Path(rel)
            dst = files_out / Path(rel)
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(src, dst)

        manifest = report["manifest"] or {}
        submission = {
            "id": name,
            "name": name,
            "displayName": manifest.get("displayName", ""),
            "version": manifest.get("version", ""),
            "description": manifest.get("description", ""),
            "summary": summary,
            "target": manifest.get("target", "workspace"),
            "platforms": manifest.get("platforms", []),
            "permissions": manifest.get("permissions", []),
            "categories": manifest.get("categories", []),
            "contributes": manifest.get("contributes", {}),
            "submittedAt": datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds"),
            "tools": report["tools"],
            "warnings": report["warnings"],
            "files": report["files"],
        }
        (staging / "submission.json").write_text(json.dumps(submission, indent=2) + "\n", encoding="utf-8")

        backup = None
        if target_dir.exists():
            backup = Path(tempfile.mkdtemp(prefix=f".replacing-{name}-", dir=str(sub_root)))
            shutil.rmtree(backup)
            target_dir.rename(backup)
        try:
            staging.rename(target_dir)
        except Exception:
            if backup and backup.exists():
                backup.rename(target_dir)
            raise
        if backup and backup.exists():
            shutil.rmtree(backup, ignore_errors=True)
    except Exception as exc:
        shutil.rmtree(staging, ignore_errors=True)
        return err_result(f"failed to freeze submission snapshot: {exc}")

    return ok_json({
        "submitted": True,
        "id": name,
        "version": submission["version"],
        "target": submission["target"],
        "tools": submission["tools"],
        "warnings": submission["warnings"],
        "message": "Draft validated and submitted. Ask the user to open the Plugins panel -> Pending Drafts to review and install.",
    })


def tool_list_drafts() -> dict[str, Any]:
    d_root = drafts_root()
    s_root = submissions_root()
    items = []
    if d_root.is_dir():
        for entry in sorted(d_root.iterdir(), key=lambda p: p.name):
            if not entry.is_dir() or entry.name.startswith(".") or not valid_id(entry.name):
                continue
            sub_meta = s_root / entry.name / "submission.json"
            submitted_at = ""
            if sub_meta.is_file():
                try:
                    submitted_at = json.loads(sub_meta.read_text(encoding="utf-8")).get("submittedAt", "")
                except Exception:
                    submitted_at = ""
            manifest_info: dict[str, Any] = {}
            mpath = entry / "extension.json"
            if mpath.is_file():
                try:
                    manifest_info = json.loads(mpath.read_text(encoding="utf-8"))
                except Exception:
                    manifest_info = {}
            items.append({
                "name": entry.name,
                "path": str(entry),
                "display_name": manifest_info.get("displayName", ""),
                "version": manifest_info.get("version", ""),
                "target": manifest_info.get("target", ""),
                "submitted": bool(submitted_at),
                "submitted_at": submitted_at,
            })
    return ok_json({"drafts_dir": str(d_root), "drafts": items})


def tool_search_plugins(args: dict[str, Any]) -> dict[str, Any]:
    query = str(args.get("query") or "").strip().lower()
    category = str(args.get("category") or "").strip().lower()
    installed_only = bool(args.get("installed_only"))
    raw_limit = args.get("limit", 10)
    try:
        limit = max(1, min(30, int(raw_limit)))
    except (TypeError, ValueError):
        limit = 10

    catalog_file = market_catalog_path()
    catalog_data: dict[str, Any] = {"updated_at": "", "plugins": []}
    if catalog_file.is_file():
        try:
            loaded = json.loads(catalog_file.read_text(encoding="utf-8"))
            if isinstance(loaded, dict) and isinstance(loaded.get("plugins"), list):
                catalog_data = loaded
        except Exception:
            pass

    tokens = [tok for tok in re.split(r"[\s,;/|_-]+", query) if tok]
    scored: list[tuple[int, dict[str, Any]]] = []
    for item in catalog_data.get("plugins") or []:
        if not isinstance(item, dict):
            continue
        if installed_only and not item.get("installed"):
            continue
        cats = [str(c).lower() for c in (item.get("categories") or [])]
        if category and category not in cats:
            continue

        name = str(item.get("name") or "").lower()
        display = str(item.get("display_name") or "").lower()
        desc = str(item.get("description") or "").lower()
        localized = " ".join(
            f"{v.get('displayName', '')} {v.get('description', '')}"
            for v in (item.get("i18n") or {}).values()
            if isinstance(v, dict)
        ).lower()
        haystack = f"{name} {display} {desc} {' '.join(cats)} {localized}"

        if tokens:
            score = 0
            for tok in tokens:
                if tok == name:
                    score += 100
                elif tok in name:
                    score += 40
                elif tok in display or tok in cats:
                    score += 25
                elif tok in desc or tok in localized:
                    score += 12
            if score == 0:
                continue
        else:
            score = 10 if item.get("installed") else 1

        if item.get("installed"):
            score += 5
        scored.append((score, item))

    scored.sort(key=lambda pair: (-pair[0], str(pair[1].get("name") or "")))
    matches = []
    for _, item in scored[:limit]:
        matches.append({
            "name": item.get("name", ""),
            "display_name": item.get("display_name", ""),
            "version": item.get("version", ""),
            "description": item.get("description", ""),
            "categories": item.get("categories", []),
            "permissions": item.get("permissions", []),
            "target": item.get("target", "workspace"),
            "installed": bool(item.get("installed")),
            "installed_version": item.get("installed_version", ""),
            "supported": bool(item.get("supported", True)),
            "has_view": bool(item.get("has_view")),
            "has_mcp": bool(item.get("has_mcp", True)),
        })

    if any(m["installed"] for m in matches):
        recommendation = "Matching plugin(s) are already installed. Use their tools directly, or ask the user to enable them in Plugins if turned off."
    elif matches:
        recommendation = "Ready-made matching plugin(s) exist in the plugin market. Recommend that the user install one from the Plugins Market instead of building a duplicate."
    elif not catalog_data.get("plugins"):
        recommendation = "The local plugin market index is currently empty or still loading. You may ask the user to refresh the Plugins Market, or create a custom plugin using plugin_get_guide and plugin_scaffold."
    else:
        recommendation = "No existing plugin matches this request. Call plugin_get_guide and plugin_scaffold to create a custom plugin, validate it with plugin_validate, and submit it with plugin_submit_draft."

    return ok_json({
        "query": query,
        "category": category,
        "catalog_updated_at": catalog_data.get("updated_at", ""),
        "total_catalog_count": len(catalog_data.get("plugins") or []),
        "matches": matches,
        "recommendation": recommendation,
    })


def ok_json(payload: Any) -> dict[str, Any]:
    return {"content": [{"type": "text", "text": json.dumps(payload, indent=2, ensure_ascii=False)}]}


def err_result(message: str) -> dict[str, Any]:
    return {"isError": True, "content": [{"type": "text", "text": message}]}


def handle_tool_call(name: str, args: dict[str, Any]) -> dict[str, Any]:
    if name == "search_plugins":
        return tool_search_plugins(args or {})
    if name == "plugin_get_guide":
        topic = (args or {}).get("topic")
        if topic:
            if topic not in GUIDE_SECTIONS:
                return err_result("unknown topic; choose from overview, mcp, view, settings, search, proxy, accounts")
            return {"content": [{"type": "text", "text": GUIDE_SECTIONS[topic]}]}
        full = "\n\n".join(GUIDE_SECTIONS[k] for k in ("overview", "mcp", "view", "settings", "search"))
        return {"content": [{"type": "text", "text": full}]}
    if name == "plugin_scaffold":
        return tool_scaffold(args or {})
    if name == "plugin_validate":
        return ok_json(run_validation((args or {}).get("name", ""), bool((args or {}).get("update_declaration"))))
    if name == "plugin_submit_draft":
        return tool_submit_draft(args or {})
    if name == "plugin_list_drafts":
        return tool_list_drafts()
    return err_result(f"unknown tool: {name}")


def answer(message: dict[str, Any]) -> dict[str, Any] | None:
    method = message.get("method")
    params = message.get("params") or {}
    if method == "initialize":
        return {
            "protocolVersion": params.get("protocolVersion", "2024-11-05"),
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "plugin-studio", "version": "0.1.0"},
        }
    if method == "tools/list":
        return {"tools": TOOLS}
    if method == "tools/call":
        return handle_tool_call(params.get("name", ""), params.get("arguments") or {})
    if method == "ping":
        return {}
    return None


def main() -> None:
    for raw in sys.stdin:
        line = raw.strip()
        if not line:
            continue
        request = json.loads(line)
        if "id" not in request:
            continue
        result = answer(request)
        reply: dict[str, Any] = {"jsonrpc": "2.0", "id": request["id"]}
        if result is None:
            reply["error"] = {"code": -32601, "message": "method not found"}
        else:
            reply["result"] = result
        sys.stdout.write(json.dumps(reply) + "\n")
        sys.stdout.flush()


if __name__ == "__main__":
    main()
