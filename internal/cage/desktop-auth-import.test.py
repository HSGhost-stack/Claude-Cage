"""Offline Desktop import tests. All files, application replies and keys are fixtures."""
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("desktop_import", Path(__file__).with_name("desktop-auth-import.py"))
helper = importlib.util.module_from_spec(spec)
spec.loader.exec_module(helper)


class DesktopImportTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.owner, self.code = "a" * 24, "c" * 24
        self.base = Path(temp.name).resolve() / "desktop-profiles" / ("b" * 24)
        (self.base / "home").mkdir(parents=True)
        self.target = dict(account=self.owner, desktop=self.base.name, code=self.code)
        self.pending = self.base / "authorization.json"
        self.receipt = self.base / ".authorization-imported.json"
        self.auth = dict(files={"Local Storage/leveldb/fixture": "QQ=="}, secrets=[{"label": "fixture"}],
                         cookies=[dict(name="fake", value="fixture", domain=".example.test", path="/")])
        self.stage()

    def stage(self):
        digest = hashlib.sha256(json.dumps(self.auth, ensure_ascii=False, sort_keys=True).encode()).hexdigest()
        self.pending.write_text(json.dumps(dict(self.auth, digest=digest, target=self.target)))

    def test_restores_once_and_keeps_only_a_receipt(self):
        with patch.object(helper, "store_secrets") as keys, patch.object(helper, "store_cookies") as cookies:
            helper.restore(self.base, self.owner, self.code, ["fixture"])
            self.stage()
            helper.restore(self.base, self.owner, self.code, ["fixture"])
            keys.assert_called_once_with(self.auth["secrets"])
            cookies.assert_called_once_with(["fixture"], self.auth["cookies"])
        self.assertFalse(self.pending.exists())
        self.assertNotIn("fixture", self.receipt.read_text())
        self.assertEqual(self.receipt.stat().st_mode & 0o777, 0o600)
        self.assertEqual((self.base / "data/Local Storage/leveldb/fixture").read_bytes(), b"A")

    def test_wrong_owner_instance_or_code_cannot_publish_storage(self):
        for field in self.target:
            with self.subTest(field=field), patch.object(helper, "store_secrets") as keys:
                self.target[field], old = "f" * 24, self.target[field]
                self.stage()
                with self.assertRaises(ValueError):
                    helper.restore(self.base, self.owner, self.code, [])
                self.target[field] = old
                keys.assert_not_called()
                self.assertTrue(self.pending.is_file())
                self.assertFalse(self.receipt.exists())
                self.assertFalse((self.base / "data").exists())

    def test_conflicting_receipt_keeps_pending_and_existing_data(self):
        digest = json.loads(self.pending.read_bytes())["digest"]
        receipt = json.dumps(dict(digest=digest, target=dict(self.target, account="e" * 24)))
        self.receipt.write_text(receipt)
        with patch.object(helper, "store_secrets") as keys, self.assertRaises(ValueError):
            helper.restore(self.base, self.owner, self.code, [])
        keys.assert_not_called()
        self.assertEqual(self.receipt.read_text(), receipt)
        self.assertTrue(self.pending.is_file())
        self.assertFalse((self.base / "data").exists())

    @unittest.skipUnless(os.name == "posix", "Linux private keyring")
    def test_linked_keyring_is_rejected_before_publishing_files(self):
        (self.base / "home/.local").symlink_to(self.base, target_is_directory=True)
        with patch.object(helper, "store_secrets") as keys, self.assertRaises(ValueError):
            helper.restore(self.base, self.owner, self.code, [])
        keys.assert_not_called()
        self.assertTrue(self.pending.is_file())
        self.assertFalse((self.base / "data").exists())

    def test_failure_preserves_pending_and_never_runs_normal_app(self):
        with patch.object(helper, "store_secrets", side_effect=RuntimeError("fixture")), \
                patch.object(helper.os, "execvp") as launch, patch.dict(os.environ, HOME=str(self.base / "home")), \
                patch.object(sys, "argv", ["import", str(self.base), self.owner, self.code, "fixture",
                                           "--user-data-dir=" + str(self.base / "data")]):
            mode = os.umask(0o077)
            try:
                with self.assertRaises(SystemExit):
                    helper.main()
            finally:
                os.umask(mode)
            launch.assert_not_called()
        self.assertTrue(self.pending.is_file())
        self.assertFalse(self.receipt.exists())
        self.assertEqual((self.base / ".authorization-import-failed").read_bytes(), b"failed")

    def test_links_and_non_login_files_are_rejected(self):
        for name in ("../other", "config.json", "Local Storage/../other"):
            with self.assertRaises(ValueError):
                helper.restore_files(self.base, {name: "QQ=="})
        if os.name == "posix":
            (self.base / "data").symlink_to(self.base / "home", target_is_directory=True)
            with self.assertRaises(ValueError):
                helper.restore_files(self.base, {"Cookies": "QQ=="})
            self.assertFalse((self.base / "home/Cookies").exists())

    @unittest.skipUnless(sys.platform.startswith("linux"), "Linux guest pipe")
    def test_application_pipe_uses_only_inherited_descriptors(self):
        # No browser, keyring, network or real user data.
        program = r"""
import json, os, sys
assert sys.argv[1:] == ['--remote-debugging-pipe']
stored = []
with os.fdopen(3, 'rb') as reader:
    while True:
        data = bytearray()
        while True:
            ch = reader.read(1)
            assert ch
            if ch == b'\x00': break
            data.extend(ch)
        message = json.loads(data)
        name = message['method']
        if name == 'Network.setCookies':
            stored = message['params']['cookies']
        result = {'Target.getTargets': {'targetInfos': [{'type': 'page', 'targetId': 'p'}]},
                  'Target.attachToTarget': {'sessionId': 's'}, 'Network.setCookies': {},
                  'Network.getCookies': {'cookies': stored}, 'Browser.close': {}}[name]
        os.write(4, json.dumps(dict(id=message['id'], result=result)).encode() + b'\x00')
        if name == 'Browser.close': break
"""
        helper.store_cookies([sys.executable, "-I", "-c", program], self.auth["cookies"])


if __name__ == "__main__":
    unittest.main()
