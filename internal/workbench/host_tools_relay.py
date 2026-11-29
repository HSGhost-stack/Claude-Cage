# Carries MCP messages between stdin/stdout and an HTTP MCP server, for
# clients that can only start a server as a local program.
# Usage: relay.py <endpoint.json>, a file holding {"url": ..., "headers": {...}}
# and optionally "status", the file where the latest check of the way to the
# server is recorded, and "search", the search role's state. While that
# check says the way is broken, a request is answered at once with which
# part is broken, instead of hanging.
#
# A project search of a folder of this environment itself, not one shared
# from the computer, is answered here with this environment's rg, with the
# same fixed arguments and results as on the computer: it never needs the
# way to the computer, so it works while that is broken.
import base64
import json
import os
import subprocess
import sys
import tempfile
import threading
import time
import unicodedata
import urllib.error
import urllib.request

# A check older than this is not trusted either way.
STATUS_FRESH = 90
# How often a request in flight looks for a newer check.
STATUS_POLL = 2

SEGMENTS = {1: "环境内的中继", 2: "端口转发", 3: "电脑上的工具服务", 4: "电脑上启动程序"}


def channel_problem(path, since=None):
    """The broken segment the status file records, or None. since, if set,
    ignores a check made before then."""
    if not path:
        return None
    try:
        with open(path, encoding="utf-8") as source:
            status = json.load(source)
    except (OSError, ValueError):
        return None
    if not isinstance(status, dict) or status.get("ok") is not False:
        return None
    checked = status.get("checked")
    if not isinstance(checked, (int, float)) or time.time() - checked > STATUS_FRESH:
        return None
    if since is not None and checked < since - 1:
        return None
    segment = status.get("segment")
    return segment if segment in SEGMENTS else None


def channel_message(segment):
    return "通道异常：第 %d 段（%s）不通，正在恢复，请稍后重试。" % (segment, SEGMENTS[segment])


def is_request(message):
    return isinstance(message, dict) and "id" in message and "method" in message


class Relay:
    def __init__(self, endpoint, output):
        self.url = endpoint["url"]
        self.headers = dict(endpoint.get("headers") or {})
        self.status = endpoint.get("status")
        self.search = endpoint.get("search")
        self.output = output
        self.lock = threading.Lock()
        self.session = None
        self.version = None
        # Requests already answered with an error; a late reply is dropped.
        self.answered = set()

    def write(self, message):
        with self.lock:
            if isinstance(message, dict) and "id" in message and "method" not in message:
                key = json.dumps(message["id"])
                if key in self.answered:
                    self.answered.discard(key)
                    return
            self.output.write(json.dumps(message, separators=(",", ":")) + "\n")
            self.output.flush()

    def answer_error(self, message, text):
        """Answers a request with an error once; returns whether it did."""
        with self.lock:
            key = json.dumps(message["id"])
            if key in self.answered:
                return False
            self.answered.add(key)
            reply = {"jsonrpc": "2.0", "id": message["id"], "error": {"code": -32000, "message": text}}
            self.output.write(json.dumps(reply, separators=(",", ":")) + "\n")
            self.output.flush()
            return True

    def watch(self, message, started, done):
        """Ends a request in flight once a newer check finds the way broken."""
        while not done.wait(STATUS_POLL):
            segment = channel_problem(self.status, since=started)
            if segment:
                self.answer_error(message, channel_message(segment))
                return

    def send(self, message):
        local = local_search(message, load_status(self.search))
        if local is not None:
            self.write({"jsonrpc": "2.0", "id": message["id"], "result": local})
            return
        done = None
        if is_request(message) and self.status:
            segment = channel_problem(self.status)
            if segment:
                self.answer_error(message, channel_message(segment))
                return
            done = threading.Event()
            threading.Thread(target=self.watch, args=(message, time.time(), done), daemon=True).start()
        try:
            self.forward(message)
        finally:
            if done is not None:
                done.set()

    def forward(self, message):
        headers = dict(self.headers)
        headers["Content-Type"] = "application/json"
        headers["Accept"] = "application/json, text/event-stream"
        if self.session:
            headers["Mcp-Session-Id"] = self.session
        if self.version:
            headers["MCP-Protocol-Version"] = self.version
        request = urllib.request.Request(self.url, json.dumps(message).encode(), headers, method="POST")
        try:
            # A tool call may run for a long time; the server ends it.
            with urllib.request.urlopen(request, timeout=None) as response:
                self.session = response.headers.get("Mcp-Session-Id") or self.session
                kind = (response.headers.get("Content-Type") or "").split(";")[0].strip()
                if kind == "text/event-stream":
                    for reply in events(response):
                        self.deliver(reply)
                elif kind == "application/json":
                    self.deliver(json.loads(response.read()))
        except (urllib.error.URLError, OSError, ValueError) as error:
            self.fail(message, error)

    def deliver(self, reply):
        result = reply.get("result") if isinstance(reply, dict) else None
        if isinstance(result, dict) and "protocolVersion" in result:
            self.version = result["protocolVersion"]
        self.write(reply)

    def fail(self, message, error):
        # Only a request has an id to answer; a failed notification is dropped.
        if is_request(message):
            reason = getattr(error, "reason", None) or error
            if isinstance(reason, ConnectionRefusedError):
                # Nothing holds the port: the forward is not there.
                self.answer_error(message, channel_message(2))
                return
            self.answer_error(message, "server unavailable: %s" % reason)


