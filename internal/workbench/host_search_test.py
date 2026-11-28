"""Tests for the search role's parts that run in the environment: the
routing hook, the Claude Code adapter and the relay's own search.
Temporary fixtures only; never the actual user's home or /etc."""
import importlib.util
import io
import json
import os
import shutil
import tempfile
import time
import unittest
from pathlib import Path
from unittest import mock

HERE = Path(__file__).parent


def load(name, file):
    spec = importlib.util.spec_from_file_location(name, HERE / file)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


route = load("host_search_route", "host_search_route.py")
config = load("host_tools_config", "host_tools_config.py")
relay = load("host_tools_relay", "host_tools_relay.py")

RG = shutil.which("rg")


class Fixture(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.dir = Path(temporary.name).resolve()
        self.shared = self.dir / "e/Project/Game"
        self.local = self.dir / "home/me/notes"
        (self.shared / "Assets").mkdir(parents=True)
        self.local.mkdir(parents=True)
        self.status = {
            "version": 1,
            "available": True,
            "server": "computer",
            "tools": {"content": "search_files", "files": "find_files", "excludes": "search_excludes"},
            "roots": [str(self.shared)],
            "common": [".git/", ".svn/", "node_modules/", "Library/", "Temp/", "obj/", "bin/"],
        }
        self.now = time.time()
        self.healthy = {"ok": True, "segment": 0, "checked": int(self.now)}

    def decide(self, tool, tool_input, cwd=None, status=None, channel=None, local_rg=True):
        event = {"tool_name": tool, "tool_input": tool_input, "cwd": str(cwd or self.shared)}
        return route.decide(event, self.status if status is None else status, self.healthy if channel is None else channel, local_rg, self.now)


class RouteTests(Fixture):
    def test_client_search_tools_are_refused_with_the_tool_names(self):
        reason = self.decide("Grep", {"pattern": "Player"})
        self.assertIsNotNone(reason)
        self.assertIn("mcp__computer__search_files", reason)
        self.assertIn("mcp__computer__find_files", reason)
        for word in ("cage", "guest", " vm", "虚拟机", "客机"):
            self.assertNotIn(word, reason.lower())
        self.assertIsNotNone(self.decide("Glob", {"pattern": "**/*.cs", "path": str(self.shared / "Assets")}))

    def test_recursive_shell_searches_are_refused(self):
        for command in (
            "grep -rn Player .",
            "grep -R Player Assets",
            "grep --recursive x",
            "rg Player",
            "rg --files Assets",
            "find . -name '*.cs'",
            "fd Player",
            "fdfind Player",
            "ag Player",
            "git grep Player",
            "git -C Assets grep Player",
            "cd Assets && rg Player",
            "FOO=1 sudo -E env A=b timeout 30 rg x",
            "echo start; find Assets -type f | head",
        ):
            with self.subTest(command=command):
                self.assertIsNotNone(self.decide("Bash", {"command": command}))

    def test_other_shell_commands_run(self):
        for command in (
            "grep Player file.txt",
            "grep -n Player Assets/a.cs",
            "git status | grep modified",
            "ls -la | rg cs",
            "cat a | ag x",
            "echo 'rg x'",
            "svn update",
            "unbalanced 'quote",
        ):
            with self.subTest(command=command):
                self.assertIsNone(self.decide("Bash", {"command": command}))
        self.assertIsNone(self.decide("Read", {"file_path": str(self.shared / "a")}))

    def test_shared_paths_fall_back_when_the_way_is_broken(self):
        down = {"ok": False, "segment": 2, "checked": int(self.now)}
        stale = {"ok": True, "segment": 0, "checked": int(self.now) - 600}
        for channel in (down, stale, {}):
            with self.subTest(channel=channel):
                self.assertIsNone(self.decide("Grep", {"pattern": "x"}, channel=channel))
        # The environment's own folders do not need the way to the computer.
        self.assertIsNotNone(self.decide("Grep", {"pattern": "x", "path": str(self.local)}, channel=down))

    def test_everything_falls_back_when_the_role_is_unavailable(self):
        off = dict(self.status, available=False, reason="off")
        self.assertIsNone(self.decide("Grep", {"pattern": "x"}, status=off))
        self.assertIsNone(self.decide("Grep", {"pattern": "x", "path": str(self.local)}, status=off))
        self.assertIsNone(route.decide({"tool_name": "Grep", "tool_input": {}, "cwd": str(self.shared)}, None, self.healthy, True, self.now))

    def test_local_paths_fall_back_without_local_rg(self):
        self.assertIsNone(self.decide("Grep", {"pattern": "x", "path": str(self.local)}, local_rg=False))
        # A shared path does not need it.
        self.assertIsNotNone(self.decide("Grep", {"pattern": "x"}, local_rg=False))

    # The hook reads Bash command lines and paths in the Linux environment:
    # POSIX quoting would take the backslashes out of a Windows path.
    @unittest.skipIf(os.name == "nt", "the routing hook parses POSIX shell paths in the Linux environment")
    def test_one_unusable_path_lets_the_whole_call_run(self):
        command = "rg x %s %s" % (self.shared / "Assets", self.local)
        self.assertIsNotNone(self.decide("Bash", {"command": command}))
        self.assertIsNone(self.decide("Bash", {"command": command}, local_rg=False))

    def test_main_never_fails(self):
        for stdin in ("", "not json", "[]", json.dumps({"tool_name": "Bash", "tool_input": {"command": 5}})):
            with mock.patch("sys.stdin", io.StringIO(stdin)), mock.patch("sys.stdout", io.StringIO()) as out:
                route.main()
                self.assertEqual(out.getvalue(), "")

    def test_main_prints_a_deny(self):
        state = self.dir / "state"
        state.mkdir()
        (state / "search.status.json").write_text(json.dumps(self.status))
        (state / "computer.status.json").write_text(json.dumps(self.healthy))
        event = json.dumps({"tool_name": "Grep", "tool_input": {"pattern": "x"}, "cwd": str(self.shared)})
        with mock.patch.object(route, "SEARCH_STATUS", state / "search.status.json"), mock.patch.object(route, "CHANNEL_STATUS", state / "computer.status.json"), \
                mock.patch("sys.stdin", io.StringIO(event)), mock.patch("sys.stdout", io.StringIO()) as out:
            route.main()
        decision = json.loads(out.getvalue())["hookSpecificOutput"]
        self.assertEqual(decision["permissionDecision"], "deny")
        self.assertEqual(decision["hookEventName"], "PreToolUse")


class AdapterTests(Fixture):
    ENTRY = {"type": "http", "url": "http://127.0.0.1:18962/", "headers": {"Authorization": "Bearer t"}}

    def test_claude_code_adapter_registers_and_routes(self):
        home = self.dir / "home/me"
        managed = self.dir / "managed"
        config.configure(home, "computer", self.ENTRY, "relay", json.dumps(self.status), "hook source", str(managed))
        settings = json.loads((managed / config.ROUTE_SETTINGS).read_text())
        hook = settings["hooks"]["PreToolUse"][0]
        self.assertEqual(hook["matcher"], "Grep|Glob|Bash")
        self.assertIn(str(home / ".local/share/mcp-relay/search_route.py"), hook["hooks"][0]["command"])
        self.assertEqual((home / ".local/share/mcp-relay/search_route.py").read_text(), "hook source")
        self.assertEqual(json.loads((home / ".local/share/mcp-relay/search.status.json").read_text())["roots"], [str(self.shared)])
        endpoint = json.loads((home / ".config/mcp-relay/computer.json").read_text())
        self.assertTrue(endpoint["search"].endswith("search.status.json"))
        self.assertIn("computer", json.loads((home / ".claude.json").read_text())["mcpServers"])
        config.unconfigure(home, "computer", self.ENTRY, str(managed))
        self.assertFalse((managed / config.ROUTE_SETTINGS).exists())
        self.assertFalse((home / ".local/share/mcp-relay/search.status.json").exists())
        self.assertFalse((home / ".local/share/mcp-relay/search_route.py").exists())

    def test_system_folder_needs_the_real_home(self):
        # A stand-in home never reaches the system folder, or sudo.
        with mock.patch.object(config.subprocess, "run") as run:
            self.assertFalse(config.install_file("/etc/claude-code/managed-settings.d", "x.json", "{}", self.dir))
            config.uninstall_file("/etc/claude-code/managed-settings.d", "managed-settings.json", self.dir)
            run.assert_not_called()

    def test_every_adapter_has_both_duties(self):
        for adapter in config.ADAPTERS:
            self.assertTrue(adapter.name)
            self.assertTrue(callable(adapter.register) and callable(adapter.route))


@unittest.skipUnless(RG, "rg unavailable")
class RelaySearchTests(Fixture):
    def setUp(self):
        super().setUp()
        (self.local / "a.txt").write_text("needle one\n")
        (self.local / ".hidden.txt").write_text("needle hidden\n")
        (self.local / "node_modules").mkdir()
        (self.local / "node_modules/x.txt").write_text("needle module\n")
        (self.local / "skip.log").write_text("needle log\n")
        (self.local / ".gitignore").write_text("a.txt\n")
        patcher = mock.patch.object(relay, "LOCAL_RG", RG)
        patcher.start()
        self.addCleanup(patcher.stop)

    def call(self, name, **arguments):
        message = {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": name, "arguments": arguments}}
        return relay.local_search(message, self.status)

    def test_local_folder_is_searched_here(self):
        result = self.call("search_files", pattern="needle", path=str(self.local), output="files", exclude=["*.log"])
        files = sorted(Path(f).name for f in result["structuredContent"]["files"])
        self.assertEqual(files, [".hidden.txt", "a.txt"])
        found = self.call("find_files", pattern="*.txt", path=str(self.local))["structuredContent"]["files"]
        self.assertEqual(sorted(Path(f).name for f in found), [".hidden.txt", "a.txt"])
        lines = self.call("search_files", pattern="one", path=str(self.local))["structuredContent"]["matches"]
        self.assertEqual([(Path(l["path"]).name, l["line"], l["text"]) for l in lines], [("a.txt", 1, "needle one")])

    def test_shared_and_relative_paths_go_to_the_computer(self):
        self.assertIsNone(self.call("search_files", pattern="x", path=str(self.shared / "Assets")))
        self.assertIsNone(self.call("search_files", pattern="x"))
        self.assertIsNone(self.call("search_files", pattern="x", path="relative"))
        self.assertIsNone(relay.local_search({"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "run_command"}}, self.status))
        self.assertIsNone(self.call("search_files", pattern="x", path=str(self.local)) if False else relay.local_search(
            {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "search_files", "arguments": {"path": str(self.local)}}},
            dict(self.status, available=False)))

    def test_rules_only_narrow_here_too(self):
        refused = self.call("search_files", pattern="needle", path=str(self.local), exclude=["!node_modules/"])
        self.assertTrue(refused["isError"])
        refused = self.call("search_excludes", action="add", path=str(self.local), rules=["Logs/"])
        self.assertTrue(refused["isError"])

    def test_missing_rg_is_an_error(self):
        with mock.patch.object(relay, "LOCAL_RG", str(self.dir / "nothing")):
            self.assertTrue(self.call("search_files", pattern="x", path=str(self.local))["isError"])


if __name__ == "__main__":
    unittest.main()
