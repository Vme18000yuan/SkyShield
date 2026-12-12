"""Exercise the standalone Docker switch without touching the host service or /etc."""
import contextlib
import io
import json
import os
from pathlib import Path
import shutil
import tempfile
import types
import unittest
from unittest.mock import patch


SCRIPT = Path(__file__).resolve().parents[1] / "docker-proxy.sh"
LOCAL = "http://127.0.0.1:7897"
LEGACY = "http://legacy.example:3128"


class DockerProxyTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        root = Path(temp.name)
        self.proxy = types.ModuleType("docker_proxy")
        body = SCRIPT.read_text().split("<<'DOCKER_PROXY_PY'\n", 1)[1].rsplit("\nDOCKER_PROXY_PY", 1)[0]
        exec(compile(body, str(SCRIPT), "exec"), self.proxy.__dict__)
        self.proxy.CONFIG = root / "daemon.json"
        self.proxy.BACKUP = root / "backup.json"
        self.proxy.OVERRIDE = root / "docker.service.d" / "zz-skyshield-proxy.conf"
        self.proxy.CONFIG.write_text(json.dumps({
            "log-driver": "local",
            "proxies": {"http-proxy": LOCAL, "https-proxy": LOCAL, "no-proxy": "localhost,.local"},
        }))
        self.original = self.proxy.CONFIG.read_bytes()
        self.restarts = 0
        self.fail_restart = False
        self.real_run = self.proxy.run
        self.proxy.run = self.fake_command
        self.output = io.StringIO()
        stack = contextlib.ExitStack()
        self.addCleanup(stack.close)
        stack.enter_context(contextlib.redirect_stdout(self.output))
        stack.enter_context(contextlib.redirect_stderr(self.output))
        stack.enter_context(patch.object(os, "geteuid", return_value=0))
        self.connect = stack.enter_context(patch("socket.create_connection"))

    def fake_command(self, *cmd):
        if cmd[0] == "docker":
            data = json.loads(self.proxy.read(self.proxy.CONFIG) or b"{}")
            proxies = data.get("proxies", {})
            dropin = self.proxy.read(self.proxy.OVERRIDE) or b""
            inherited = "" if b"UnsetEnvironment=HTTP_PROXY HTTPS_PROXY" in dropin else LEGACY
            return json.dumps({"HttpProxy": proxies.get("http-proxy", inherited),
                               "HttpsProxy": proxies.get("https-proxy", inherited)})
        if cmd[:2] == ("systemctl", "show"):
            return "/usr/bin/dockerd -H fd://"
        if cmd[:2] == ("dockerd", "--validate"):
            if shutil.which("dockerd"):
                return self.real_run(*cmd)
            return ""
        if cmd == ("systemctl", "daemon-reload"):
            return ""
        if cmd == ("systemctl", "restart", "docker.service"):
            self.restarts += 1
            if self.fail_restart:
                self.fail_restart = False
                raise RuntimeError("restart failed")
            return ""
        self.fail("Unexpected command " + repr(cmd))

    def test_switch_preserves_other_settings_and_suppresses_old_systemd_proxy(self):
        p = self.proxy
        p.switch("on", LOCAL, False)
        p.switch("off", "", True)
        self.assertEqual(self.restarts, 0)
        self.assertEqual(p.CONFIG.read_bytes(), self.original)
        self.assertFalse(p.BACKUP.exists())
        p.switch("off", "", False)
        self.assertEqual(p.effective(p.docker_info()), ("", ""))
        self.assertEqual(p.BACKUP.stat().st_mode & 0o777, 0o600)
        p.switch("off", "", False)
        self.assertEqual(self.restarts, 1)
        data = json.loads(p.CONFIG.read_text())
        self.assertEqual(data["proxies"], {"no-proxy": "localhost,.local"})
        data["debug"] = True
        p.CONFIG.write_text(json.dumps(data))
        p.switch("on", p.proxy_url("8800"), False)
        self.assertEqual(p.effective(p.docker_info()), ("http://127.0.0.1:8800",) * 2)
        p.switch("restore", "", False)
        restored = json.loads(p.CONFIG.read_text())
        self.assertEqual(restored, dict(json.loads(self.original), debug=True))
        self.assertFalse(p.BACKUP.exists())
        self.assertFalse(p.OVERRIDE.exists())

    def test_systemd_only_configuration_round_trips_without_creating_daemon_json(self):
        p = self.proxy
        p.CONFIG.unlink()
        p.switch("off", "", False)
        self.assertEqual(p.effective(p.docker_info()), ("", ""))
        p.switch("on", LOCAL, False)
        p.switch("restore", "", False)
        self.assertFalse(p.CONFIG.exists())
        self.assertEqual(p.effective(p.docker_info()), (LEGACY, LEGACY))

    def test_failed_restart_rolls_back_both_files(self):
        p = self.proxy
        self.fail_restart = True
        with self.assertRaisesRegex(RuntimeError, "已回滚"):
            p.switch("off", "", False)
        self.assertEqual(self.restarts, 2)
        self.assertEqual(p.CONFIG.read_bytes(), self.original)
        self.assertFalse(p.OVERRIDE.exists())
        self.assertFalse(p.BACKUP.exists())

    def test_unreachable_proxy_or_foreign_dropin_does_not_change_configuration(self):
        p = self.proxy
        self.connect.side_effect = OSError("offline")
        with self.assertRaisesRegex(RuntimeError, "无法连接"):
            p.switch("on", p.proxy_url("8088"), False)
        p.OVERRIDE.parent.mkdir()
        p.OVERRIDE.write_text("[Service]\nEnvironment=FOO=custom\n")
        with self.assertRaisesRegex(RuntimeError, "已保留"):
            p.switch("off", "", False)
        self.assertEqual(p.CONFIG.read_bytes(), self.original)
        self.assertIn("custom", p.OVERRIDE.read_text())
        self.assertFalse(p.BACKUP.exists())
        self.assertEqual(self.restarts, 0)

    def test_bad_urls_are_rejected_and_configured_credentials_are_not_printed(self):
        for value in ("0", "99999", "file:///tmp/proxy", "http://user:password@localhost:7897", "host:33/path"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                self.proxy.proxy_url(value)
        self.proxy.show({"HTTPSProxy": "http://user:password@localhost:7897"})
        self.assertIn("http://localhost:7897", self.output.getvalue())
        self.assertNotIn("password", self.output.getvalue())


if __name__ == "__main__":
    unittest.main()