# --- project search of this environment's own folders --------------------
# Kept in step with internal/search on the computer: same rules, same
# arguments, same results.

LOCAL_RG = "/usr/bin/rg"
DEFAULT_RESULTS = 200
MAX_RESULTS = 2000
MAX_LINE = 500


def load_status(path):
    if not path:
        return None
    try:
        with open(path, encoding="utf-8") as source:
            status = json.load(source)
    except (OSError, ValueError):
        return None
    return status if isinstance(status, dict) else None


def shared_root(path, roots):
    candidates = {os.path.normpath(path)}
    try:
        candidates.add(os.path.realpath(path))
    except OSError:
        pass
    for root in roots or []:
        if isinstance(root, str) and root:
            root = os.path.normpath(root)
            for candidate in candidates:
                if candidate == root or candidate.startswith(root.rstrip("/") + "/"):
                    return root
    return None


def invisible(text):
    return any(unicodedata.category(c) in ("Cc", "Cf") for c in text)


def check_rule(rule):
    rule = rule.strip() if isinstance(rule, str) else ""
    if not rule:
        raise ValueError("an exclude rule is empty")
    if len(rule) > 200:
        raise ValueError("an exclude rule is longer than 200 characters")
    if invisible(rule):
        raise ValueError("an exclude rule contains control characters")
    if rule.startswith("!"):
        raise ValueError("exclude rule %r starts with !: rules can only leave files out, never add them back" % rule)
    if rule.startswith("#"):
        raise ValueError("exclude rule %r starts with #, which makes it a comment" % rule)
    if "\\" in rule:
        raise ValueError("exclude rule %r contains \\; write paths with /" % rule)
    if ".." in rule.split("/"):
        raise ValueError("exclude rule %r contains ..; rules apply inside the folder only" % rule)
    if rule.startswith("//") or (len(rule) >= 2 and rule[1] == ":"):
        raise ValueError("exclude rule %r is an absolute path" % rule)
    return rule


def check_rules(rules):
    if rules is None:
        return []
    if not isinstance(rules, list) or len(rules) > 50:
        raise ValueError("exclude must be a list of at most 50 rules")
    out = []
    for rule in rules:
        rule = check_rule(rule)
        if rule not in out:
            out.append(rule)
    return out


def check_globs(globs):
    if globs is None:
        return []
    if not isinstance(globs, list) or len(globs) > 20:
        raise ValueError("at most 20 globs")
    out = []
    for glob in globs:
        glob = glob.strip() if isinstance(glob, str) else ""
        if not glob:
            continue
        if len(glob) > 200 or invisible(glob):
            raise ValueError("glob is too long or contains control characters")
        if glob.startswith("!"):
            raise ValueError("a glob cannot start with !; use exclude for what to leave out")
        if "\\" in glob or ".." in glob.split("/"):
            raise ValueError("write globs with / and without \\ or ..")
        out.append(glob)
    return out


def limit(value):
    if not isinstance(value, int) or value <= 0:
        return DEFAULT_RESULTS
    return min(value, MAX_RESULTS)


