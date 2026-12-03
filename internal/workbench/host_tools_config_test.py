"""Temporary fixtures only; never inspect the actual user's home."""
import importlib.util
import json
import os
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("host_tools_config", Path(__file__).with_name("host_tools_config.py"))
config = importlib.util.module_from_spec(spec)
spec.loader.exec_module(config)

ENTRY = {"type": "http", "url": "http://127.0.0.1:18962/", "headers": {"Authorization": "Bearer t"}}


def ours(current):
    return isinstance(current, dict) and current.get("url") == ENTRY["url"]


# The program runs in the Linux environment. Windows has no POSIX mode
# bits (chmod there only sets read-only), and the program tells its own
# per-project entries apart by their POSIX relay paths.
POSIX = os.name != "nt"


class HostToolsConfigTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.home = Path(temporary.name)

    def assertMode(self, path, mode):
        if POSIX:
            self.assertEqual(path.stat().st_mode & 0o777, mode)

    def test_every_profile_is_found(self):
        account = self.home / ".local/share/workbench/claude-accounts/work/config"
        account.mkdir(parents=True)
        desktop_code = self.home / ".local/share/desktop-profiles/0123456789abcdef01234567/code"
        desktop_code.mkdir(parents=True)
        self.assertEqual(
            config.profile_files(self.home),
            [self.home / ".claude.json", account / ".claude.json", desktop_code / ".claude.json"],
        )

    def test_entry_is_added_beside_existing_settings(self):
        path = self.home / ".claude.json"
        path.write_text(json.dumps({"theme": "dark", "mcpServers": {"other": {"command": "x"}}}))
        path.chmod(0o640)
        self.assertTrue(config.add_server(path, "computer", ENTRY, ours))
        data = json.loads(path.read_text())
        self.assertEqual(data["theme"], "dark")
        self.assertEqual(data["mcpServers"], {"other": {"command": "x"}, "computer": ENTRY})
        self.assertMode(path, 0o640)

    def test_missing_file_is_created_private(self):
        path = self.home / ".claude.json"
        self.assertTrue(config.add_server(path, "computer", ENTRY, ours))
        self.assertEqual(json.loads(path.read_text()), {"mcpServers": {"computer": ENTRY}})
        self.assertMode(path, 0o600)

    def test_unchanged_entry_is_not_rewritten(self):
        path = self.home / ".claude.json"
        config.add_server(path, "computer", ENTRY, ours)
        before = path.stat().st_ino
        self.assertFalse(config.add_server(path, "computer", ENTRY, ours))
        self.assertEqual(path.stat().st_ino, before)

    def test_new_token_replaces_the_old_entry(self):
        path = self.home / ".claude.json"
        config.add_server(path, "computer", ENTRY, ours)
        newer = dict(ENTRY, headers={"Authorization": "Bearer u"})
        self.assertTrue(config.add_server(path, "computer", newer, ours))
        self.assertEqual(json.loads(path.read_text())["mcpServers"]["computer"], newer)

    def test_the_users_own_server_of_that_name_is_kept(self):
        path = self.home / ".claude.json"
        own = {"type": "http", "url": "https://example.com/mcp"}
        path.write_text(json.dumps({"mcpServers": {"computer": own}}))
        self.assertFalse(config.add_server(path, "computer", ENTRY, ours))
        self.assertEqual(json.loads(path.read_text())["mcpServers"]["computer"], own)

    def test_unreadable_file_is_left_alone(self):
        path = self.home / ".claude.json"
        path.write_text("{not json")
        self.assertFalse(config.add_server(path, "computer", ENTRY, ours))
        self.assertEqual(path.read_text(), "{not json")
        self.assertEqual([p.name for p in self.home.iterdir()], [".claude.json"])

    def test_desktop_app_gets_a_relay_and_keeps_its_preferences(self):
        desktop = self.home / ".config/Claude"
        desktop.mkdir(parents=True)
        (desktop / "claude_desktop_config.json").write_text(json.dumps({"preferences": {"sidebarMode": "x"}}))
        config.configure(self.home, "computer", ENTRY, "# relay\n")
        config.configure(self.home, "computer", ENTRY, "# relay\n")
        program = self.home / ".local/share/mcp-relay/relay.py"
        endpoint = self.home / ".config/mcp-relay/computer.json"
        self.assertEqual(program.read_text(), "# relay\n")
        self.assertEqual(json.loads(endpoint.read_text()), {"url": ENTRY["url"], "headers": ENTRY["headers"],
                                                           "status": str(self.home / ".local/share/mcp-relay/computer.status.json")})
        self.assertMode(endpoint, 0o600)
        data = json.loads((desktop / "claude_desktop_config.json").read_text())
        self.assertEqual(data["preferences"], {"sidebarMode": "x"})
        self.assertEqual(data["mcpServers"]["computer"], {"command": "/usr/bin/python3", "args": [str(program), str(endpoint)]})
        self.assertNotIn("Bearer", (desktop / "claude_desktop_config.json").read_text())

    def test_without_the_desktop_app_nothing_is_installed_for_it(self):
        # Claude Code also starts the relay, so the relay is installed; the
        # desktop app's configuration is not made.
        config.configure(self.home, "computer", ENTRY, "# relay\n")
        self.assertFalse((self.home / ".config/Claude").exists())
        self.assertIn("computer", json.loads((self.home / ".claude.json").read_text())["mcpServers"])

    def test_removal_takes_back_only_what_was_added(self):
        desktop = self.home / ".config/Claude"
        desktop.mkdir(parents=True)
        (desktop / "claude_desktop_config.json").write_text(json.dumps({"preferences": {"a": 1}}))
        code = self.home / ".claude.json"
        code.write_text(json.dumps({"theme": "dark", "mcpServers": {"other": {"command": "x"}}}))
        config.configure(self.home, "computer", ENTRY, "# relay\n")
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads(code.read_text()), {"theme": "dark", "mcpServers": {"other": {"command": "x"}}})
        self.assertEqual(json.loads((desktop / "claude_desktop_config.json").read_text()), {"preferences": {"a": 1}})
        self.assertFalse((self.home / ".config/mcp-relay").exists())
        self.assertFalse((self.home / ".local/share/mcp-relay").exists())

    def test_removal_keeps_the_users_own_server_of_that_name(self):
        code = self.home / ".claude.json"
        own = {"type": "http", "url": "https://example.com/mcp"}
        code.write_text(json.dumps({"mcpServers": {"computer": own}}))
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads(code.read_text())["mcpServers"]["computer"], own)

    def test_numbered_desktop_profiles_are_configured_and_cleaned(self):
        default_desktop = self.home / ".config/Claude"
        default_desktop.mkdir(parents=True)
        first = self.home / ".local/share/desktop-profiles/0123456789abcdef01234567/data"
        second = self.home / ".local/share/desktop-profiles/fedcba9876543210fedcba98/data"
        first_code = first.parent / "code"
        first.mkdir(parents=True)
        second.mkdir(parents=True)
        first_code.mkdir(parents=True)
        (first / "claude_desktop_config.json").write_text(json.dumps({"preferences": {"sidebarMode": "chat"}}))
        own_desktop = {"command": "/usr/local/bin/custom"}
        (second / "claude_desktop_config.json").write_text(json.dumps({"mcpServers": {"computer": own_desktop}}))

        config.configure(self.home, "computer", ENTRY, "# relay\n")
        program = self.home / ".local/share/mcp-relay/relay.py"
        endpoint = self.home / ".config/mcp-relay/computer.json"
        expected_relay = {"command": "/usr/bin/python3", "args": [str(program), str(endpoint)]}
        self.assertEqual(json.loads((default_desktop / "claude_desktop_config.json").read_text())["mcpServers"]["computer"], expected_relay)
        first_data = json.loads((first / "claude_desktop_config.json").read_text())
        self.assertEqual(first_data["preferences"], {"sidebarMode": "chat"})
        self.assertEqual(first_data["mcpServers"]["computer"], expected_relay)
        self.assertEqual(json.loads((second / "claude_desktop_config.json").read_text())["mcpServers"]["computer"], own_desktop)
        self.assertEqual(json.loads((first_code / ".claude.json").read_text())["mcpServers"]["computer"], dict(expected_relay, type="stdio"))

        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads((first / "claude_desktop_config.json").read_text()), {"preferences": {"sidebarMode": "chat"}})
        self.assertEqual(json.loads((second / "claude_desktop_config.json").read_text())["mcpServers"]["computer"], own_desktop)
        self.assertEqual(json.loads((first_code / ".claude.json").read_text()), {})
        self.assertFalse((self.home / ".config/mcp-relay").exists())
        self.assertFalse((self.home / ".local/share/mcp-relay").exists())

    def test_numbered_desktop_alone_installs_relay(self):
        numbered = self.home / ".local/share/desktop-profiles/0123456789abcdef01234567/data"
        numbered.mkdir(parents=True)
        config.configure(self.home, "computer", ENTRY, "# relay\n")
        program = self.home / ".local/share/mcp-relay/relay.py"
        endpoint = self.home / ".config/mcp-relay/computer.json"
        self.assertTrue(program.is_file())
        self.assertTrue(endpoint.is_file())
        self.assertEqual(
            json.loads((numbered / "claude_desktop_config.json").read_text())["mcpServers"]["computer"],
            {"command": "/usr/bin/python3", "args": [str(program), str(endpoint)]},
        )
        self.assertFalse((self.home / ".config/Claude").exists())

    # --- forwarded plugins at the local scope --------------------------------

    def proxies(self, *projects):
        return [{"name": "local-tool", "key": "k%d" % i, "project": project,
                 "url": "http://127.0.0.1:18962/proxy/local-tool/k%d" % i} for i, project in enumerate(projects)]

    def proxy_relay(self, key):
        return {"type": "stdio", "command": "/usr/bin/python3",
                "args": [str(self.home / ".local/share/mcp-relay/relay.py"), str(self.home / (".config/mcp-relay/proxy.local-tool.%s.json" % key))]}

    def test_forwarded_plugin_goes_to_each_projects_local_scope(self):
        code = self.home / ".claude.json"
        account = self.home / ".local/share/cage/claude-accounts/work/config"
        account.mkdir(parents=True)
        project_server = {"type": "http", "url": "http://127.0.0.1:18080/mcp"}
        code.write_text(json.dumps({"theme": "dark", "projects": {
            "/e/Project/Main": {"allowedTools": ["x"], "enabledMcpjsonServers": ["local-tool"]},
            "/e/Project/Other": {"mcpServers": {"mine": {"command": "y"}}}}}))
        config.configure(self.home, "computer", ENTRY, "# relay\n", proxies=self.proxies("/e/Project/Main", "/e/Project/Clone"))
        data = json.loads(code.read_text())
        self.assertEqual(data["theme"], "dark")
        main, clone = data["projects"]["/e/Project/Main"], data["projects"]["/e/Project/Clone"]
        self.assertEqual(main["allowedTools"], ["x"])
        self.assertEqual(main["mcpServers"], {"local-tool": self.proxy_relay("k0")})
        self.assertEqual(clone, {"mcpServers": {"local-tool": self.proxy_relay("k1")}})
        self.assertEqual(data["projects"]["/e/Project/Other"], {"mcpServers": {"mine": {"command": "y"}}})
        self.assertEqual(data["mcpServers"]["computer"]["args"][1], str(self.home / ".config/mcp-relay/computer.json"))
        # Every profile is given the same entries.
        self.assertEqual(json.loads((account / ".claude.json").read_text())["projects"]["/e/Project/Clone"]["mcpServers"]["local-tool"], self.proxy_relay("k1"))
        endpoint = json.loads((self.home / ".config/mcp-relay/proxy.local-tool.k1.json").read_text())
        self.assertEqual(endpoint, {"url": "http://127.0.0.1:18962/proxy/local-tool/k1", "headers": ENTRY["headers"],
                                    "status": str(self.home / ".local/share/mcp-relay/computer.status.json")})
        self.assertNotIn("search", endpoint)
        # The project's own .mcp.json server is not ours and is never written.
        self.assertNotIn(project_server, [s for p in data["projects"].values() for s in p.get("mcpServers", {}).values()])

    @unittest.skipUnless(POSIX, "the program recognizes its relay entries by POSIX paths")
    def test_forwarded_plugin_no_longer_wanted_is_taken_back(self):
        code = self.home / ".claude.json"
        code.write_text(json.dumps({"projects": {"/e/Project/Main": {"allowedTools": []}}}))
        config.configure(self.home, "computer", ENTRY, "# relay\n", proxies=self.proxies("/e/Project/Main", "/e/Project/Clone"))
        config.configure(self.home, "computer", ENTRY, "# relay\n", proxies=self.proxies("/e/Project/Main"))
        data = json.loads(code.read_text())
        self.assertNotIn("/e/Project/Clone", data["projects"])
        self.assertFalse((self.home / ".config/mcp-relay/proxy.local-tool.k1.json").exists())
        self.assertTrue((self.home / ".config/mcp-relay/proxy.local-tool.k0.json").exists())
        # Without PROXIES nothing about them changes.
        config.configure(self.home, "computer", ENTRY, "# relay\n")
        self.assertIn("local-tool", json.loads(code.read_text())["projects"]["/e/Project/Main"]["mcpServers"])
        # Turning the tools off removes every one and keeps the rest.
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads(code.read_text()), {"projects": {"/e/Project/Main": {"allowedTools": []}}})
        self.assertFalse((self.home / ".config/mcp-relay").exists())

    def test_users_own_local_server_of_that_name_is_kept(self):
        code = self.home / ".claude.json"
        own = {"type": "http", "url": "http://127.0.0.1:9000/mcp"}
        code.write_text(json.dumps({"projects": {"/e/Project/Main": {"mcpServers": {"local-tool": own}}}}))
        config.configure(self.home, "computer", ENTRY, "# relay\n", proxies=self.proxies("/e/Project/Main"))
        self.assertEqual(json.loads(code.read_text())["projects"]["/e/Project/Main"]["mcpServers"]["local-tool"], own)
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads(code.read_text())["projects"]["/e/Project/Main"]["mcpServers"]["local-tool"], own)

    def test_desktop_chat_app_gets_no_per_project_servers(self):
        desktop = self.home / ".config/Claude"
        desktop.mkdir(parents=True)
        config.configure(self.home, "computer", ENTRY, "# relay\n", proxies=self.proxies("/e/Project/Main"))
        self.assertNotIn("projects", json.loads((desktop / "claude_desktop_config.json").read_text()))


if __name__ == "__main__":
    unittest.main()
