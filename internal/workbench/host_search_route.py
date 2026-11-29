# A PreToolUse hook that keeps a client's own recursive searches on the
# search tools. It reads the hook event on stdin and, when the search tools
# can serve every path the call would search, refuses the call and names the
# tools to use instead. Wherever they cannot, it lets the call run as it
# would have (the fallback):
#   - a path inside a shared project folder: the way to the computer is not
#     known to be healthy (computer.status.json), or the search role is not
#     available (turned off, no program, no provider: search.status.json);
#   - any other path, searched here: the search role is not available, or
#     this environment has no rg.
# Both files are read on every call, so a change applies at once. Anything
# unexpected lets the call run: the hook never stands in the way of work.
#
# Caught: Claude Code's Grep and Glob, and in Bash grep -r, rg, find, fd,
# ag and git grep. rg, grep and ag reading a pipe are left alone.
import json
import os
import shlex
import sys
import time
from pathlib import Path

STATE = Path.home() / ".local/share/mcp-relay"
SEARCH_STATUS = STATE / "search.status.json"
CHANNEL_STATUS = STATE / "computer.status.json"
# rg in this environment, from the system packages; never one on PATH.
LOCAL_RG = "/usr/bin/rg"
# A check older than this is not trusted either way.
FRESH = 90

SEARCH_PROGRAMS = {"rg", "ag", "fd", "fdfind", "find"}
GREPS = {"grep", "egrep", "fgrep"}
WRAPPERS = {"sudo", "command", "nice", "nohup", "time", "exec", "builtin"}
SEPARATORS = {"|", "||", "&&", ";", "&", "|&", ";;", "(", ")"}


def load(path):
    try:
        with open(path, encoding="utf-8") as source:
            data = json.load(source)
    except (OSError, ValueError):
        return None
    return data if isinstance(data, dict) else None


def channel_ok(channel, now):
    """Whether the latest check of the way to the computer, recent enough
    to trust, found it healthy."""
    if not channel or channel.get("ok") is not True:
        return False
    checked = channel.get("checked")
    return isinstance(checked, (int, float)) and now - checked <= FRESH


def shared_root(path, roots):
    """The shared folder holding path, or None. Paths are compared as
    written and with links resolved, as the computer checks them too."""
    candidates = {os.path.normpath(path)}
    try:
        candidates.add(os.path.realpath(path))
    except OSError:
        pass
    for root in roots or []:
        if not isinstance(root, str) or not root:
            continue
        root = os.path.normpath(root)
        for candidate in candidates:
            if candidate == root or candidate.startswith(root.rstrip("/") + "/"):
                return root
    return None


def usable(path, status, channel, local_rg, now):
    """Whether the search tools can serve a search of path."""
    if not status or status.get("available") is not True:
        return False
    if shared_root(path, status.get("roots")):
        return channel_ok(channel, now)
    return local_rg


# --- what a call would search ---------------------------------------------

def absolute(path, cwd):
    path = os.path.expanduser(path)
    return os.path.normpath(path if os.path.isabs(path) else os.path.join(cwd, path))


def segments(command):
    """Splits a shell command into simple commands, each with whether it
    reads a pipe. None when it cannot be split safely."""
    lexer = shlex.shlex(command.replace("\n", " ; "), posix=True, punctuation_chars=True)
    lexer.whitespace_split = True
    try:
        tokens = list(lexer)
    except ValueError:
        return None
    out, words, piped, next_piped = [], [], False, False
    for token in tokens:
        if token in SEPARATORS or set(token) <= set("|&;()"):
            if words:
                out.append((words, piped))
            words, piped = [], False
            next_piped = token in ("|", "|&")
            continue
        if not words:
            piped, next_piped = next_piped, False
        words.append(token)
    if words:
        out.append((words, piped))
    return out


def strip_wrappers(words):
    """The command a simple command runs, past variable assignments, env
    and wrappers such as sudo or timeout."""
    i = 0
    while i < len(words):
        word = words[i]
        name = os.path.basename(word)
        if "=" in word and not word.startswith("-") and word.split("=", 1)[0].isidentifier():
            i += 1
        elif name == "env":
            i += 1
            while i < len(words) and (words[i].startswith("-") or ("=" in words[i] and words[i].split("=", 1)[0].isidentifier())):
                i += 1
        elif name in WRAPPERS:
            i += 1
            while i < len(words) and words[i].startswith("-"):
                i += 1
        elif name == "timeout":
            i += 1
            while i < len(words) and words[i].startswith("-"):
                i += 1
            i += 1  # the duration
        else:
            return words[i:]
    return []