def relative_glob(glob, anchored):
    glob = glob[2:] if glob.startswith("./") else glob
    if not anchored and "/" not in glob.rstrip("/"):
        return glob
    return "/" + glob.lstrip("/")


def run_rg(args, cwd, read):
    handle, ignore = tempfile.mkstemp(prefix="search-exclude-", suffix=".txt")
    try:
        with os.fdopen(handle, "w", encoding="utf-8") as output:
            output.write("\n".join(args.pop("rules")) + "\n")
        argv = [LOCAL_RG, "--no-config", "--no-ignore", "--hidden", "--color", "never", "--ignore-file", ignore] + args["argv"]
        env = {k: v for k, v in os.environ.items() if k.upper() != "RIPGREP_CONFIG_PATH"}
        process = subprocess.Popen(argv, cwd=cwd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=env)
        try:
            result, truncated = read(process.stdout)
        finally:
            if process.poll() is None:
                process.kill()
            process.stdout.close()
            error = process.stderr.read().decode("utf-8", "replace")
            process.stderr.close()
            code = process.wait()
        if not truncated and code not in (0, 1):
            raise ValueError("\n".join(error.strip().splitlines()[:3]) or "the search failed")
        return result, truncated
    finally:
        os.unlink(ignore)


def nul_list(stream, count):
    out, data = [], b""
    for chunk in iter(lambda: stream.read(65536), b""):
        data += chunk
        *entries, data = data.split(b"\0")
        for entry in entries:
            if entry:
                if len(out) >= count:
                    return out, True
                out.append(entry.decode("utf-8", "replace"))
    if data and len(out) < count:
        out.append(data.decode("utf-8", "replace"))
    return out, False


def text_of(value):
    if not isinstance(value, dict):
        return ""
    if isinstance(value.get("text"), str):
        return value["text"]
    try:
        return base64.b64decode(value.get("bytes") or "").decode("utf-8", "replace")
    except ValueError:
        return ""


def clip(text):
    text = text.rstrip("\r\n")
    return text if len(text) <= MAX_LINE else text[:MAX_LINE] + " [... line truncated ...]"


def under(cwd, printed):
    printed = printed[2:] if printed.startswith("./") else printed
    return os.path.normpath(os.path.join(cwd, printed))


def search_here(name, arguments, roots, common):
    """Runs one search tool call on a folder of this environment."""
    path = arguments.get("path")
    if not os.access(LOCAL_RG, os.X_OK):
        raise ValueError("no search program is installed here; search this folder with your own tools")
    if not os.path.exists(path):
        raise ValueError("the path does not exist: %s" % path)
    if name == "search_excludes":
        raise ValueError("exclude rules are kept only for shared project folders; for other folders pass exclude with each call")
    rules = list(common or []) + [r for r in check_rules(arguments.get("exclude")) if r not in (common or [])]
    cwd, target = path, "."
    if not os.path.isdir(path):
        cwd, target = os.path.dirname(path), os.path.basename(path)
    count = limit(arguments.get("max_results"))
    if name == "find_files":
        pattern = arguments.get("pattern")
        if not isinstance(pattern, str) or not pattern.strip():
            raise ValueError("pattern is empty")
        globs = check_globs([pattern])
        argv = ["--files", "--null", "--glob", relative_glob(globs[0], True), "--", target]
        files, truncated = run_rg({"argv": argv, "rules": rules}, cwd, lambda s: nul_list(s, count))
        result = {"files": sorted(under(cwd, f) for f in files)}
        if truncated:
            result["truncated"] = True
        return result
    pattern = arguments.get("pattern")
    if not isinstance(pattern, str) or not pattern.strip() or len(pattern) > 1000 or "\0" in pattern:
        raise ValueError("pattern is empty, too long or contains a NUL character")
    output = arguments.get("output") or "matches"
    if output not in ("matches", "files", "count"):
        raise ValueError("output must be matches, files or count")
    context = arguments.get("context") or 0
    if not isinstance(context, int) or not 0 <= context <= 10:
        raise ValueError("context must be between 0 and 10")
    argv = {"files": ["--files-with-matches", "--null"], "count": ["--count-matches", "--null"]}.get(output, ["--json"])
    if output == "matches" and context:
        argv += ["--context", str(context)]
    if arguments.get("ignore_case"):
        argv.append("--ignore-case")
    if arguments.get("fixed_strings"):
        argv.append("--fixed-strings")
    for glob in check_globs(arguments.get("glob")):
        argv += ["--glob", relative_glob(glob, False)]
    argv += ["--regexp", pattern, "--", target]
    result = {}
    if output == "files":
        files, truncated = run_rg({"argv": argv, "rules": rules}, cwd, lambda s: nul_list(s, count))
        result["files"] = sorted(under(cwd, f) for f in files)
    elif output == "count":
        def counts(stream):
            out = []
            for raw in stream:
                path, _, number = raw.rstrip(b"\n").partition(b"\0")
                if not number:
                    continue
                if len(out) >= count:
                    return out, True
                out.append({"path": under(cwd, path.decode("utf-8", "replace")), "count": int(number.lstrip(b":") or 0)})
            return out, False
        found, truncated = run_rg({"argv": argv, "rules": rules}, cwd, counts)
        result["counts"] = sorted(found, key=lambda c: c["path"])
    else:
        def matches(stream):
            out, seen = [], 0
            for raw in stream:
                try:
                    event = json.loads(raw)
                except ValueError:
                    continue
                kind = event.get("type")
                if kind not in ("match", "context"):
                    continue
                if kind == "match":
                    if seen >= count:
                        return out, True
                    seen += 1
                data = event.get("data") or {}
                line = {"path": under(cwd, text_of(data.get("path"))), "line": data.get("line_number") or 0, "text": clip(text_of(data.get("lines")))}
                if kind == "context":
                    line["context"] = True
                out.append(line)
            return out, False
        found, truncated = run_rg({"argv": argv, "rules": rules}, cwd, matches)
        found.sort(key=lambda l: (l["path"], l["line"]))
        result["matches"] = found
    if truncated:
        result["truncated"] = True
        result["message"] = "more results were found than max_results; narrow the search or raise max_results"
    return result


