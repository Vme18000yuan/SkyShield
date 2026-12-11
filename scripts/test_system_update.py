import contextlib
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
import urllib.error
from unittest.mock import patch

import release_source

SPEC = importlib.util.spec_from_file_location("system_update", Path(__file__).with_name("system-update.py"))
updater = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(updater)


class ScriptUpdateTests(unittest.TestCase):
    def test_compose_preserves_local_data_mounts_across_upgrade(self):
        override = self.root / ".local/compose.local.yaml"
        override.parent.mkdir(exist_ok=True)
        override.write_text("services: {}\n")
        for base_only in (False, True):
            args = updater.compose(base_only=base_only)
            self.assertEqual(args[-2:], ["-f", override])

    def setUp(self):
        work = self.enterContext(tempfile.TemporaryDirectory(prefix="skyshield-update-test-"))
        self.root = Path(work) / "deployment"
        self.remote = Path(work) / "publisher"
        self.remote.mkdir()
        self.git(self.remote, "init", "--quiet", "--initial-branch=main")
        self.git(self.remote, "config", "user.email", "fixture@example.com")
        self.git(self.remote, "config", "user.name", "Test Publisher")
        (self.remote / ".gitignore").write_text("/.local/\n", encoding="utf-8")
        self.before = self.commit("old")
        self.released = self.commit("released")
        self.git(self.remote, "tag", "-a", "v2026.11.19", "-m", "Official release")
        self.ahead = self.commit("unreleased")
        self.git(Path(work), "clone", "--quiet", str(self.remote), str(self.root))
        self.git(self.root, "checkout", "--quiet", "--detach", self.before)
        self.enterContext(patch.object(updater, "ROOT", self.root))
        self.enterContext(patch.object(updater, "REPOSITORY", str(self.remote)))
        self.enterContext(patch.object(updater, "import_deployment", return_value=SimpleNamespace(
            settings=lambda _root: {"SKYSHIELD_INHERIT_HOST_NETWORK": "0"}, PROXY_KEYS=(),
        )))
        self.enterContext(patch.object(release_source, "fetch", return_value=json.dumps({
            "tag_name": "v2026.11.19", "draft": False, "prerelease": False, "target_commitish": "main",
        }).encode()))
        self.running = self.enterContext(patch.object(updater, "current_revision", return_value=self.before))
        self.enterContext(contextlib.redirect_stdout(io.StringIO()))

    def git(self, cwd, *args):
        return subprocess.check_output(["git", "-C", cwd, *args], text=True, stderr=subprocess.PIPE).strip()

    def commit(self, version):
        (self.remote / "version").write_text(version, encoding="utf-8")
        self.git(self.remote, "add", ".")
        self.git(self.remote, "commit", "--quiet", "-m", version)
        return self.git(self.remote, "rev-parse", "HEAD")

    def use_mode(self, mode):
        self.enterContext(patch.object(updater, "MODE", mode))
        self.enterContext(patch.object(updater, "STATE", updater.state_path(mode)))

    def test_local_upgrade_uses_published_tag_and_hands_off_after_backup(self):
        self.use_mode("local")
        events = []
        real_command = updater.command

        def command(args, **settings):
            if args[0] in ("pnpm", "bash"):
                self.assertEqual(self.git(self.root, "rev-parse", "HEAD"), self.released)
                self.assertEqual(settings["env"]["SKYSHIELD_UPDATE_REVISION"], self.released)
                self.assertEqual(settings["env"]["SKYSHIELD_UPDATER_CHILD"], "1")
                events.append(args[0])
                return ""
            return real_command(args, **settings)

        with (patch.object(updater, "preflight"), patch.object(updater, "ensure_idle"),
              patch.object(updater, "stop_applications", side_effect=lambda _log: events.append("stop")),
              patch.object(updater, "backup_database", side_effect=lambda _folder, _log: events.append("backup")),
              patch.object(updater, "verify_runtime", side_effect=lambda _target, _log: events.append("verify")),
              patch.object(updater, "command", side_effect=command), patch.object(updater, "published_images") as images):
            updater.upgrade(True)
            images.assert_not_called()
        self.assertEqual(events, ["stop", "backup", "pnpm", "bash", "verify"])
        self.assertEqual(self.git(self.root, "rev-parse", "HEAD"), self.released)
        self.assertEqual(updater.read_json(updater.STATE / "installed.json")["revision"], self.released)
        self.assertEqual(updater.read_json(updater.STATE / "operation.json")["status"], "succeeded")
        self.assertFalse((updater.STATE / "socket/maintenance").exists())

    def test_docker_upgrade_pins_all_images_before_starting(self):
        self.use_mode("docker")
        images = {name: f"docker.io/solder110/skyshield-{name}@sha256:{index:064x}"
                  for index, name in enumerate(updater.COMPONENTS, 1)}
        events = []
        available = set()
        real_command = updater.command

        def command(args, **settings):
            if args[:2] == ["docker", "pull"]:
                events.append(("pull", args[-1]))
                available.add(args[-1])
                return ""
            if args[:3] == ["docker", "image", "inspect"]:
                if args[-1] not in available:
                    raise RuntimeError("image is not cached")
                return json.dumps([{"Os": "linux", "Architecture": "amd64", "Config": {
                    "Labels": {"org.opencontainers.image.revision": self.released},
                }}])
            if args[0] == "bash":
                self.assertEqual(self.git(self.root, "rev-parse", "HEAD"), self.released)
                self.assertEqual(settings["env"]["SKYSHIELD_IMAGE_TAG"], "sha-" + self.released[:12])
                self.assertEqual(settings["env"]["SKYSHIELD_UPDATER_IMAGES_READY"], "1")
                overlay = updater.read_json(updater.STATE / "compose.release.json")["services"]
                for name, image in images.items():
                    self.assertEqual(overlay[name]["image"], image)
                self.assertEqual(overlay["migrate"]["image"], images["bootstrap"])
                events.append("start")
                return ""
            return real_command(args, **settings)

        with (patch.object(updater, "preflight"), patch.object(updater, "ensure_idle"),
              patch.object(updater, "prepare_runtime_images"),
              patch.object(updater, "published_images", return_value=images),
              patch.object(updater, "stop_applications", side_effect=lambda _log: events.append("stop")),
              patch.object(updater, "backup_database", side_effect=lambda _folder, _log: events.append("backup")),
              patch.object(updater, "verify_runtime"), patch.object(updater, "command", side_effect=command)):
            updater.upgrade(True)
        self.assertEqual(events, [("pull", image) for image in images.values()] + ["stop", "backup", "start"])

    def test_cached_immutable_image_does_not_contact_registry_again(self):
        with patch.object(updater, "command", return_value="[]") as command:
            updater.ensure_image("example.test/runtime@sha256:" + "a" * 64, None)
        self.assertEqual(command.call_count, 1)
        self.assertEqual(command.call_args.args[0][:3], ["docker", "image", "inspect"])

    def test_dependency_download_failure_happens_before_service_stop(self):
        self.use_mode("docker")
        with (patch.object(updater, "preflight"), patch.object(updater, "prepare_images"),
              patch.object(updater, "prepare_runtime_images", side_effect=RuntimeError("dependency unavailable")),
              patch.object(updater, "stop_applications") as stop):
            with self.assertRaisesRegex(RuntimeError, "未进入停机阶段"):
                updater.upgrade(True)
            stop.assert_not_called()
        self.assertEqual(self.git(self.root, "rev-parse", "HEAD"), self.before)
        self.assertEqual(updater.read_json(updater.STATE / "operation.json")["status"], "failed")

    def test_missing_docker_images_leave_source_and_services_available(self):
        self.use_mode("docker")
        with (patch.object(updater, "preflight"),
              patch.object(updater, "published_images", side_effect=RuntimeError("镜像未发布")),
              patch.object(updater, "stop_applications") as stop):
            with self.assertRaisesRegex(RuntimeError, "未进入停机阶段"):
                updater.upgrade(True)
            stop.assert_not_called()
        self.assertEqual(self.git(self.root, "rev-parse", "HEAD"), self.before)
        self.assertEqual(updater.read_json(updater.STATE / "operation.json")["status"], "failed")

    def test_running_version_newer_than_release_is_not_downgraded(self):
        self.use_mode("local")
        self.running.return_value = self.ahead
        with patch.object(updater, "install") as install:
            with self.assertRaisesRegex(RuntimeError, "已领先发布版本"):
                updater.upgrade(True)
            install.assert_not_called()

    def test_current_release_does_not_require_discarding_unpublished_edits(self):
        self.use_mode("local")
        self.running.return_value = self.released
        (self.root / "version").write_text("unpublished changes")
        with patch.object(updater, "install") as install:
            updater.upgrade(True)
            install.assert_not_called()
        self.assertEqual((self.root / "version").read_text(), "unpublished changes")

    def test_new_release_still_refuses_to_overwrite_unpublished_edits(self):
        self.use_mode("local")
        (self.root / "version").write_text("unpublished changes")
        with patch.object(updater, "install") as install:
            with self.assertRaisesRegex(RuntimeError, "未提交修改"):
                updater.upgrade(True)
            install.assert_not_called()

    def test_post_stop_failure_requires_explicit_recovery(self):
        self.use_mode("local")
        with (patch.object(updater, "preflight"), patch.object(updater, "ensure_idle"),
              patch.object(updater, "stop_applications"),
              patch.object(updater, "backup_database", side_effect=RuntimeError("备份失败"))):
            with self.assertRaisesRegex(RuntimeError, "按文档恢复"):
                updater.upgrade(True)
        self.assertEqual(updater.read_json(updater.STATE / "operation.json")["status"], "needs_recovery")
        self.assertFalse((updater.STATE / "socket/maintenance").exists())
        with self.assertRaisesRegex(RuntimeError, "上一次升级需要恢复"):
            updater.upgrade(True)
        updater.acknowledge_recovery()
        self.assertEqual(updater.read_json(updater.STATE / "operation.json")["status"], "failed")

    def test_first_local_version_keeps_recovery_in_its_original_directory(self):
        self.use_mode("local")
        legacy = updater.state_path("docker")
        (legacy / "socket").mkdir(parents=True)
        updater.private_json(legacy / "daemon.json", {"mode": "local"})
        updater.private_json(legacy / "operation.json", {"status": "needs_recovery", "id": "previous-local"})
        marker = legacy / "socket/maintenance"
        marker.touch()
        with self.assertRaisesRegex(RuntimeError, "上一次升级需要恢复"):
            updater.upgrade(True)
        updater.acknowledge_recovery()
        self.assertEqual(updater.read_json(legacy / "operation.json")["status"], "failed")
        self.assertFalse(marker.exists())
        self.assertFalse((updater.STATE / "operation.json").exists())

    def test_pruned_bootstrap_container_does_not_block_current_revision(self):
        self.use_mode("docker")
        rev = self.before
        info = {"Config": {"Labels": {"org.opencontainers.image.revision": rev}}, "Image": "sha256:img"}
        self.running.stop()
        with (patch.object(updater, "container", return_value=info),
              patch.object(updater, "optional_container", return_value=None)):
            self.assertEqual(updater.current_revision(), rev)

    def test_socket_puller_streams_and_records_logs_for_updater(self):
        from test_deploy_pull import MockDockerSocket
        self.use_mode("docker")
        updater.STATE.mkdir(parents=True, exist_ok=True)
        sock_path = self.root / "docker.sock"
        img_cached = "docker.io/solder110/skyshield-nginx@sha256:" + "1" * 64
        img_pull = "docker.io/solder110/skyshield-server@sha256:" + "2" * 64
        log_buf = io.BytesIO()
        with MockDockerSocket(sock_path, cached=[img_cached]) as mock:
            with patch.dict(os.environ, {
                "SKYSHIELD_DOCKER_SOCK_INTERNAL": str(sock_path),
                "SKYSHIELD_PULL_BACKEND": "auto",
                "SKYSHIELD_PULL_PROGRESS": "plain",
                "SKYSHIELD_PULL_IDLE_TIMEOUT": "2",
                "SKYSHIELD_PULL_ATTEMPTS": "2",
            }):
                updater.pull_images_with_progress([("nginx", img_cached), ("server", img_pull)], "应用镜像", log_buf)
            self.assertNotIn(img_cached, mock.pull_counts)
            self.assertEqual(mock.pull_counts[img_pull], 1)
        log_text = log_buf.getvalue().decode("utf-8")
        self.assertIn("CACHED " + img_cached, log_text)
        self.assertIn("DONE " + img_pull, log_text)

    def test_release_source_supports_custom_registry_with_bearer_auth(self):
        rev = "b" * 40
        config_bytes = json.dumps({
            "os": "linux",
            "architecture": "amd64",
            "config": {"Labels": {"org.opencontainers.image.revision": rev}},
        }).encode("utf-8")
        config_digest = "sha256:" + hashlib.sha256(config_bytes).hexdigest()
        manifest_bytes = json.dumps({"config": {"digest": config_digest}}).encode("utf-8")
        manifest_digest = "sha256:" + hashlib.sha256(manifest_bytes).hexdigest()

        def fake_fetch(url, *, accept, token=None, redirect_host=None):
            if url.endswith("/manifests/sha-" + rev[:12]) and not token:
                raise urllib.error.HTTPError(
                    url, 401, "Unauthorized",
                    {"WWW-Authenticate": 'Bearer realm="https://auth.mirror.example/token",service="mirror",scope="repository:team/skyshield-server:pull"'},
                    None,
                )
            if url.startswith("https://auth.mirror.example/token"):
                return json.dumps({"token": "tok-123"}).encode("utf-8")
            if url.endswith("/manifests/sha-" + rev[:12]) and token == "tok-123":
                return manifest_bytes
            if url.endswith("/blobs/" + config_digest) and token == "tok-123":
                return config_bytes
            raise AssertionError(f"unexpected url: {url}")

        with patch.object(release_source, "fetch", side_effect=fake_fetch):
            ref = release_source.published_image("server", rev, registry="mirror.example/team")
        self.assertEqual(ref, f"mirror.example/team/skyshield-server@{manifest_digest}")

    def test_probe_nginx_ready_respects_health_and_detects_unreachable_port(self):
        self.assertTrue(updater.probe_nginx_ready({"State": {"Health": {"Status": "healthy"}}}))
        self.assertFalse(updater.probe_nginx_ready({"State": {"Health": {"Status": "unhealthy"}}}))
        # Unreachable loopback port fails readiness cleanly instead of blindly passing.
        self.assertFalse(updater.probe_nginx_ready({
            "State": {"Running": True},
            "HostConfig": {"PortBindings": {"443/tcp": [{"HostIp": "127.0.0.1", "HostPort": "1"}]}},
        }))


if __name__ == "__main__":
    unittest.main()
