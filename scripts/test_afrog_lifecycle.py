"""Opt-in Docker lifecycle test; all data belongs to temporary test volumes."""
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import socket
import sqlite3
import tempfile
import unittest
import urllib.request
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("afrog_manager", Path(__file__).with_name("afrog-manager.py"))
afrog = importlib.util.module_from_spec(spec)
spec.loader.exec_module(afrog)


@unittest.skipUnless(os.environ.get("SKYSHIELD_AFROG_TEST_IMAGE"), "set SKYSHIELD_AFROG_TEST_IMAGE to a locally built observation image")
class AfrogDockerLifecycle(unittest.TestCase):
    def test_update_clones_data_and_rollback_restores_original_snapshot(self):
        with tempfile.TemporaryDirectory(prefix="skyshield-afrog-test-") as directory:
            with socket.create_server(("127.0.0.1", 0)) as reservation:
                port = reservation.getsockname()[1]
            manager = afrog.Manager(Path(directory), port)
            image = manager.inspect("image", os.environ["SKYSHIELD_AFROG_TEST_IMAGE"])
            labels = image["Config"]["Labels"]
            asset = {"version": labels["org.skyshield.afrog.version"], "sha256": labels["org.skyshield.afrog.sha256"]}
            candidate = {**asset, "image": image["Id"], "gatewayDigest": "fixture-wrapper-revision", "installedAt": afrog.now()}
            try:
                with patch.object(manager, "build", side_effect=lambda _: dict(candidate)), contextlib.redirect_stdout(io.StringIO()):
                    manager.install(asset)
                    original = dict(manager.state["current"])
                    connection = afrog.load(manager.directory / "mcp-connection.json")
                    payload = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "tools/list"}).encode()
                    request = urllib.request.Request(connection["endpoint"], data=payload, headers={**connection["env"], "Content-Type": "application/json"})
                    with urllib.request.urlopen(request, timeout=10) as response:
                        catalog = json.load(response)["result"]["tools"]
                    self.assertEqual({tool["name"] for tool in catalog}, afrog.TOOLS)
                    manager.docker("exec", "-i", manager.container, "/bin/sh", "-c", "cat > /root/update-fixture.txt", input=b"original snapshot")
                    manager.install(asset)
                    updated = dict(manager.state["current"])
                    self.assertNotEqual(updated["volume"], original["volume"])
                    self.assertEqual(manager.state["previous"]["volume"], original["volume"])
                    self.assertEqual(manager.docker("exec", manager.container, "cat", "/root/update-fixture.txt").stdout, b"original snapshot")
                    manager.docker("exec", "-i", manager.container, "/bin/sh", "-c", "cat > /root/update-fixture.txt", input=b"new generation")
                    token = manager.token().read_bytes()
                    manager.rollback()
                    self.assertEqual(manager.state["current"]["volume"], original["volume"])
                    self.assertEqual(manager.state["previous"]["volume"], updated["volume"])
                    self.assertEqual(manager.docker("exec", manager.container, "cat", "/root/update-fixture.txt").stdout, b"original snapshot")
                    self.assertEqual(manager.token().read_bytes(), token)
                    self.assertEqual(manager.status()["health"], "healthy")
                    manager.stop()
                    source_directory = Path(directory) / "source"
                    manager.docker("cp", manager.container + ":/root/.config/afrog", source_directory)
                    source_db = source_directory / "afrog.db"
                    with sqlite3.connect(source_db) as database:
                        database.execute("CREATE TABLE import_fixture (value TEXT)")
                        database.execute("INSERT INTO import_fixture VALUES ('existing local report')")
                    source_hash = afrog.digest(source_db)
                    manager.import_database(source_db)
                    self.assertEqual(afrog.digest(source_db), source_hash)
                    self.assertNotEqual(manager.state["current"]["volume"], original["volume"])
                    manager.stop()
                    imported_directory = Path(directory) / "imported"
                    manager.docker("cp", manager.container + ":/root/.config/afrog", imported_directory)
                    with sqlite3.connect(imported_directory / "afrog.db") as database:
                        self.assertEqual(database.execute("SELECT value FROM import_fixture").fetchone(), ("existing local report",))
                    manager.rollback()
                    self.assertEqual(manager.state["current"]["volume"], original["volume"])
            finally:
                if manager.compose_file.exists():
                    manager.compose("down", "--remove-orphans", check=False)
                names = manager.docker("volume", "ls", "--filter", "label=org.skyshield.afrog.owner=" + manager.project, "--format", "{{.Name}}").stdout.decode().splitlines()
                for name in names:
                    manager.owned_volume(name)
                    manager.docker("volume", "rm", name)


if __name__ == "__main__":
    unittest.main()