def local_search(message, status):
    """The answer to a search tool call on a folder of this environment, or
    None when the call is for the computer (or not a search)."""
    if not is_request(message) or message.get("method") != "tools/call" or not status or status.get("available") is not True:
        return None
    params = message.get("params") if isinstance(message.get("params"), dict) else {}
    tools = status.get("tools") if isinstance(status.get("tools"), dict) else {}
    names = {tools.get("content"): "search_files", tools.get("files"): "find_files", tools.get("excludes"): "search_excludes"}
    name = names.get(params.get("name"))
    arguments = params.get("arguments") if isinstance(params.get("arguments"), dict) else {}
    path = arguments.get("path")
    if not name or not isinstance(path, str) or not os.path.isabs(path) or shared_root(path, status.get("roots")):
        # The current project, a shared folder, or a relative path: the
        # computer answers.
        return None
    try:
        result = search_here(name, dict(arguments, path=os.path.normpath(path)), status.get("roots"), status.get("common"))
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        return {"content": [{"type": "text", "text": str(error)}], "isError": True}
    return {"content": [{"type": "text", "text": json.dumps(result, ensure_ascii=False)}], "structuredContent": result}


def events(response):
    """Yields the JSON message of each server-sent event."""
    data = []
    for raw in response:
        line = raw.decode("utf-8").rstrip("\r\n")
        if line.startswith("data:"):
            data.append(line[5:].lstrip(" "))
        elif line == "" and data:
            text, data = "\n".join(data), []
            if text:
                yield json.loads(text)
    if data and "".join(data):
        yield json.loads("\n".join(data))


def serve(endpoint, lines, output):
    relay = Relay(endpoint, output)
    workers = []
    for line in lines:
        line = line.strip()
        if not line:
            continue
        try:
            message = json.loads(line)
        except ValueError:
            continue
        if isinstance(message, dict) and message.get("method") == "initialize":
            # Later messages need the session this one opens.
            relay.send(message)
            continue
        worker = threading.Thread(target=relay.send, args=(message,), daemon=True)
        worker.start()
        workers.append(worker)
    for worker in workers:
        worker.join()


if __name__ == "__main__":
    with open(sys.argv[1], encoding="utf-8") as source:
        serve(json.load(source), sys.stdin, sys.stdout)
