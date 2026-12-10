import importlib.util
import contextlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parent.parent


def module(name, filename):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / filename)
    value = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(value)
    return value


portable = module("portable_update", "portable-update.py")
updater = module("portable_system_update", "system-update.py")


class PortableUpdateTests(unittest.TestCase):
    def test_unspecified_bind_address_is_omitted_for_compose(self):
        server = {"Config": {"Env": []}, "HostConfig": {"PortBindings": {"8899/tcp": [{"HostIp": "", "HostPort": "8899"}]}}, "NetworkSettings": {"Networks": {}}}
        nginx = {"HostConfig": {"PortBindings": {}}}
        self.assertEqual(portable.saved_configuration(server, nginx)["ports"]["server"], [{"target": 8899, "published": "8899", "protocol": "tcp"}])

    def test_first_upgrade_sets_and_cleans_marker_on_running_old_container(self):
        info = {"Id": "old-server", "State": {"Running": True}, "Mounts": []}
        with patch.object(updater, "container", return_value=info), patch.object(updater, "STATE", Path("/state")), patch.object(updater, "command") as command:
            with contextlib.ExitStack() as cleanup:
                updater.bridge_portable_maintenance(None, cleanup)
                self.assertEqual(command.call_count, 2)
                self.assertEqual(command.call_args.args[0][-1], "old-server:/run/skyshield-updater/maintenance")
            self.assertEqual(command.call_args.args[0][-3:], ["rm", "-f", "/run/skyshield-updater/maintenance"])

    def test_existing_readonly_state_mount_uses_shared_marker(self):
        info = {"Id": "server", "State": {"Running": True}, "Mounts": [{"Name": "tianqiong_update_state", "Destination": "/run/skyshield-updater"}]}
        with patch.object(updater, "container", return_value=info), patch.object(updater, "command") as command, contextlib.ExitStack() as cleanup:
            updater.bridge_portable_maintenance(None, cleanup)
            command.assert_not_called()

    def test_first_status_works_before_managed_checkout_exists(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            docker = root / "docker"
            docker.write_text('''#!/usr/bin/env python3
import json, sys
if sys.argv[1] == "ps":
    print(sys.argv[-1].split("=")[-1])
else:
    service = sys.argv[-1]
    mounts = {"server": [("/run/secrets", "tianqiong_secrets"), ("/opt/lunafox", "lunafox_data"), ("/opt/skyshield/firmware", "tianqiong_firmware_data")], "postgres": [("/run/secrets", "tianqiong_secrets"), ("/var/lib/postgresql/data", "tianqiong_postgres_data")], "nginx": [("/etc/nginx/ssl", "tianqiong_ssl")]}
    print(json.dumps([{"Id": service, "Config": {"Labels": {"com.docker.compose.project": "tianqiong", "com.docker.compose.service": service, "org.skyshield.deployment": "portable"}}, "HostConfig": {"NetworkMode": "bridge"}, "Mounts": [{"Type": "volume", "Destination": path, "Name": name} for path, name in mounts[service]]}]))
''')
            docker.chmod(0o755)
            output = io.StringIO()
            with patch.object(portable, "STATE", root), patch.object(sys, "argv", ["portable-update.py", "status"]), patch.dict(os.environ, {"PATH": str(root) + ":" + os.environ["PATH"]}), contextlib.redirect_stdout(output):
                self.assertEqual(portable.main(), 0)
            self.assertIsNone(json.loads(output.getvalue())["installed"])
            self.assertFalse((root / "source").exists())

    def test_configuration_keeps_published_ports_proxies_and_external_mcp_networks(self):
        server = {"Id": "id", "Config": {"Env": ["PUBLIC_PORT=3443", "HTTPS_PROXY=http://proxy:8080", "DB_PASSWORD=fixture-do-not-copy"]}, "HostConfig": {"PortBindings": {"8899/tcp": [{"HostIp": "127.0.0.1", "HostPort": "18899"}]}}, "NetworkSettings": {"Networks": {"tianqiong_default": {}, "afrog_private": {"Aliases": ["server", "id"]}}}}
        nginx = {"HostConfig": {"PortBindings": {"443/tcp": [{"HostIp": "0.0.0.0", "HostPort": "3443"}]}}}
        result = portable.saved_configuration(server, nginx)
        self.assertEqual(result["environment"], {"PUBLIC_PORT": "3443", "HTTPS_PROXY": "http://proxy:8080"})
        self.assertEqual(result["ports"]["nginx"][0]["published"], "3443")
        self.assertEqual(result["extraNetworks"], {"afrog_private": ["server"]})

    def test_render_replaces_ports_and_pins_every_bootstrap_and_worker_reference(self):
        with tempfile.TemporaryDirectory() as directory:
            state = Path(directory)
            images = {name: "docker.io/solder110/skyshield-" + name + "@sha256:" + "a" * 64 for name in ["server", "frontend", "bootstrap", "nginx", "firmware-worker"]}
            spec = {"services": {name: {"environment": {}, "image": "old", "ports": [{"target": 443, "published": "8443"}]} for name in ["server", "frontend", "bootstrap", "init", "migrate", "cert-init", "volume-preflight", "nginx", "firmware-worker"]}}
            retained = {"environment": {"PUBLIC_PORT": "3443"}, "ports": {"nginx": [{"target": 443, "published": "3443"}]}, "extraNetworks": {"afrog_private": ["server"]}}
            with patch.object(updater, "STATE", state), patch.object(updater, "PORTABLE_CONFIG", retained), patch.object(updater, "command", return_value=json.dumps(spec)):
                updater.prepare_portable_runtime({"tag": "v0.1.3", "images": images}, None)
            rendered = json.loads((state / "compose.runtime.json").read_text())
            self.assertEqual(rendered["services"]["nginx"]["ports"], retained["ports"]["nginx"])
            for name in ["init", "migrate", "cert-init", "volume-preflight", "bootstrap"]:
                self.assertEqual(rendered["services"][name]["image"], images["bootstrap"])
            self.assertEqual(rendered["services"]["server"]["environment"]["SKYSHIELD_FIRMWARE_WORKER_IMAGE"], images["firmware-worker"])
            self.assertTrue(rendered["networks"]["afrog_private"]["external"])
            self.assertEqual((state / "compose.runtime.json").stat().st_mode & 0o777, 0o600)

    def test_downloaded_launcher_routes_to_container_without_host_python_or_source(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            launcher = root / "update.sh"
            shutil.copy2(ROOT / "update.sh", launcher)
            docker = root / "docker"
            docker.write_text('#!/bin/sh\ncase "$1" in ps) echo fixture-server ;; inspect) echo portable ;; image) exit 0 ;; pull) printf "%s\\n" "$*" > "$CALL_LOG.pull" ;; run) printf "%s\\n" "$*" > "$CALL_LOG" ;; *) exit 90 ;; esac\n')
            docker.chmod(0o755)
            env = dict(os.environ, PATH=str(root) + ":" + os.environ["PATH"], CALL_LOG=str(root / "call"))
            for args, should_pull in [(["--mode", "docker", "--confirm"], True), (["status"], False)]:
                (root / "call.pull").unlink(missing_ok=True)
                result = subprocess.run(["sh", str(launcher), *args], env=env, cwd=root, text=True, capture_output=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                call = (root / "call").read_text()
                self.assertIn("--pull never", call)
                self.assertEqual((root / "call.pull").exists(), should_pull)
                if should_pull:
                    self.assertIn("pull --quiet", (root / "call.pull").read_text())
                self.assertIn("/usr/local/lib/skyshield/scripts/portable-update.py", call)
                self.assertIn("tianqiong_update_state", call)


if __name__ == "__main__":
    unittest.main()
