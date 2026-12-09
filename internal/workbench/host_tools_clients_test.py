"""Clients account plugins declare. Temporary homes only; never the user's."""
import importlib.util
import json
import os
from pathlib import Path
import tempfile
import time
import tomllib
import unittest

spec = importlib.util.spec_from_file_location("host_tools_config", Path(__file__).with_name("host_tools_config.py"))
config = importlib.util.module_from_spec(spec)
spec.loader.exec_module(config)

ENTRY = {"type": "http", "url": "http://127.0.0.1:18962/", "headers": {"Authorization": "Bearer t"}}
A, B = "a" * 24, "b" * 24

# An accounts plugin's applications get every home ("always").
JSON_CLIENT = {
    "app": "example",
    "always": True,
    "mcpConfig": {"format": "json", "file": "~/.example/mcp_config.json", "key": ["mcpServers"]},
    "route": {"instructions": "~/.example/RULES.md", "disableTools": {"format": "json", "file": "~/.example/settings.json", "key": ["tools", "grep"], "value": False}},
}
TOML_CLIENT = {
    "app": "excli",
    "always": True,
    "mcpConfig": {"format": "toml", "file": "~/.excli/config.toml", "table": "mcp_servers"},
    "route": {"instructions": "~/.excli/AGENTS.md", "disableTools": {"format": "toml", "file": "~/.excli/config.toml", "key": ["tools", "web_search"], "value": False}},
}


class DeclaredClientTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.home = Path(temporary.name).resolve()

    def account(self, app, account):
        home = self.home / ".local/share/workbench/apps" / app / "accounts" / account / "home"
        home.mkdir(parents=True)
        return home

    def configure(self, clients):
        config.configure(self.home, "computer", ENTRY, "# relay\n", search='{"available": true}', route="# route\n", proxies=None, clients=clients)

    def relay_args(self):
        return config.relay_entry(self.home, "computer")["args"]

    def test_json_client_in_every_home(self):
        a, b = self.account("example", A), self.account("example", B)
        (self.home / ".example").mkdir()
        (self.home / ".example/mcp_config.json").write_text(json.dumps({"mcpServers": {"mine": {"command": "x"}}, "theme": "dark"}))
        (self.home / ".example/settings.json").write_text(json.dumps({"tools": {"grep": True, "glob": True}}))
        self.configure([JSON_CLIENT])
        for home in (self.home, a, b):
            data = json.loads((home / ".example/mcp_config.json").read_text())
            self.assertEqual(data["mcpServers"]["computer"]["args"], self.relay_args(), home)
            rules = (home / ".example/RULES.md").read_text()
            self.assertIn(config.BLOCK_BEGIN, rules)
            self.assertIn("search_files", rules)
            self.assertIn(str(config.search_status_file(self.home)), rules)
            self.assertFalse(json.loads((home / ".example/settings.json").read_text())["tools"]["grep"])
        real = json.loads((self.home / ".example/mcp_config.json").read_text())
        self.assertEqual(real["mcpServers"]["mine"], {"command": "x"})
        self.assertEqual(real["theme"], "dark")
        # Running again writes nothing new.
        before = {p: p.read_bytes() for p in self.home.rglob("*") if p.is_file() and "client-backups" not in str(p)}
        self.configure([JSON_CLIENT])
        after = {p: p.read_bytes() for p in self.home.rglob("*") if p.is_file() and "client-backups" not in str(p)}
        self.assertEqual(before, after)
        # The real home's files were kept before they changed.
        backups = list((config.state_dir(self.home) / "client-backups/example").iterdir())
        self.assertEqual(len(backups), 2)

    def test_removal_restores_what_was_there(self):
        a = self.account("example", A)
        (self.home / ".example").mkdir()
        (self.home / ".example/RULES.md").write_text("# My rules\n\nBe brief.\n")
        (self.home / ".example/settings.json").write_text(json.dumps({"tools": {"grep": True}}))
        self.configure([JSON_CLIENT])
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual((self.home / ".example/RULES.md").read_text(), "# My rules\n\nBe brief.\n")
        self.assertEqual(json.loads((self.home / ".example/settings.json").read_text()), {"tools": {"grep": True}})
        self.assertNotIn("computer", json.loads((self.home / ".example/mcp_config.json").read_text()).get("mcpServers", {}))
        self.assertNotIn(config.BLOCK_BEGIN, (a / ".example/RULES.md").read_text() if (a / ".example/RULES.md").exists() else "")
        self.assertNotIn("grep", json.loads((a / ".example/settings.json").read_text()).get("tools", {}))

    def test_a_client_no_longer_declared_is_taken_back(self):
        self.configure([JSON_CLIENT, TOML_CLIENT])
        self.assertIn("computer", json.loads((self.home / ".example/mcp_config.json").read_text())["mcpServers"])
        self.configure([TOML_CLIENT])
        self.assertNotIn("computer", json.loads((self.home / ".example/mcp_config.json").read_text()).get("mcpServers", {}))
        self.assertNotIn(config.BLOCK_BEGIN, (self.home / ".example/RULES.md").read_text())
        self.assertIn("computer", tomllib.loads((self.home / ".excli/config.toml").read_text())["mcp_servers"])
        # Without CLIENTS nothing about them changes.
        config.configure(self.home, "computer", ENTRY, "# relay\n")
        self.assertIn("computer", tomllib.loads((self.home / ".excli/config.toml").read_text())["mcp_servers"])

    def test_toml_client(self):
        a = self.account("excli", A)
        (self.home / ".excli").mkdir()
        (self.home / ".excli/config.toml").write_text('model = "m1"\n\n[mcp_servers.other]\ncommand = "other"\n\n[tools]\nweb_search = true\n')
        self.configure([TOML_CLIENT])
        for home in (self.home, a):
            data = tomllib.loads((home / ".excli/config.toml").read_text())
            self.assertEqual(data["mcp_servers"]["computer"], {"command": "/usr/bin/python3", "args": self.relay_args()})
            self.assertIs(data["tools"]["web_search"], False)
            self.assertIn(config.BLOCK_BEGIN, (home / ".excli/AGENTS.md").read_text())
        real = tomllib.loads((self.home / ".excli/config.toml").read_text())
        self.assertEqual(real["model"], "m1")
        self.assertEqual(real["mcp_servers"]["other"], {"command": "other"})
        text = (self.home / ".excli/config.toml").read_text()
        self.configure([TOML_CLIENT])
        self.assertEqual((self.home / ".excli/config.toml").read_text(), text)
        config.unconfigure(self.home, "computer", ENTRY)
        real = tomllib.loads((self.home / ".excli/config.toml").read_text())
        self.assertNotIn("computer", real["mcp_servers"])
        self.assertIs(real["tools"]["web_search"], True)
        self.assertEqual(real["mcp_servers"]["other"], {"command": "other"})

    def test_the_users_own_entries_are_kept(self):
        (self.home / ".example").mkdir()
        mine = {"command": "/usr/bin/my-computer"}
        (self.home / ".example/mcp_config.json").write_text(json.dumps({"mcpServers": {"computer": mine}}))
        (self.home / ".excli").mkdir()
        (self.home / ".excli/config.toml").write_text('[mcp_servers.computer]\ncommand = "mine"\n')
        self.configure([JSON_CLIENT, TOML_CLIENT])
        self.assertEqual(json.loads((self.home / ".example/mcp_config.json").read_text())["mcpServers"]["computer"], mine)
        self.assertEqual(tomllib.loads((self.home / ".excli/config.toml").read_text())["mcp_servers"]["computer"], {"command": "mine"})
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads((self.home / ".example/mcp_config.json").read_text())["mcpServers"]["computer"], mine)
        # A switch the user set otherwise is left to the user.
        (self.home / ".example/settings.json").write_text(json.dumps({"tools": {"grep": False}}))
        self.configure([JSON_CLIENT])
        (self.home / ".example/settings.json").write_text(json.dumps({"tools": {"grep": True}}))
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertTrue(json.loads((self.home / ".example/settings.json").read_text())["tools"]["grep"])

    def test_a_shared_instructions_file_stays_a_link(self):
        a = self.account("example", A)
        (self.home / ".example").mkdir()
        (self.home / ".example/RULES.md").write_text("shared\n")
        (a / ".example").mkdir()
        os.symlink(self.home / ".example/RULES.md", a / ".example/RULES.md")
        self.configure([JSON_CLIENT])
        self.assertTrue((a / ".example/RULES.md").is_symlink())
        self.assertEqual((self.home / ".example/RULES.md").read_text().count(config.BLOCK_BEGIN), 1)
        # A link out of both homes is left alone.
        outside = tempfile.TemporaryDirectory()
        self.addCleanup(outside.cleanup)
        target = Path(outside.name) / "elsewhere.json"
        target.write_text("{}")
        b = self.account("example", B)
        (b / ".example").mkdir()
        os.symlink(target, b / ".example/mcp_config.json")
        self.configure([JSON_CLIENT])
        self.assertEqual(target.read_text(), "{}")

    def test_invalid_declarations_are_ignored(self):
        bad = [
            dict(JSON_CLIENT, app="Bad"),
            dict(JSON_CLIENT, mcpConfig={"format": "json", "file": "/etc/passwd", "key": ["mcpServers"]}),
            dict(JSON_CLIENT, mcpConfig={"format": "json", "file": "~/../x.json", "key": ["mcpServers"]}),
            dict(JSON_CLIENT, mcpConfig={"format": "json", "file": "~/.claude.json", "key": ["mcpServers"]}),
            dict(JSON_CLIENT, route={"instructions": "~/.config/Claude/x.md"}),
            dict(JSON_CLIENT, mcpConfig={"format": "yaml", "file": "~/.example/c.yaml"}),
        ]
        self.configure(bad)
        self.assertFalse((self.home / ".example").exists())
        # (~/.claude.json is Claude Code's own registration, not these.)
        self.assertFalse((self.home / ".config/Claude").exists())
        self.assertFalse(Path("/x.json").exists())

    def test_unreadable_files_are_left_alone(self):
        (self.home / ".example").mkdir()
        (self.home / ".example/mcp_config.json").write_text("{not json")
        (self.home / ".excli").mkdir()
        (self.home / ".excli/config.toml").write_text("[broken\n")
        self.configure([JSON_CLIENT, TOML_CLIENT])
        self.assertEqual((self.home / ".example/mcp_config.json").read_text(), "{not json")
        self.assertEqual((self.home / ".excli/config.toml").read_text(), "[broken\n")

    def empty_file(self, path, text="", age=60):
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)
        then = time.time() - age
        os.utime(path, (then, then))
        return path

    def test_an_empty_file_the_client_left_is_filled_in(self):
        # Antigravity creates mcp_config.json empty and never writes it.
        path = self.empty_file(self.home / ".example/mcp_config.json", "\n")
        config.REPAIRS.clear()
        self.configure([JSON_CLIENT])
        self.assertEqual(json.loads(path.read_text())["mcpServers"]["computer"]["args"], self.relay_args())
        # The repair is reported for the workbench's log, and only once.
        self.assertIn({"file": str(path), "client": "example", "reason": "empty-file"}, config.REPAIRS)
        config.REPAIRS.clear()
        self.configure([JSON_CLIENT])
        self.assertEqual(config.REPAIRS, [])
        # A client that writes over its own file loses the entry; the next run puts it back.
        path.write_text(json.dumps({"mcpServers": {"mine": {"command": "x"}}}))
        self.configure([JSON_CLIENT])
        self.assertEqual([r["reason"] for r in config.REPAIRS if r["file"] == str(path)], ["missing-entry"])
        self.assertEqual(json.loads(path.read_text())["mcpServers"]["mine"], {"command": "x"})

    def test_a_file_that_has_just_become_empty_is_left_alone(self):
        # It may be part-way through a rewrite; the next run retries.
        path = self.empty_file(self.home / ".example/mcp_config.json", age=0)
        self.configure([JSON_CLIENT])
        self.assertEqual(path.read_text(), "")
        os.utime(path, (time.time() - 60, time.time() - 60))
        self.configure([JSON_CLIENT])
        self.assertIn("computer", json.loads(path.read_text())["mcpServers"])

    def test_a_moved_configuration_is_written_where_each_home_keeps_it(self):
        # Antigravity moved ~/.gemini/antigravity/mcp_config.json to
        # ~/.gemini/config/ and then reads only the new one. Each home gets
        # the file its version reads, left empty by the app or not there yet.
        moved = dict(JSON_CLIENT, app="agy", mcpConfig={"format": "json", "file": "~/.gemini/config/mcp_config.json",
                                                         "fallbackFiles": ["~/.gemini/antigravity/mcp_config.json"], "key": ["mcpServers"]},
                     route={"instructions": "~/.gemini/GEMINI.md"})
        newer, older, fresh = self.account("agy", A), self.account("agy", B), self.account("agy", "c" * 24)
        self.empty_file(newer / ".gemini/config/mcp_config.json")
        (newer / ".gemini/antigravity").mkdir(parents=True)
        (older / ".gemini/antigravity").mkdir(parents=True)
        (older / ".gemini/antigravity/mcp_config.json").write_text(json.dumps({"mcpServers": {"mine": {"command": "x"}}}))
        self.configure([moved])
        servers = lambda path: json.loads(path.read_text())["mcpServers"]
        self.assertEqual(servers(newer / ".gemini/config/mcp_config.json")["computer"]["args"], self.relay_args())
        self.assertFalse((newer / ".gemini/antigravity/mcp_config.json").exists())
        old = servers(older / ".gemini/antigravity/mcp_config.json")
        self.assertEqual(old["computer"]["args"], self.relay_args())
        self.assertEqual(old["mine"], {"command": "x"})
        self.assertFalse((older / ".gemini/config").exists())
        self.assertIn("computer", servers(fresh / ".gemini/config/mcp_config.json"))
        self.assertIn("computer", servers(self.home / ".gemini/config/mcp_config.json"))
        # Removing visits every file it may have written, and keeps the user's own.
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertNotIn("computer", json.loads((newer / ".gemini/config/mcp_config.json").read_text()).get("mcpServers", {}))
        self.assertEqual(servers(older / ".gemini/antigravity/mcp_config.json"), {"mine": {"command": "x"}})

    def built_in(self, record=None):
        spec = {"app": "agy", "mcpConfig": {"format": "json", "file": "~/.gemini/config/mcp_config.json",
                                            "fallbackFiles": ["~/.gemini/antigravity/mcp_config.json"], "key": ["mcpServers"]},
                "route": {"instructions": "~/.gemini/GEMINI.md"}}
        if record:
            spec["desktopRecord"] = record
        return spec

    def test_a_declared_client_that_is_not_there_gets_nothing(self):
        # Cage's own declaration, with no plugin and no application: no file appears.
        self.configure([self.built_in()])
        self.assertFalse((self.home / ".gemini").exists())

    def test_a_declared_client_installed_some_other_way_is_found_by_its_folder(self):
        (self.home / ".gemini/antigravity").mkdir(parents=True)
        self.configure([self.built_in()])
        self.assertIn("computer", json.loads((self.home / ".gemini/antigravity/mcp_config.json").read_text())["mcpServers"])
        self.assertIn(config.BLOCK_BEGIN, (self.home / ".gemini/GEMINI.md").read_text())

    def test_a_declared_client_installed_by_cage_is_given_the_server_before_it_starts(self):
        # The installation record names the command once the desktop application is installed.
        records = self.home / "records"
        record = records / "0123456789abcdef01234567/app.json"
        record.parent.mkdir(parents=True)
        original = config.DESKTOP_RECORDS
        config.DESKTOP_RECORDS = str(records) + "/"
        self.addCleanup(setattr, config, "DESKTOP_RECORDS", original)
        spec = self.built_in(str(record))
        self.assertTrue(config.valid_client(spec))
        self.configure([spec])
        self.assertFalse((self.home / ".gemini").exists())
        record.write_text(json.dumps({"command": ["app"]}))
        self.configure([spec])
        self.assertIn("computer", json.loads((self.home / ".gemini/config/mcp_config.json").read_text())["mcpServers"])

    def test_a_desktop_record_outside_the_records_folder_is_refused(self):
        for record in ("/etc/passwd", "/usr/local/lib/desktop-apps/../x/app.json", "/usr/local/lib/desktop-apps/abc/other.json"):
            self.assertFalse(config.valid_client(self.built_in(record)), record)

    def test_bad_fallback_files_are_refused(self):
        for fallbacks in (["/etc/passwd"], ["~/.example/mcp_config.json"], ["~/a.json"] * 2, "~/a.json", ["~/a.json", "~/b.json", "~/c.json", "~/d.json"]):
            spec = dict(JSON_CLIENT, mcpConfig=dict(JSON_CLIENT["mcpConfig"], fallbackFiles=fallbacks))
            self.assertFalse(config.valid_client(spec), fallbacks)

    def test_empty_files_for_the_other_writers(self):
        entry = {"command": "x"}
        path = self.empty_file(self.home / "desktop.json")
        self.assertTrue(config.add_server(path, "computer", entry, lambda current: True))
        self.assertEqual(json.loads(path.read_text()), {"mcpServers": {"computer": entry}})
        fresh = self.empty_file(self.home / "fresh.json", age=0)
        self.assertFalse(config.add_server(fresh, "computer", entry, lambda current: True))
        self.assertEqual(fresh.read_text(), "")
        projects = self.empty_file(self.home / "claude.json")
        self.assertTrue(config.sync_project_servers(projects, {"/p": {"tool": entry}}, lambda current: current == entry))
        self.assertEqual(json.loads(projects.read_text())["projects"]["/p"]["mcpServers"]["tool"], entry)


if __name__ == "__main__":
    unittest.main()
