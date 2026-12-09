import base64
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import patch

SCRIPT = Path(__file__).with_name("app-account.py")
spec = importlib.util.spec_from_file_location("app_account", SCRIPT)
helper = importlib.util.module_from_spec(spec)
spec.loader.exec_module(helper)

ACCOUNT = "a" * 24
OTHER = "b" * 24


def tree(root, skip):
    """Every path under root with its link target or content digest."""
    out = {}
    for dirpath, dirs, files in os.walk(root):
        rel_dir = os.path.relpath(dirpath, root)
        if rel_dir == skip or rel_dir.startswith(skip + "/"):
            dirs[:] = []
            continue
        for name in dirs + files:
            path = Path(dirpath) / name
            key = os.path.relpath(path, root)
            if key == skip or key.startswith(skip + "/"):
                continue
            if path.is_symlink():
                out[key] = "-> " + os.readlink(path)
            elif path.is_file():
                out[key] = path.read_bytes()
            else:
                out[key] = "dir"
    return out


class AppAccountTests(unittest.TestCase):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.home = Path(self.folder.name).resolve()
        self.env = patch.dict(os.environ, {"HOME": str(self.home)})
        self.env.start()

    def tearDown(self):
        self.env.stop()
        self.folder.cleanup()

    def prepare(self, account=ACCOUNT, shared=(), passthrough=()):
        return helper.prepare({"app": "example", "id": account, "shared": [{"path": p, "kind": k} for p, k in shared], "passthrough": list(passthrough)})

    def account_home(self, account=ACCOUNT):
        return self.home / ".local/share/workbench/apps/example/accounts" / account / "home"

    def test_data_stays_under_the_former_name_until_the_update_moves_it(self):
        former = self.home / ".local/share/cage"
        (former / "apps/example").mkdir(parents=True)
        self.assertEqual(helper.apps_root("example"), former / "apps/example")
        # Once the update has relocated it, the current name is used even
        # though the former one remains as a link to it.
        current = self.home / ".local/share/workbench"
        former.rename(current)
        former.symlink_to("workbench")
        self.assertEqual(helper.apps_root("example"), current / "apps/example")

    def test_new_home_links_what_exists_and_leaves_the_real_home_alone(self):
        (self.home / ".gitconfig").write_text("[user]\n")
        (self.home / ".example").mkdir()
        (self.home / ".example/RULES.md").write_text("rules\n")
        (self.home / ".example/sign-in.json").write_text("default account\n")
        before = tree(self.home, ".local/share/workbench")
        result = self.prepare(shared=[("~/.example/RULES.md", "file"), ("~/.example/extensions", "dir")])
        home = self.account_home()
        self.assertEqual(result["home"], str(home))
        self.assertEqual(result["notices"], [])
        self.assertEqual(os.readlink(home / ".gitconfig"), str(self.home / ".gitconfig"))
        self.assertFalse(os.path.lexists(home / ".ssh"))  # nothing to pass through
        self.assertEqual(os.readlink(home / ".example/RULES.md"), str(self.home / ".example/RULES.md"))
        self.assertEqual(os.readlink(home / ".example/extensions"), str(self.home / ".example/extensions"))
        self.assertTrue((home / ".local/share/keyrings").is_dir())
        # The default instance's sign-in is not the account's.
        self.assertFalse(os.path.lexists(home / ".example/sign-in.json"))
        after = tree(self.home, ".local/share/workbench")
        # Only the shared folder nobody had yet was made, in the real home.
        new = {k: v for k, v in after.items() if k not in before and k not in (".local", ".local/share")}
        self.assertEqual(new, {".example/extensions": "dir"})
        self.assertEqual({k: after[k] for k in before}, before)
        # Running it again changes nothing.
        snapshot = tree(self.home, "")
        self.assertEqual(self.prepare(shared=[("~/.example/RULES.md", "file"), ("~/.example/extensions", "dir")])["notices"], [])
        self.assertEqual(tree(self.home, ""), snapshot)

    def test_a_file_written_in_an_account_first_becomes_the_shared_copy(self):
        self.prepare()
        local = self.account_home() / ".example/RULES.md"
        local.parent.mkdir(parents=True)
        local.write_text("from the account\n")
        self.assertEqual(self.prepare(shared=[("~/.example/RULES.md", "file")])["notices"], [])
        self.assertEqual((self.home / ".example/RULES.md").read_text(), "from the account\n")
        self.assertTrue(local.is_symlink())

    def test_differing_copies_are_both_kept(self):
        (self.home / ".example").mkdir()
        (self.home / ".example/RULES.md").write_text("shared\n")
        local = self.account_home() / ".example/RULES.md"
        local.parent.mkdir(parents=True)
        local.write_text("account\n")
        notices = self.prepare(shared=[("~/.example/RULES.md", "file")])["notices"]
        self.assertEqual(len(notices), 1)
        self.assertEqual(notices[0]["kind"], "conflict")
        self.assertEqual(Path(notices[0]["backup"]).read_text(), "account\n")
        self.assertEqual((self.home / ".example/RULES.md").read_text(), "shared\n")
        self.assertTrue(local.is_symlink())

    def test_an_editor_saving_over_the_link_is_folded_back(self):
        (self.home / ".example").mkdir()
        (self.home / ".example/RULES.md").write_text("first\n")
        self.prepare(shared=[("~/.example/RULES.md", "file")])
        local = self.account_home() / ".example/RULES.md"
        local.unlink()
        local.write_text("edited in the account\n")  # an atomic save replaces the link
        self.assertEqual(self.prepare(shared=[("~/.example/RULES.md", "file")])["notices"], [])
        self.assertEqual((self.home / ".example/RULES.md").read_text(), "edited in the account\n")
        self.assertTrue(local.is_symlink())
        backups = list((self.home / ".local/share/workbench/apps/example/shared/backups/shared").iterdir())
        self.assertEqual([b.read_text() for b in backups], ["first\n"])
        # If the shared copy changed too, neither edit is lost.
        local.unlink()
        local.write_text("second account edit\n")
        (self.home / ".example/RULES.md").write_text("edited by the default instance\n")
        notices = self.prepare(shared=[("~/.example/RULES.md", "file")])["notices"]
        self.assertEqual([n["kind"] for n in notices], ["conflict"])
        self.assertEqual((self.home / ".example/RULES.md").read_text(), "edited by the default instance\n")
        self.assertEqual(Path(notices[0]["backup"]).read_text(), "second account edit\n")

    def test_a_folder_of_the_account_is_kept_aside(self):
        (self.home / ".example/extensions").mkdir(parents=True)
        (self.home / ".example/extensions/a").write_text("shared")
        local = self.account_home() / ".example/extensions"
        local.mkdir(parents=True)
        (local / "b").write_text("account")
        notices = self.prepare(shared=[("~/.example/extensions", "dir")])["notices"]
        self.assertEqual([n["kind"] for n in notices], ["conflict"])
        self.assertEqual((Path(notices[0]["backup"]) / "b").read_text(), "account")
        self.assertTrue(local.is_symlink())
        # An empty one is simply replaced.
        other = self.account_home(OTHER) / ".example/extensions"
        other.mkdir(parents=True)
        self.assertEqual(self.prepare(OTHER, shared=[("~/.example/extensions", "dir")])["notices"], [])

    def test_a_passthrough_copy_is_kept_aside(self):
        (self.home / ".ssh").mkdir()
        (self.home / ".ssh/config").write_text("Host *\n")
        local = self.account_home() / ".ssh"
        local.mkdir(parents=True)
        (local / "known_hosts").write_text("account\n")
        notices = self.prepare()["notices"]
        self.assertEqual([n["kind"] for n in notices], ["passthrough"])
        self.assertEqual(os.readlink(local), str(self.home / ".ssh"))
        self.assertEqual((self.home / ".ssh/config").read_text(), "Host *\n")

    def test_backups_are_bounded(self):
        prefix = self.home / ".local/share/workbench/apps/example/shared/backups" / ACCOUNT / ".example%RULES.md"
        prefix.parent.mkdir(parents=True)
        now = time.time()
        old = int((now - helper.BACKUP_MAX_AGE - 60) * 1e9)
        for i in range(25):
            (prefix.parent / f"{prefix.name}-{old + i}").write_text(str(i))
        helper.prune(prefix, now)
        # The newest is kept whatever its age.
        self.assertEqual([p.read_text() for p in prefix.parent.iterdir()], ["24"])

    def test_refusals(self):
        bad = [
            {"app": "Example", "id": ACCOUNT},
            {"app": "example", "id": "default"},
            {"app": "example", "id": ACCOUNT, "shared": [{"path": "~/../escape", "kind": "file"}]},
            {"app": "example", "id": ACCOUNT, "shared": [{"path": "/etc/passwd", "kind": "file"}]},
            {"app": "example", "id": ACCOUNT, "passthrough": ["~/.claude"]},
            {"app": "example", "id": ACCOUNT, "passthrough": ["~/.local/share/keyrings"]},
            {"app": "example", "id": ACCOUNT, "passthrough": ["~/.config"]},
            {"app": "example", "id": ACCOUNT, "shared": [{"path": "~/.ssh/config", "kind": "file"}]},
            {"app": "example", "id": ACCOUNT, "shared": [{"path": "~/.example", "kind": "dir"}, {"path": "~/.example/a", "kind": "file"}]},
            {"app": "example", "id": ACCOUNT, "shared": [{"path": "~/.example", "kind": "link"}]},
        ]
        for case in bad:
            with self.subTest(case=case), contextlib.redirect_stdout(io.StringIO()), self.assertRaises(SystemExit):
                helper.prepare(case)
        self.assertFalse((self.home / ".local/share/workbench/apps/example/accounts").exists())

    def test_remove_keeps_the_home_aside_for_a_while(self):
        self.prepare()
        (self.account_home() / "data").write_text("x")
        removed = Path(helper.remove({"app": "example", "id": ACCOUNT})["removed"])
        self.assertFalse(self.account_home().exists())
        self.assertEqual((removed / "home/data").read_text(), "x")
        stale = removed.parent / f"{OTHER}-{time.time_ns() - (helper.REMOVED_MAX_AGE + 60) * 10**9}"
        stale.mkdir()
        helper.remove({"app": "example", "id": OTHER})
        self.assertFalse(stale.exists())
        self.assertTrue(removed.exists())

    def test_command_line(self):
        spec = base64.b64encode(json.dumps({"app": "example", "id": ACCOUNT}).encode()).decode()
        script = SCRIPT.read_text()
        done = subprocess.run([sys.executable, "-I", "-", "prepare", spec], input=script, capture_output=True, text=True, env={**os.environ, "HOME": str(self.home)})
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertEqual(json.loads(done.stdout)["home"], str(self.account_home()))
        done = subprocess.run([sys.executable, "-I", "-", "prepare", "not base64!"], input=script, capture_output=True, text=True, env={**os.environ, "HOME": str(self.home)})
        self.assertEqual(done.returncode, 1)
        self.assertFalse(json.loads(done.stdout)["ok"])


if __name__ == "__main__":
    unittest.main()