def recursive_grep(args):
    for arg in args:
        if arg == "--":
            return False
        if arg in ("--recursive", "--dereference-recursive", "-r", "-R"):
            return True
        if arg.startswith("-") and not arg.startswith("--") and len(arg) > 1:
            letters = arg[1:]
            # Options taking a value end the group: -e, -f, -m, -A, -B, -C.
            for letter in letters:
                if letter in "rR":
                    return True
                if letter in "efmABCd":
                    break
    return False


def path_args(args, cwd):
    """Arguments that name an existing path."""
    found = []
    for arg in args:
        if arg.startswith("-") or not arg:
            continue
        candidate = absolute(arg, cwd)
        if os.path.exists(candidate):
            found.append(candidate)
    return found


def find_roots(args, cwd):
    roots = []
    for arg in args:
        if arg.startswith("-") or arg in ("(", "!", ")"):
            break
        roots.append(absolute(arg, cwd))
    return roots or [cwd]


def search_targets(words, piped, cwd):
    """The paths one simple command searches recursively, or None when it
    is not a recursive search."""
    words = strip_wrappers(words)
    if not words:
        return None
    name, args = os.path.basename(words[0]), words[1:]
    cwd = os.path.normpath(cwd)
    if name == "git":
        rest = list(args)
        directory = cwd
        while rest and rest[0].startswith("-"):
            option = rest.pop(0)
            if option == "-C" and rest:
                directory = absolute(rest.pop(0), directory)
            elif option in ("-c", "--git-dir", "--work-tree", "--namespace") and rest:
                rest.pop(0)
        if not rest or rest[0] != "grep":
            return None
        return path_args(rest[1:], directory) or [directory]
    if name == "find":
        return find_roots(args, cwd)
    if name in ("fd", "fdfind"):
        return path_args(args, cwd) or [cwd]
    if name in ("rg", "ag") or name in GREPS:
        if name in GREPS and not recursive_grep(args):
            return None
        paths = path_args(args, cwd)
        if piped and not paths:
            # Reading what the pipe gives it, not searching files.
            return None
        return paths or [cwd]
    return None


def targets(event):
    """Every path the call would search recursively; None when it searches
    nothing that way."""
    tool = event.get("tool_name")
    given = event.get("tool_input")
    tool_input = given if isinstance(given, dict) else {}
    cwd = event.get("cwd") if isinstance(event.get("cwd"), str) and event.get("cwd") else os.getcwd()
    if tool in ("Grep", "Glob"):
        path = tool_input.get("path")
        return [absolute(path, cwd) if isinstance(path, str) and path else os.path.normpath(cwd)]
    if tool != "Bash":
        return None
    command = tool_input.get("command")
    if not isinstance(command, str):
        return None
    parts = segments(command)
    if parts is None:
        return None
    found = []
    directory = cwd
    for words, piped in parts:
        stripped = strip_wrappers(words)
        if stripped and stripped[0] == "cd" and len(stripped) > 1:
            # cd a && rg x searches below a.
            directory = absolute(stripped[1], directory)
            continue
        hit = search_targets(words, piped, directory)
        if hit is not None:
            found += hit
    return found or None


def message(status):
    server = status.get("server") or "computer"
    tools = status.get("tools") if isinstance(status.get("tools"), dict) else {}
    name = lambda key, default: "mcp__%s__%s" % (server, tools.get(key) or default)
    return (
        "请改用搜索工具：按内容搜索用 %s，按文件名或路径找文件用 %s，查看或修改排除规则用 %s。"
        "它们直接在存放这些文件的电脑上搜索，比在这里递归搜索快得多，返回的路径可以直接打开。"
        "默认搜索所有文件（含隐藏文件），不读 .gitignore，只按排除规则跳过目录。"
        % (name("content", "search_files"), name("files", "find_files"), name("excludes", "search_excludes"))
    )


def decide(event, status, channel, local_rg, now):
    """The reason to refuse the call, or None to let it run."""
    paths = targets(event)
    if not paths or not status:
        return None
    for path in paths:
        if not usable(path, status, channel, local_rg, now):
            return None
    return message(status)


def main():
    try:
        event = json.load(sys.stdin)
        if not isinstance(event, dict):
            return
        reason = decide(event, load(SEARCH_STATUS), load(CHANNEL_STATUS), os.access(LOCAL_RG, os.X_OK), time.time())
    except Exception:  # noqa: BLE001 - never stand in the way
        return
    if reason:
        json.dump({"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": reason}}, sys.stdout)


if __name__ == "__main__":
    main()
