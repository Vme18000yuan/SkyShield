import hashlib
import importlib.util
import io
import json
import sqlite3
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import zipfile

spec = importlib.util.spec_from_file_location("afrog_manager", Path(__file__).with_name("afrog-manager.py"))
afrog = importlib.util.module_from_spec(spec)
spec.loader.exec_module(afrog)


class AfrogUpdateTests(unittest.TestCase):
    def test_database_snapshot_preserves_source_and_rejects_unrelated_sqlite(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / "source.db"
            with sqlite3.connect(source) as database:
                database.execute("CREATE TABLE result(id INTEGER, vulid TEXT, vulname TEXT, severity TEXT)")
                database.execute("INSERT INTO result VALUES(1,'fixture','Existing result','info')")
            before = afrog.digest(source)
            afrog.snapshot_database(source, root / "snapshot.db")
            self.assertEqual(afrog.digest(source), before)
            with sqlite3.connect(root / "snapshot.db") as database:
                self.assertEqual(database.execute("SELECT vulname FROM result").fetchone(), ("Existing result",))
            with sqlite3.connect(root / "unrelated.db") as database:
                database.execute("CREATE TABLE notes(id INTEGER)")
            with self.assertRaises(ValueError):
                afrog.snapshot_database(root / "unrelated.db", root / "rejected.db")

    def test_release_assets_require_official_url_digest_arch_and_version(self):
        asset = {"name": "afrog_3.5.12_linux_amd64.zip", "browser_download_url": "https://github.com/zan8in/afrog/releases/download/v3.5.12/afrog_3.5.12_linux_amd64.zip", "size": 42, "digest": "sha256:" + "a" * 64}
        data = {"tag_name": "v3.5.12", "assets": [asset]}
        self.assertEqual(afrog.select_asset(data, "amd64")["sha256"], "a" * 64)
        for changed in [{**asset, "browser_download_url": "https://other.example/binary"}, {**asset, "digest": None}, {**asset, "size": afrog.MAX_ARCHIVE + 1}]:
            with self.assertRaises(ValueError):
                afrog.select_asset({**data, "assets": [changed]}, "amd64")
        with self.assertRaises(ValueError):
            afrog.select_asset(data, "arm64")
        with self.assertRaises(ValueError):
            afrog.version_order("v1.0.0;echo test")
        self.assertGreater(afrog.version_order("v3.5.12"), afrog.version_order("v3.5.9"))

    def test_corrupt_download_never_reaches_unpack(self):
        data = b"downloaded bytes"
        with tempfile.TemporaryDirectory() as directory, patch.object(afrog.urllib.request, "urlopen", return_value=io.BytesIO(data)):
            with self.assertRaises(ValueError):
                afrog.download({"url": "https://github.com/fixture", "size": len(data), "sha256": "a" * 64}, Path(directory) / "release.zip")

    def test_unpack_extracts_only_exact_binary_and_license(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            with zipfile.ZipFile(root / "release.zip", "w") as archive:
                archive.writestr("afrog", b"binary")
                archive.writestr("LICENSE", b"MIT fixture")
                archive.writestr("../outside", b"must not be extracted")
            afrog.unpack(root / "release.zip", root)
            self.assertEqual((root / "afrog").read_bytes(), b"binary")
            self.assertFalse((root.parent / "outside").exists())
            self.assertEqual((root / "afrog").stat().st_mode & 0o777, 0o755)

    def test_failed_activation_restores_previous_image_and_volume(self):
        with tempfile.TemporaryDirectory() as directory:
            manager = afrog.Manager(Path(directory))
            old = {"image": "old-image", "volume": "old-data", "version": "v1.0.0"}
            new = {"image": "new-image", "volume": "new-data", "version": "v1.0.1"}
            manager.state = {"current": old, "port": 16870}
            afrog.atomic_json(manager.state_file, manager.state)
            with patch.object(manager, "start", side_effect=[RuntimeError("unhealthy"), None]) as start, patch.object(manager, "stop"):
                with self.assertRaises(RuntimeError):
                    manager.activate(new)
                self.assertEqual([call.args[0] for call in start.call_args_list], [new, old])
            self.assertEqual(afrog.load(manager.state_file)["current"], old)
            self.assertTrue((manager.directory / "pending.json").exists())

    def test_recovery_handles_interruption_before_and_after_state_commit(self):
        with tempfile.TemporaryDirectory() as directory:
            manager = afrog.Manager(Path(directory))
            old = {"image": "old", "volume": "old-data"}
            new = {"image": "new", "volume": "new-data"}
            for committed, expected in [(old, old), (new, new)]:
                manager.state = {"current": committed}
                afrog.atomic_json(manager.directory / "pending.json", {"previous": old, "candidate": new})
                with patch.object(manager, "start") as start:
                    manager.recover()
                    start.assert_called_once_with(expected)
                self.assertFalse((manager.directory / "pending.json").exists())

    def test_rollback_journal_exists_before_service_is_stopped(self):
        with tempfile.TemporaryDirectory() as directory:
            manager = afrog.Manager(Path(directory))
            old = {"image": "old", "volume": "old-data"}
            current = {"image": "new", "volume": "new-data"}
            manager.state = {"current": current, "previous": old}
            def interrupted_stop():
                pending = afrog.load(manager.directory / "pending.json")
                self.assertEqual(pending["previous"], current)
                self.assertEqual(pending["candidate"], old)
                raise RuntimeError("interrupted before activation")
            with patch.object(manager, "owned_volume"), patch.object(manager, "inspect"), patch.object(manager, "stop", side_effect=interrupted_stop):
                with self.assertRaises(RuntimeError):
                    manager.rollback()

    def test_same_version_preserves_rollback_and_credentials(self):
        with tempfile.TemporaryDirectory() as directory:
            manager = afrog.Manager(Path(directory))
            asset = {"version": "v3.5.12", "sha256": "a" * 64}
            manager.state = {"current": {**asset, "gatewayDigest": afrog.gateway_digest()}, "previous": {"version": "v3.5.11"}}
            token = manager.token().read_bytes()
            with patch.object(manager, "build") as build:
                manager.install(asset)
                build.assert_not_called()
            self.assertEqual(manager.state["previous"]["version"], "v3.5.11")
            self.assertEqual(manager.token().read_bytes(), token)
            self.assertEqual(manager.render({"image": "fixture", "volume": "fixture", "version": "v3.5.12"})["networks"]["private"]["internal"], True)
            manager.write_connection()
            path = manager.directory / "mcp-connection.json"
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            self.assertFalse(json.loads(path.read_text())["enabled"])


if __name__ == "__main__":
    unittest.main()
