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

    def test_configuration_scopes_legacy_proxy_to_bootstrap_and_keeps_ports_and_networks(self):
        server = {
            "Id": "id",
            "Config": {
                "Env": [
                    "PUBLIC_PORT=3443",
                    "HTTPS_PROXY=http://proxy:8080",
                    "TIANQIONG_AI_SANDBOX_FALLBACK=compat",
                    "ENGINE_INSTALL_REGISTRY=mirror.corp.local",
                    "DB_PASSWORD=fixture-do-not-copy",
                ],
            },
            "HostConfig": {"PortBindings": {"8899/tcp": [{"HostIp": "127.0.0.1", "HostPort": "18899"}]}},
            "NetworkSettings": {"Networks": {"tianqiong_default": {}, "afrog_private": {"Aliases": ["server", "id"]}}},
        }
        nginx = {"HostConfig": {"PortBindings": {"443/tcp": [{"HostIp": "0.0.0.0", "HostPort": "3443"}]}}}
        result = portable.saved_configuration(server, nginx)
        self.assertEqual(
            result["environment"],
            {
                "PUBLIC_PORT": "3443",
                "TIANQIONG_AI_SANDBOX_FALLBACK": "compat",
                "ENGINE_INSTALL_REGISTRY": "mirror.corp.local",
            },
        )
        self.assertEqual(result["bootstrapEnvironment"], {"HTTPS_PROXY": "http://proxy:8080"})
        self.assertEqual(result["ports"]["nginx"][0]["published"], "3443")
        self.assertEqual(result["extraNetworks"], {"afrog_private": ["server"]})

    def test_configuration_retains_bootstrap_proxy_when_server_runs_direct(self):
        server = {"Config": {"Env": ["HTTP_PROXY=", "HTTPS_PROXY=", "https_proxy="]},
                  "HostConfig": {"PortBindings": {}}, "NetworkSettings": {"Networks": {}}}
        nginx = {"HostConfig": {"PortBindings": {}}}
        bootstrap = {"Config": {"Env": ["HTTP_PROXY=http://init-proxy:8080", "HTTPS_PROXY=http://init-proxy:8080",
                                         "NO_PROXY=postgres,localhost", "DB_PASSWORD=fixture-do-not-copy"]}}
        retained = portable.saved_configuration(server, nginx, bootstrap=bootstrap)
        self.assertEqual(retained["environment"], {})
        self.assertEqual(retained["bootstrapEnvironment"], {
            "HTTP_PROXY": "http://init-proxy:8080", "HTTPS_PROXY": "http://init-proxy:8080",
            "https_proxy": "", "NO_PROXY": "postgres,localhost",
        })

    def test_render_keeps_initialization_proxy_out_of_every_resident_service(self):
        for retained in (
            {"environment": {"HTTPS_PROXY": "http://init-proxy:8080"}},
            {"environment": {}, "bootstrapEnvironment": {"HTTPS_PROXY": "http://init-proxy:8080"}},
        ):
            with self.subTest(retained=retained), tempfile.TemporaryDirectory() as directory:
                state = Path(directory)
                spec = {"services": {name: {"image": "fixture:1", "environment": {"https_proxy": "http://old-proxy:8080"}}
                                     for name in ("server", "bootstrap", "migrate", "frontend", "agent", "nginx", "redis")}}
                with (patch.object(updater, "STATE", state), patch.object(updater, "PORTABLE_CONFIG", retained),
                      patch.object(updater, "docker_server_major", return_value=26),
                      patch.object(updater, "command", return_value=json.dumps(spec))):
                    updater.prepare_portable_runtime({"tag": "v0.1.4", "images": {}}, None)
                rendered = json.loads((state / "compose.runtime.json").read_text())
                self.assertEqual(rendered["services"]["bootstrap"]["environment"]["HTTPS_PROXY"], "http://init-proxy:8080")
                for name, service in rendered["services"].items():
                    if name != "bootstrap":
                        for key in updater.PORTABLE_PROXY_KEYS:
                            self.assertEqual(service["environment"][key], "", (name, key))

    def test_upgrade_resolves_local_proxy_after_postgres_is_ready_without_persisting_its_ip(self):
        for proxy in ("http://127.0.0.1:7897", "http://localhost:7897", "http://[::1]:7897", "http://proxy:3128", ""):
            with self.subTest(proxy=proxy), tempfile.TemporaryDirectory() as directory:
                state = Path(directory)
                saved = state / "compose.runtime.json"
                spec = {"services": {
                    "bootstrap": {"networks": {"default": None}, "environment": {"HTTPS_PROXY": proxy, "DB_HOST": "postgres"}},
                    "server": {"networks": {"default": None}, "environment": {"HTTPS_PROXY": ""}},
                    "postgres": {"networks": {"default": None}},
                }}
                saved.write_text(json.dumps(spec))
                launches = []

                def launch(args, **kwargs):
                    self.assertIn("--wait", args)
                    self.assertEqual(args[args.index("--pull") + 1], "never")
                    launches.append((args[-1], json.loads(Path(args[args.index("-f") + 1]).read_text())))

                def inspect(service):
                    self.assertEqual(service, "postgres")
                    self.assertEqual(launches, [("postgres", spec)])
                    return {"NetworkSettings": {"Networks": {"tianqiong_default": {"IPAddress": "172.22.0.7"}}}}

                with patch.object(updater, "PORTABLE", True), patch.object(updater, "STATE", state), \
                        patch.object(updater, "command", side_effect=launch), patch.object(updater, "container", side_effect=inspect):
                    updater.start_portable_runtime(None)
                self.assertEqual(json.loads(saved.read_text()), spec)
                if proxy in ("", "http://proxy:3128"):
                    self.assertEqual([item[1] for item in launches], [spec])
                    continue
                self.assertEqual(len(launches), 2)
                actual = launches[-1][1]["services"]
                self.assertEqual(actual["bootstrap"]["network_mode"], "host")
                self.assertNotIn("networks", actual["bootstrap"])
                self.assertEqual(actual["bootstrap"]["environment"], {"HTTPS_PROXY": proxy, "DB_HOST": "172.22.0.7"})
                self.assertEqual(actual["server"], spec["services"]["server"])
                self.assertEqual(actual["postgres"], spec["services"]["postgres"])

    def test_render_replaces_ports_and_pins_every_bootstrap_and_worker_reference(self):
        with tempfile.TemporaryDirectory() as directory:
            state = Path(directory)
            images = {name: "docker.io/solder110/skyshield-" + name + "@sha256:" + "a" * 64 for name in ["server", "frontend", "bootstrap", "nginx", "firmware-worker"]}
            spec = {"services": {name: {"environment": {}, "image": "old", "ports": [{"target": 443, "published": "8443"}]} for name in ["server", "frontend", "bootstrap", "init", "migrate", "cert-init", "volume-preflight", "nginx", "agent", "firmware-worker"]}}
            retained = {
                "environment": {"PUBLIC_PORT": "3443", "TIANQIONG_AI_SANDBOX_FALLBACK": "compat", "ENGINE_INSTALL_REGISTRY": "mirror.corp.local"},
                "ports": {"nginx": [{"target": 443, "published": "3443"}]},
                "extraNetworks": {"afrog_private": ["server"]},
            }
            with patch.object(updater, "STATE", state), patch.object(updater, "PORTABLE_CONFIG", retained), patch.object(updater, "command", return_value=json.dumps(spec)):
                updater.prepare_portable_runtime({"tag": "v0.1.3", "images": images}, None)
            rendered = json.loads((state / "compose.runtime.json").read_text())
            self.assertEqual(rendered["services"]["nginx"]["ports"], retained["ports"]["nginx"])
            for name in ["init", "migrate", "cert-init", "volume-preflight", "bootstrap"]:
                self.assertEqual(rendered["services"][name]["image"], images["bootstrap"])
            self.assertEqual(rendered["services"]["server"]["environment"]["SKYSHIELD_FIRMWARE_WORKER_IMAGE"], images["firmware-worker"])
            self.assertEqual(rendered["services"]["server"]["environment"]["TIANQIONG_AI_SANDBOX_FALLBACK"], "compat")
            self.assertEqual(rendered["services"]["agent"]["environment"]["ENGINE_INSTALL_REGISTRY"], "mirror.corp.local")
            self.assertTrue(rendered["networks"]["afrog_private"]["external"])
            self.assertTrue(any(v.get("volume", {}).get("subpath") == "source/.local/updater/socket" for v in rendered["services"]["server"].get("volumes", [])))
            self.assertEqual((state / "compose.runtime.json").stat().st_mode & 0o777, 0o600)

    def test_docker_24_skips_volume_subpath_in_portable_runtime(self):
        with tempfile.TemporaryDirectory() as directory:
            state = Path(directory)
            images = {name: "docker.io/solder110/skyshield-" + name + "@sha256:" + "a" * 64 for name in ["server", "frontend", "bootstrap", "nginx", "firmware-worker"]}
            spec = {"services": {name: {"environment": {}, "image": "old"} for name in ["server", "frontend", "bootstrap", "init", "migrate", "cert-init", "volume-preflight", "nginx", "agent", "firmware-worker"]}}
            with (patch.object(updater, "STATE", state), patch.object(updater, "PORTABLE_CONFIG", {}),
                  patch.object(updater, "docker_server_major", return_value=24),
                  patch.object(updater, "command", return_value=json.dumps(spec)),
                  contextlib.redirect_stdout(io.StringIO())):
                updater.prepare_portable_runtime({"tag": "v0.1.4", "images": images}, None)
            rendered = json.loads((state / "compose.runtime.json").read_text())
            self.assertNotIn("update_state", rendered.get("volumes", {}))
            self.assertFalse(any("subpath" in (v.get("volume") or {}) for v in rendered["services"]["server"].get("volumes", [])))

    def test_status_and_acknowledge_recovery_work_when_containers_are_missing(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            state_dir = root / "source" / ".local" / "updater"
            (state_dir / "socket").mkdir(parents=True)
            (root / "source" / ".git").mkdir()
            (state_dir / "operation.json").write_text(json.dumps({
                "id": "broken-op",
                "mode": "docker",
                "status": "needs_recovery",
                "message": "interrupted mid-cutover",
                "updatedAt": "2026-12-11T00:00:00+00:00",
            }))
            marker = state_dir / "socket" / "maintenance"
            marker.write_text('{"operationId":"broken-op"}')
            docker = root / "docker"
            # Simulate all containers missing (docker ps returns empty).
            docker.write_text('#!/bin/sh\ncase "$1" in ps) exit 0 ;; *) exit 1 ;; esac\n')
            docker.chmod(0o755)
            env = {"PATH": str(root) + ":" + os.environ["PATH"]}

            out_status = io.StringIO()
            with patch.object(portable, "STATE", root), patch.object(sys, "argv", ["portable-update.py", "status"]), patch.dict(os.environ, env), contextlib.redirect_stdout(out_status):
                self.assertEqual(portable.main(), 0)
            payload = json.loads(out_status.getvalue())
            self.assertEqual(payload["operation"]["status"], "needs_recovery")

            out_ack = io.StringIO()
            with patch.object(portable, "STATE", root), patch.object(sys, "argv", ["portable-update.py", "acknowledge-recovery", "--confirm"]), patch.dict(os.environ, env), contextlib.redirect_stdout(out_ack):
                self.assertEqual(portable.main(), 0)
            self.assertIn("已解除恢复锁定", out_ack.getvalue())
            self.assertEqual(json.loads((state_dir / "operation.json").read_text())["status"], "failed")
            self.assertFalse(marker.exists())

    def test_portable_prepare_images_skips_firmware_worker_when_not_installed_and_honors_flag(self):
        rev = "a" * 40
        core_images = {name: f"docker.io/solder110/skyshield-{name}@sha256:{i:064x}" for i, name in enumerate(updater.COMPONENTS, 1)}
        fw_image = f"docker.io/solder110/skyshield-firmware-worker@sha256:{'f' * 64}"

        def fake_inspect(args, **_kw):
            if args[:3] == ["docker", "image", "inspect"]:
                return json.dumps([{"Os": "linux", "Architecture": "amd64", "Config": {"Labels": {"org.opencontainers.image.revision": rev}}}])
            return ""

        # Auto mode with no local firmware-worker: resolves digest but does NOT pull firmware-worker.
        pulled = []
        target = {"revision": rev, "images": {}}
        with (patch.object(updater, "PORTABLE", True), patch.object(updater, "FIRMWARE_POLICY", None),
              patch.object(updater, "docker_server_major", return_value=27),
              patch.object(updater, "has_local_firmware_worker", return_value=False),
              patch.object(updater, "published_images", return_value=dict(core_images)),
              patch.object(updater, "published_image", return_value=fw_image),
              patch.object(updater, "pull_images_with_progress", side_effect=lambda items, *_a, **_k: pulled.extend(items)),
              patch.object(updater, "command", side_effect=fake_inspect),
              contextlib.redirect_stdout(io.StringIO())):
            updater.prepare_images(target, None)
        self.assertEqual(target["images"]["firmware-worker"], fw_image)
        self.assertNotIn("firmware-worker", target["requiredImages"])
        self.assertEqual([n for n, _ in pulled], list(updater.COMPONENTS))

        # Explicit --with-firmware pulls firmware-worker as well.
        pulled.clear()
        target2 = {"revision": rev, "images": {}}
        with (patch.object(updater, "PORTABLE", True), patch.object(updater, "FIRMWARE_POLICY", True),
              patch.object(updater, "docker_server_major", return_value=27),
              patch.object(updater, "published_images", return_value=dict(core_images)),
              patch.object(updater, "published_image", return_value=fw_image),
              patch.object(updater, "pull_images_with_progress", side_effect=lambda items, *_a, **_k: pulled.extend(items)),
              patch.object(updater, "command", side_effect=fake_inspect),
              contextlib.redirect_stdout(io.StringIO())):
            updater.prepare_images(target2, None)
        self.assertIn("firmware-worker", target2["requiredImages"])
        self.assertIn("firmware-worker", [n for n, _ in pulled])

        # Explicit --with-firmware on Docker 24 fails with a clear message.
        with (patch.object(updater, "PORTABLE", True), patch.object(updater, "FIRMWARE_POLICY", True),
              patch.object(updater, "docker_server_major", return_value=24)):
            with self.assertRaisesRegex(RuntimeError, "Docker Engine 26"):
                updater.should_pull_firmware()

    def test_downloaded_launcher_routes_to_container_without_host_python_or_source(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            launcher = root / "update.sh"
            shutil.copy2(ROOT / "update.sh", launcher)
            docker = root / "docker"
            docker.write_text('''#!/bin/sh
case "$1" in
  --version) echo "${FAKE_DOCKER_VERSION:-Docker version 27.5.1, build abc}" ;;
  info)
    if [ "${FAKE_INFO_PERM_DENIED:-0}" = 1 ]; then
      echo "permission denied while trying to connect to the Docker daemon socket" >&2
      exit 1
    fi
    echo "Server Version: 27.5.1"
    ;;
  volume)
    if [ "${FAKE_UPDATE_VOL:-0}" = 1 ] && [ "$2" = inspect ] && [ "$3" = tianqiong_update_state ]; then
      echo '[{"Name":"tianqiong_update_state"}]'
      exit 0
    fi
    exit 1
    ;;
  ps)
    if [ "${FAKE_MISSING_SERVER:-0}" = 1 ]; then exit 0; fi
    echo fixture-server
    ;;
  inspect) echo portable ;;
  image)
    if [ "$2" = inspect ] && [ "$3" = --format ]; then
      echo "docker.io/solder110/skyshield-bootstrap@sha256:1234567890"
    fi
    exit 0
    ;;
  pull)
    printf "%s\\n" "$*" >> "$CALL_LOG.pull"
    if [ "${FAKE_PULL_FAIL:-}" = always ] || { [ "${FAKE_PULL_FAIL:-}" = once ] && [ "$(wc -l < "$CALL_LOG.pull")" -eq 1 ]; }; then
      echo "registry: EOF" >&2
      exit 42
    fi
    ;;
  run) printf "%s\\n" "$*" > "$CALL_LOG" ;;
  *) exit 90 ;;
esac
''')
            docker.chmod(0o755)
            clean_env = {
                k: v for k, v in os.environ.items()
                if k not in ("HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy", "SKYSHIELD_HTTP_PROXY", "SKYSHIELD_HTTPS_PROXY")
            }
            env = dict(
                clean_env,
                PATH=str(root) + ":" + os.environ["PATH"],
                CALL_LOG=str(root / "call"),
                https_proxy="http://lower-proxy:8080",
                SKYSHIELD_IMAGE_REGISTRY="mirror.example.com/team",
            )
            for args, should_pull in [(["--mode", "docker", "--confirm"], True), (["status"], False)]:
                (root / "call.pull").unlink(missing_ok=True)
                result = subprocess.run(["sh", str(launcher), *args], env=env, cwd=root, text=True, capture_output=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                call = (root / "call").read_text()
                self.assertIn("--pull never", call)
                self.assertIn("--security-opt label=disable", call)
                self.assertIn("HTTPS_PROXY=http://lower-proxy:8080", call)
                self.assertIn("https_proxy=http://lower-proxy:8080", call)
                self.assertIn("SKYSHIELD_IMAGE_REGISTRY=mirror.example.com/team", call)
                self.assertIn("mirror.example.com/team/skyshield-bootstrap:latest", call)
                self.assertEqual((root / "call.pull").exists(), should_pull)
                if should_pull:
                    self.assertIn("pull --quiet", (root / "call.pull").read_text())
                self.assertIn("/usr/local/lib/skyshield/scripts/portable-update.py", call)
                self.assertIn("tianqiong_update_state", call)

            # TTY progress mode shows live docker pull progress (no --quiet).
            (root / "call.pull").unlink(missing_ok=True)
            res_tty = subprocess.run(
                ["sh", str(launcher), "--mode", "docker", "--confirm"],
                env=dict(env, SKYSHIELD_PULL_PROGRESS="tty"), cwd=root, text=True, capture_output=True,
            )
            self.assertEqual(res_tty.returncode, 0, res_tty.stderr)
            self.assertFalse((root / "call.pull").read_text().startswith("pull --quiet"))

            # A transient EOF must not cancel the upgrade; a terminal failure must
            # not run a stale helper or lose the original pull exit code.
            for mode, expected in (("once", 0), ("always", 42)):
                with self.subTest(pull_failure=mode):
                    (root / "call.pull").unlink(missing_ok=True)
                    (root / "call").unlink(missing_ok=True)
                    result = subprocess.run(
                        ["sh", str(launcher), "--mode", "docker", "--confirm"],
                        env=dict(env, FAKE_PULL_FAIL=mode, SKYSHIELD_PULL_ATTEMPTS="2"),
                        cwd=root, text=True, capture_output=True, timeout=10,
                    )
                    self.assertEqual(result.returncode, expected, result.stderr)
                    self.assertEqual(len((root / "call.pull").read_text().splitlines()), 2)
                    self.assertEqual((root / "call").exists(), expected == 0)
                    if expected:
                        self.assertIn("尚未开始升级", result.stderr)

            # Recovery fallback: missing server container still routes via tianqiong_update_state volume.
            res_rec = subprocess.run(
                ["sh", str(launcher), "acknowledge-recovery", "--confirm"],
                env=dict(env, FAKE_MISSING_SERVER="1", FAKE_UPDATE_VOL="1"), cwd=root, text=True, capture_output=True,
            )
            self.assertEqual(res_rec.returncode, 0, res_rec.stderr)
            self.assertIn("acknowledge-recovery --confirm", (root / "call").read_text())

            # Permission denied gives clear guidance instead of misleading "No portable Docker deployment".
            res_perm = subprocess.run(
                ["sh", str(launcher), "status"],
                env=dict(env, FAKE_INFO_PERM_DENIED="1"), cwd=root, text=True, capture_output=True,
            )
            self.assertEqual(res_perm.returncode, 1)
            self.assertIn("Permission denied accessing Docker daemon", res_perm.stderr)

            # Podman shim is rejected cleanly.
            res_podman = subprocess.run(
                ["sh", str(launcher), "--mode", "docker", "status"],
                env=dict(env, FAKE_DOCKER_VERSION="podman version 4.9.3"), cwd=root, text=True, capture_output=True,
            )
            self.assertEqual(res_podman.returncode, 1)
            self.assertIn("Podman CLI shim detected", res_podman.stderr)

            # Interactive EOF (Ctrl+D) cancels cleanly with exit code 0 instead of crashing under set -eu.
            import pty
            master_fd, slave_fd = pty.openpty()
            try:
                proc = subprocess.Popen(
                    ["sh", str(launcher), "--mode", "docker"],
                    env=env, cwd=root, stdin=slave_fd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
                )
                os.close(slave_fd)
                slave_fd = None
                os.write(master_fd, b"\x04")
                out, err = proc.communicate(timeout=10)
            finally:
                os.close(master_fd)
                if slave_fd is not None:
                    os.close(slave_fd)
            self.assertEqual(proc.returncode, 0, err)
            self.assertIn("Cancelled.", out)


if __name__ == "__main__":
    unittest.main()
