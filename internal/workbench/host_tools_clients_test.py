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

    def sync(self, clients, *projects):
        proxies = [{"name": "unity-mcp", "key": key, "project": "/shared/" + key,
                    "url": "http://127.0.0.1:18962/proxy/unity-mcp/" + key} for key in projects]
        config.configure(self.home, "computer", ENTRY, "# relay\n", proxies=proxies, clients=clients)

    def test_builtin_proxies_in_every_home_and_project(self):
        builtins = json.loads((Path(__file__).with_name("clients") / "builtin.json").read_text())
        clients = [dict(c, always=True) for c in builtins if c["app"] in ("antigravity", "codex")]
        self.assertEqual(len(clients), 2)
        first, second = "a" * 12, "b" * 12
        one, two = "unity-mcp-" + first, "unity-mcp-" + second
        antigravity, codex = self.account("antigravity", A), self.account("codex", B)
        files = [h / ".gemini/config/mcp_config.json" for h in (self.home, antigravity)]
        files += [h / ".codex/config.toml" for h in (self.home, codex)]
        def servers(path):
            text = path.read_text()
            self.assertNotIn("Bearer", text)
            return json.loads(text)["mcpServers"] if path.suffix == ".json" else tomllib.loads(text)["mcp_servers"]
        self.sync(clients, first, second)
        for path in files:
            actual = servers(path)
            self.assertEqual(set(actual), {"computer", one, two})
            self.assertEqual(actual[one]["args"], config.proxy_entry(self.home, "unity-mcp", first)["args"])
            self.assertNotEqual(actual[one]["args"], actual[two]["args"])
        modified = [path.stat().st_mtime_ns for path in files]
        self.sync(clients, second, first)
        self.assertEqual([path.stat().st_mtime_ns for path in files], modified)
        self.sync(clients, second)
        for path in files:
            self.assertEqual(set(servers(path)), {"computer", two})
        self.assertFalse(config.proxy_endpoint(self.home, "unity-mcp", first).exists())
        self.sync(clients)
        for path in files:
            self.assertEqual(set(servers(path)), {"computer"})
        self.sync(clients, first)
        self.sync([], first)
        for path in files:
            self.assertNotIn(one, path.read_text())

    def test_reformatted_proxy_headers_are_removed_only_for_the_owned_project(self):
        first, second = "c8d30563c5d8", "b" * 12
        one, two = "unity-mcp-" + first, "unity-mcp-" + second
        account = self.account("excli", A)
        self.sync([TOML_CLIENT], first, second)
        paths = [home / ".excli/config.toml" for home in (self.home, account)]
        headers = [f'[mcp_servers."{one}"]', r""" [ 'mcp_servers' . "unity\u002dmcp-c8d30563c5d8" ]"""]
        for path, header in zip(paths, headers):
            text = path.read_text().replace(f"[mcp_servers.{one}]", header + " # keep this note")
            # The same header inside a string must not be mistaken for the relay.
            text = f'notes = """\n[mcp_servers.{one}]\n"""\n' + text
            text = text.replace(first + '.json"]', first + '.json"] # inline note')
            text += '\n# next section\n[other]\nvalue = "a#b"\n'
            path.write_text(text)
        self.sync([TOML_CLIENT], second)
        self.assertFalse(config.proxy_endpoint(self.home, "unity-mcp", first).exists())
        for path in paths:
            text = path.read_text()
            data = tomllib.loads(text)
            self.assertEqual(set(data["mcp_servers"]), {"computer", two})
            self.assertEqual(data["notes"], f"[mcp_servers.{one}]\n")
            self.assertEqual(data["other"], {"value": "a#b"})
            for note in ["# keep this note", "# inline note", "# next section"]:
                self.assertIn(note, text)
        before = [p.read_bytes() for p in paths]
        self.sync([TOML_CLIENT], second)
        self.assertEqual([p.read_bytes() for p in paths], before)

    def test_inline_and_dotted_proxies_preserve_manual_settings_and_backups(self):
        self.home = self.home / "profile#1"
        self.home.mkdir()
        account = self.account("excli", A)
        first, second, other = "c8d30563c5d8", "b" * 12, "c" * 12
        one, two, manual = ["unity-mcp-" + key for key in (first, second, other)]
        self.sync([TOML_CLIENT], first, second, other)
        paths = [home / ".excli/config.toml" for home in (self.home, account)]
        originals = []
        for i, path in enumerate(paths):
            servers = tomllib.loads(path.read_text())["mcp_servers"]
            def inline(entry):
                return '{ args = %s, command = %s }' % (json.dumps(entry["args"]), json.dumps(entry["command"]))
            # An alias points to the exact same command. A customized relay
            # keeps its generated name but also has a user-supplied field.
            lines = ['notes = """', '[mcp_servers]', f'{one}.command = "lookalike"', '"""',
                     "['mcp_servers'] # parent", f'computer = {inline(servers["computer"])}',
                     f'alias = {inline(servers[one])} # alias', f'{manual}.enabled = false',
                     f'{manual}.command = "/usr/bin/python3"', f'{manual}.args = {json.dumps(servers[manual]["args"])}']
            if i:
                lines += [r'"unity\u002dmcp-c8d30563c5d8".command = "/usr/bin/python3" # command',
                          f'{two} = {inline(servers[two])}', f"'{one}' . 'args' = [ # args",
                          '  ' + json.dumps(servers[one]["args"][0]) + ', # inner',
                          '  ' + json.dumps(servers[one]["args"][1]), '] # end']
            else:
                lines += [f'"{one}" = {inline(servers[one])} # inline', f'{two} = {inline(servers[two])}']
            lines += ['[other]', f'{one}.command = "manual#value"', '# trailing note']
            originals.append("\n".join(lines) + "\n")
            path.write_text(originals[-1])
        self.sync([TOML_CLIENT], second)
        self.assertFalse(config.proxy_endpoint(self.home, "unity-mcp", first).exists())
        backups = config.state_dir(self.home) / "client-backups/excli"
        for i, (path, original) in enumerate(zip(paths, originals)):
            expected = tomllib.loads(original)
            del expected["mcp_servers"][one]
            result = path.read_text()
            self.assertEqual(tomllib.loads(result), expected)
            self.assertIn(original, [p.read_text() for p in backups.iterdir()])
            for note in ["# parent", "# alias", "# trailing note"] + (["# command", "# args", "# inner", "# end"] if i else ["# inline"]):
                self.assertIn(note, result)
        before = [p.read_bytes() for p in paths]
        self.sync([TOML_CLIENT], second)
        self.assertEqual([p.read_bytes() for p in paths], before)

    def test_dotted_proxy_from_root_leaves_unrelated_tables_untouched(self):
        key = "c8d30563c5d8"
        name = "unity-mcp-" + key
        relay = config.proxy_entry(self.home, "unity-mcp", key)
        path = self.home / ".excli/config.toml"
        path.parent.mkdir()
        original = (f'mcp_servers."{name}".command = "{relay["command"]}"\n'
                    'model = "kept"\n'
                    f'mcp_servers.{name}.args = {json.dumps(relay["args"])}\n'
                    '[[profiles]]\nname = "custom"\n')
        path.write_text(original)
        config.DeclaredClient(TOML_CLIENT, self.home).sync_forwarded(self.home, {})
        self.assertEqual(path.read_text(), 'model = "kept"\n[[profiles]]\nname = "custom"\n')

    def test_quoted_manual_proxy_and_relay_alias_are_not_owned(self):
        key = "c8d30563c5d8"
        path = self.home / ".excli/config.toml"
        path.parent.mkdir()
        relay = config.proxy_entry(self.home, "unity-mcp", key)
        manual = (f'[mcp_servers."unity-mcp-{key}"] # manual\ncommand = "my own"\n'
                  f'[mcp_servers.alias]\ncommand = "{relay["command"]}"\nargs = {json.dumps(relay["args"])}\n')
        path.write_text(manual)
        self.sync([TOML_CLIENT], key, "another")
        self.sync([TOML_CLIENT])
        self.assertIn(manual, path.read_text())

    def test_comments_survive_quoted_client_and_proxy_removal(self):
        self.home = self.home / "home#fragment"
        self.home.mkdir()
        self.sync([TOML_CLIENT], "test")
        path = self.home / ".excli/config.toml"
        text = path.read_text().replace("[mcp_servers.computer]", '[mcp_servers."computer"] # computer')
        text = text.replace("[mcp_servers.unity-mcp-test]", "[mcp_servers.'unity-mcp-test'] # unity")
        path.write_text(text + "# end\n")
        self.sync([])
        self.assertEqual([line.strip() for line in path.read_text().splitlines() if line.strip()],
                         ["# computer", "# unity", "# end"])

    def test_proxy_collision_preserves_manual_entries_and_backs_up(self):
        key = "c" * 12
        name = "unity-mcp-" + key
        alias = config.proxy_entry(self.home, "unity-mcp", key)
        path = self.home / ".example/mcp_config.json"
        path.parent.mkdir()
        mine = {name: {"command": "manual"}, "alias": alias, "custom": None}
        path.write_text(json.dumps({"mcpServers": mine}))
        other = self.home / ".excli/config.toml"
        other.parent.mkdir()
        other.write_text('# user config\n[mcp_servers.%s]\ncommand = "manual"\n' % name)
        originals = [p.read_text() for p in (path, other)]
        self.sync([JSON_CLIENT, TOML_CLIENT], key, "d" * 12)
        for app, original in zip(("example", "excli"), originals):
            backups = config.state_dir(self.home) / "client-backups" / app
            self.assertIn(original, [p.read_text() for p in backups.iterdir()])
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads(path.read_text())["mcpServers"], mine)
        self.assertEqual(tomllib.loads(other.read_text())["mcp_servers"], {name: {"command": "manual"}})
        self.assertIn("# user config", other.read_text())

    def test_declared_nested_project_scope_fallback_and_opt_out(self):
        spec = dict(JSON_CLIENT, mcpConfig=dict(JSON_CLIENT["mcpConfig"], proxyScope="project",
                    key=["mcp", "servers"], fallbackFiles=["~/.old/config.json"]))
        path = self.home / ".example/mcp_config.json"
        old = self.home / ".old/config.json"
        old.parent.mkdir()
        self.sync([spec], "proj1", "proj2")
        def read(path):
            return json.loads(path.read_text()).get("projects", {})
        self.assertEqual(set(read(old)), {"/shared/proj1", "/shared/proj2"})
        path.parent.mkdir()
        path.write_text(json.dumps({"projects": {"/shared/proj2": {"theme": "light"}}}))
        self.sync([spec], "proj2")
        self.assertEqual(read(old), {})
        self.assertEqual(set(read(path)["/shared/proj2"]["mcp"]["servers"]), {"unity-mcp"})
        off = dict(spec, mcpConfig=dict(spec["mcpConfig"], proxyScope="off"))
        self.sync([off], "proj2")
        self.assertEqual(read(path), {"/shared/proj2": {"theme": "light"}})
        self.assertIn("computer", json.loads(path.read_text())["mcp"]["servers"])
        self.assertFalse(config.valid_client(dict(spec, mcpConfig=dict(spec["mcpConfig"], proxyScope="invalid"))))
        self.assertFalse(config.valid_client(dict(TOML_CLIENT, mcpConfig=dict(TOML_CLIENT["mcpConfig"], proxyScope="project"))))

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
