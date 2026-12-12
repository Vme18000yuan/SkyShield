"""Exercise the standalone deployer's cross-distro preflight, real-time socket
puller, and compose fallback supervision without a real Docker daemon."""
import http.server
import json
import os
from pathlib import Path
import shutil
import socketserver
import subprocess
import tempfile
import threading
import time
import unittest
import urllib.parse

ROOT = Path(__file__).resolve().parent.parent
SCRIPT = ROOT / 'deploy.sh'
PULLER = ROOT / 'scripts' / 'deploy-pull.py'

FAKE_DOCKER = r'''#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$FAKE_STATE/calls"
case "$1" in
  --version)
    echo "${FAKE_DOCKER_CLI_VERSION:-Docker version 27.5.1, build 1234567}"
    ;;
  info)
    if [ "${FAKE_INFO_FAIL:-0}" = 1 ]; then
      echo "permission denied while trying to connect to the Docker daemon socket" >&2
      exit 1
    fi
    echo "Server Version: ${FAKE_SERVER_VERSION:-27.5.1}"
    ;;
  image) [ "${FAKE_IMAGE_MISSING:-0}" != 1 ] ;;
  pull) printf '%s\n' "$*" >> "$FAKE_STATE/helper-pull" ;;
  run)
    cat > "$FAKE_STATE/launcher-script"
    ;;
  version)
    case "$*" in *Server.Os*) echo "${FAKE_ARCH:-linux/amd64}" ;; *) echo "${FAKE_SERVER_VERSION:-27.5.1}" ;; esac
    ;;
  volume)
    if [ "${FAKE_UPDATE_STATE_EXISTS:-0}" = 1 ] && [ "${2:-}" = inspect ] && [ "${3:-}" = tianqiong_update_state ]; then
      echo '[{"Name":"tianqiong_update_state"}]'
      exit 0
    fi
    exit 1
    ;;
  ps)
    if [ -n "${FAKE_SERVER_ID:-}" ]; then echo "$FAKE_SERVER_ID"; fi
    ;;
  inspect)
    case "$*" in
      *NetworkSettings.Networks*) echo "${FAKE_DB_IP-172.30.0.5}"; exit 0 ;;
    esac
    if [ -n "${FAKE_SERVER_FW_IMAGE:-}" ]; then echo "SKYSHIELD_FIRMWARE_WORKER_IMAGE=$FAKE_SERVER_FW_IMAGE"; fi
    ;;
  compose)
    case " $* " in
      *' config --services '*)
        echo 'bootstrap server frontend agent nginx postgres redis loki migrate init cert-init volume-preflight firmware-worker'
        ;;
      *' config --format json '*)
        printf '{"services":{"bootstrap":{"image":"fixture:1","environment":{"HTTP_PROXY":"%s","DB_HOST":"postgres"},"networks":{"default":null}},"server":{"image":"fixture:1","environment":{"HTTP_PROXY":"","HTTPS_PROXY":""},"networks":{"default":null}}}}\n' "${FAKE_BOOTSTRAP_PROXY:-}"
        ;;
      *' config --images '*)
        if [ "${FAKE_CONFIG_IMAGES:-}" != "" ]; then
          printf '%s\n' "$FAKE_CONFIG_IMAGES"
        fi
        ;;
      *' up -d '*)
        case " $* " in
          *' postgres '*) exit "${FAKE_DB_UP_EXIT:-0}" ;;
        esac
        for arg in "$@"; do
          case "$arg" in
            /tmp/skyshield-bootstrap-network.*) cp "$arg" "$FAKE_STATE/runtime-compose.json" ;;
          esac
        done
        if [ "${FAKE_UP_EXIT:-0}" != 0 ]; then
          echo 'service "bootstrap" did not complete successfully: exit 1' >&2
          exit "$FAKE_UP_EXIT"
        fi
        echo 'compose completed'
        ;;
      *' ps --all '*)
        if [ "${FAKE_DIAGNOSTICS_FAIL:-0}" = 1 ]; then exit 17; fi
        echo 'tianqiong-bootstrap-1  Exited (1)'
        ;;
      *' ps --quiet postgres '*) echo "${FAKE_DB_ID-postgres-fixture}" ;;
      *' logs --no-color '*)
        if [ "${FAKE_DIAGNOSTICS_FAIL:-0}" = 1 ]; then exit 18; fi
        echo 'bootstrap | load Sigstore trusted root: Get "https://tuf-repo-cdn.sigstore.dev/15.root.json": EOF'
        ;;
      *' pull '*)
        case " $* " in *' firmware-worker '*) phase=firmware ;; *) phase=application ;; esac
        printf '%s\n' "$phase" >> "$FAKE_STATE/pulls"
        if [ "$FAKE_MODE" = stall ] && [ "$phase" = application ] && [ ! -f "$FAKE_STATE/stalled" ]; then
          : > "$FAKE_STATE/stalled"
          echo 'Downloading first layer'
          sleep 90 &
          echo "$!" > "$FAKE_STATE/child-pid"
          wait "$!"
        fi
        if [ "$FAKE_MODE" = fail ]; then
          echo 'registry unavailable' >&2
          exit 42
        fi
        if [ "$FAKE_MODE" = progress ] && [ "$phase" = application ]; then
          n=0
          while [ "$n" -lt 6 ]; do
            echo "Downloading chunk $n"
            sleep 0.5
            n=$((n + 1))
          done
        fi
        if [ "$FAKE_MODE" = burst ] && [ "$phase" = application ]; then
          n=0
          while [ "$n" -lt 400 ]; do
            echo "layer-$n Downloading [====>] 10MB/100MB"
            n=$((n + 1))
          done
          sleep 2
        fi
        if [ "$FAKE_MODE" = delayed ] && [ "$phase" = application ]; then sleep 3; fi
        echo "$phase Pulled"
        ;;
      *) echo 'compose completed' ;;
    esac
    ;;
  *) exit 90 ;;
esac
'''


class _ThreadingUnixHTTPServer(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    daemon_threads = True
    allow_reuse_address = True


class MockDockerSocket:
    """In-process Unix-socket HTTP server mimicking Docker Engine /images APIs."""

    def __init__(self, sock_path, *, cached=(), stall_once=(), fail_always=(), slow_ticks=0, progress_gap=0):
        self.sock_path = str(sock_path)
        self.cached = set(cached)
        self.stall_once = set(stall_once)
        self.fail_always = set(fail_always)
        self.slow_ticks = slow_ticks
        self.progress_gap = progress_gap
        self.pull_counts = {}
        self.stalled_done = set()
        self.lock = threading.Lock()
        self._server = None
        self._thread = None

    def __enter__(self):
        parent = self

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, _fmt, *_args):
                pass

            def do_GET(self):
                self.close_connection = True
                if self.path.startswith("/images/") and self.path.endswith("/json"):
                    ref = urllib.parse.unquote(self.path[len("/images/"):-len("/json")])
                    code = 200 if ref in parent.cached else 404
                    body = b'{"Id":"sha256:cached"}' if code == 200 else b'{"message":"no such image"}'
                    self.send_response(code)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Content-Length", str(len(body)))
                    self.end_headers()
                    self.wfile.write(body)
                    return
                self.send_response(404)
                self.send_header("Content-Length", "0")
                self.end_headers()

            def do_POST(self):
                self.close_connection = True
                parsed = urllib.parse.urlsplit(self.path)
                if parsed.path != "/images/create":
                    self.send_response(404)
                    self.send_header("Content-Length", "0")
                    self.end_headers()
                    return
                qs = urllib.parse.parse_qs(parsed.query)
                from_img = qs.get("fromImage", [""])[0]
                tag = qs.get("tag", [""])[0]
                ref = f"{from_img}:{tag}" if tag else from_img
                with parent.lock:
                    parent.pull_counts[ref] = parent.pull_counts.get(ref, 0) + 1
                    should_stall = ref in parent.stall_once and ref not in parent.stalled_done
                    if should_stall:
                        parent.stalled_done.add(ref)

                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Transfer-Encoding", "chunked")
                self.end_headers()

                def send_event(obj):
                    raw = (json.dumps(obj) + "\n").encode("utf-8")
                    self.wfile.write(f"{len(raw):x}\r\n".encode("ascii") + raw + b"\r\n")
                    self.wfile.flush()

                try:
                    if ref in parent.fail_always:
                        send_event({"error": "manifest unknown"})
                    elif should_stall:
                        send_event({"id": "aaa111", "status": "Downloading", "progressDetail": {"current": 1024 * 1024, "total": 10 * 1024 * 1024}})
                        time.sleep(5.0)
                    else:
                        if parent.progress_gap:
                            send_event({"id": "layer01", "status": "Waiting"})
                            time.sleep(parent.progress_gap)
                        total = 20 * 1024 * 1024
                        steps = max(4, parent.slow_ticks)
                        for idx in range(1, steps + 1):
                            send_event({
                                "id": "layer01",
                                "status": "Downloading",
                                "progressDetail": {"current": int(total * idx / steps), "total": total},
                            })
                            time.sleep(0.15 if parent.slow_ticks else 0.03)
                        send_event({"id": "layer01", "status": "Download complete", "progressDetail": {}})
                        send_event({"id": "layer01", "status": "Extracting", "progressDetail": {"current": total // 2, "total": total}})
                        time.sleep(0.03)
                        send_event({"id": "layer01", "status": "Pull complete", "progressDetail": {}})
                        send_event({"status": f"Status: Downloaded newer image for {ref}"})
                    self.wfile.write(b"0\r\n\r\n")
                    self.wfile.flush()
                except (BrokenPipeError, ConnectionResetError, OSError):
                    pass

        self._server = _ThreadingUnixHTTPServer(self.sock_path, Handler)
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)
        self._thread.start()
        return self

    def __exit__(self, *_exc):
        if self._server:
            self._server.shutdown()
            self._server.server_close()


class DeployPullTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix='skyshield-deploy-test-')
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.bin = self.root / 'bin'
        self.bin.mkdir()
        docker = self.bin / 'docker'
        docker.write_text(FAKE_DOCKER)
        docker.chmod(0o755)
        self.env = dict(
            os.environ,
            PATH=f'{self.bin}:{os.environ["PATH"]}',
            FAKE_STATE=str(self.root),
            FAKE_MODE='success',
            SKYSHIELD_RELEASE_RUNTIME='1',
            SKYSHIELD_PULL_BACKEND='compose',
            SKYSHIELD_PULL_IDLE_TIMEOUT='2',
            SKYSHIELD_DEPLOY_LOG_DIR=str(self.root / 'logs'),
            SKYSHIELD_PULL_PROGRESS='plain',
            SKYSHIELD_PULL_ATTEMPTS='1',
            SKYSHIELD_PREPULL_FIRMWARE='0',
            SKYSHIELD_AUTO_PROXY='0',
        )

    def run_runtime(self, mode='success', args=('up',), **settings):
        env = dict(self.env, FAKE_MODE=mode, **settings)
        return subprocess.run(
            ['/bin/sh', str(SCRIPT), *args],
            env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=25,
        )

    def lines(self, name):
        path = self.root / name
        return path.read_text().splitlines() if path.exists() else []

    def test_default_up_skips_firmware_for_fast_first_install(self):
        result = self.run_runtime('success')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(self.lines('pulls'), ['application'])
        self.assertIn('./deploy.sh pull-firmware', result.stdout)
        self.assertFalse((self.root / 'runtime-compose.json').exists())

    def test_local_initialization_proxy_uses_host_network_only_for_bootstrap(self):
        for proxy in ('http://127.0.0.1:7897', 'http://fixture:password@localhost:7897', 'http://[::1]:7897'):
            with self.subTest(proxy=proxy):
                result = self.run_runtime(FAKE_BOOTSTRAP_PROXY=proxy)
                self.assertEqual(result.returncode, 0, result.stdout)
                spec = json.loads((self.root / 'runtime-compose.json').read_text())
                bootstrap = spec['services']['bootstrap']
                self.assertEqual(bootstrap['network_mode'], 'host')
                self.assertNotIn('networks', bootstrap)
                self.assertEqual(bootstrap['environment']['DB_HOST'], '172.30.0.5')
                self.assertEqual(bootstrap['environment']['HTTP_PROXY'], proxy)
                self.assertNotIn('network_mode', spec['services']['server'])
                self.assertEqual(spec['services']['server']['environment']['HTTP_PROXY'], '')
                self.assertNotIn('fixture:password', result.stdout)
                calls = self.lines('calls')
                db_start = next(i for i, line in enumerate(calls) if ' up -d ' in f' {line} ' and line.endswith(' postgres'))
                bootstrap_start = next(i for i, line in enumerate(calls) if ' up -d ' in f' {line} ' and 'skyshield-bootstrap-network.' in line)
                self.assertLess(db_start, bootstrap_start)

    def test_local_proxy_does_not_start_application_when_database_setup_fails(self):
        result = self.run_runtime(FAKE_BOOTSTRAP_PROXY='http://localhost:7897', FAKE_DB_UP_EXIT='23')
        self.assertEqual(result.returncode, 23, result.stdout)
        self.assertNotIn('is ready:', result.stdout)
        self.assertFalse((self.root / 'runtime-compose.json').exists())

    def test_nonlocal_initialization_proxy_keeps_bridge_network(self):
        result = self.run_runtime(FAKE_BOOTSTRAP_PROXY='http://proxy.example:7897')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertFalse((self.root / 'runtime-compose.json').exists())

    def test_launcher_discovers_desktop_proxy_and_respects_explicit_disable(self):
        gsettings = self.bin / 'gsettings'
        gsettings.write_text('''#!/bin/sh
case "$*" in
  *' mode') echo "'manual'" ;;
  *' use-authentication') echo false ;;
  *' host') echo "'127.0.0.1'" ;;
  *' port') echo 7897 ;;
esac
''')
        gsettings.chmod(0o755)
        proxy_keys = ('HTTP_PROXY', 'HTTPS_PROXY', 'http_proxy', 'https_proxy',
                      'SKYSHIELD_HTTP_PROXY', 'SKYSHIELD_HTTPS_PROXY')
        env = {key: value for key, value in self.env.items() if key not in proxy_keys}
        env.update(SKYSHIELD_RELEASE_RUNTIME='0', SKYSHIELD_AUTO_PROXY='1')
        result = subprocess.run(['/bin/sh', str(SCRIPT), 'up'], env=env, text=True, capture_output=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('desktop proxy', result.stderr)
        run = next(line for line in self.lines('calls') if line.startswith('run '))
        self.assertIn('SKYSHIELD_HTTP_PROXY=http://127.0.0.1:7897', run)
        self.assertIn('SKYSHIELD_PROXY_CONFIGURED=1', run)

        (self.root / 'calls').unlink()
        env.update(SKYSHIELD_HTTP_PROXY='', SKYSHIELD_HTTPS_PROXY='')
        result = subprocess.run(['/bin/sh', str(SCRIPT), 'up'], env=env, text=True, capture_output=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn('desktop proxy', result.stderr)
        run = next(line for line in self.lines('calls') if line.startswith('run '))
        self.assertNotIn('127.0.0.1:7897', run)

    def test_with_firmware_flag_and_pull_firmware_action_pull_worker(self):
        result = self.run_runtime('success', args=('up', '--with-firmware'))
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(self.lines('pulls'), ['application', 'firmware'])

        (self.root / 'pulls').unlink()
        result2 = self.run_runtime('success', args=('pull-firmware',))
        self.assertEqual(result2.returncode, 0, result2.stdout)
        self.assertEqual(self.lines('pulls'), ['firmware'])

    def test_cross_distro_docker_version_policy(self):
        # Docker 26/27 (Kali/Debian/CentOS/Rocky) works for both core and firmware.
        res26 = self.run_runtime('success', args=('up', '--with-firmware'), FAKE_SERVER_VERSION='26.1.4')
        self.assertEqual(res26.returncode, 0, res26.stdout)

        # Docker 24/25 works for core install with a warning about firmware.
        res24 = self.run_runtime('success', args=('up',), FAKE_SERVER_VERSION='24.0.9')
        self.assertEqual(res24.returncode, 0, res24.stdout)
        self.assertIn('Firmware Workbench requires Docker Engine 26+', res24.stdout)

        # Docker 24/25 rejects explicit --with-firmware cleanly.
        res24_fw = self.run_runtime('success', args=('up', '--with-firmware'), FAKE_SERVER_VERSION='24.0.9')
        self.assertEqual(res24_fw.returncode, 1, res24_fw.stdout)
        self.assertIn('Docker Engine 26 or newer is required', res24_fw.stdout)

        # Docker < 24 is rejected cleanly.
        res20 = self.run_runtime('success', args=('up',), FAKE_SERVER_VERSION='20.10.24')
        self.assertEqual(res20.returncode, 1, res20.stdout)
        self.assertIn('Docker Engine 24 or newer is required', res20.stdout)

    def test_stalled_pull_retries_and_stops_its_child_process(self):
        result = self.run_runtime(
            'stall', args=('up', '--with-firmware'),
            SKYSHIELD_PULL_IDLE_TIMEOUT='1', SKYSHIELD_PULL_ATTEMPTS='2',
        )
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('No pull output for 1 seconds', result.stdout)
        self.assertEqual(self.lines('pulls'), ['application', 'application', 'firmware'])
        self.assertTrue(any(' up -d ' in f' {line} ' for line in self.lines('calls')))
        pid = int((self.root / 'child-pid').read_text())
        state = Path(f'/proc/{pid}/stat')
        for _ in range(20):
            if not state.exists() or state.read_text().split()[2] == 'Z':
                break
            time.sleep(0.05)
        else:
            self.fail(f'stalled Docker child {pid} survived the retry')

    def test_active_slow_pull_is_not_interrupted(self):
        result = self.run_runtime('progress')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertNotIn('No pull output', result.stdout)
        self.assertEqual(self.lines('pulls'), ['application'])
        logs = ''.join(p.read_text() for p in (self.root / 'logs').glob('pull.*/progress'))
        self.assertIn('Downloading chunk 5', logs)

    def test_plain_output_is_bounded_and_full_download_log_is_retained(self):
        result = self.run_runtime('burst', SKYSHIELD_PULL_IDLE_TIMEOUT='0')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertLess(len(result.stdout.splitlines()), 18)
        self.assertNotIn('\x1b', result.stdout)
        self.assertNotIn('\r', result.stdout)
        logs = ''.join(p.read_text() for p in (self.root / 'logs').glob('pull.*/progress'))
        self.assertIn('layer-399 Downloading', logs)
        self.assertTrue(any('--ansi never --progress plain' in call for call in self.lines('calls')))

    def test_tty_summary_stays_on_one_line_and_keeps_real_layer_bytes(self):
        result = self.run_runtime('burst', SKYSHIELD_PULL_PROGRESS='tty', SKYSHIELD_PULL_IDLE_TIMEOUT='0', COLUMNS='100')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('\x1b[2K', result.stdout)
        self.assertIn('10MB/100MB', result.stdout)
        self.assertLess(result.stdout.count('Downloading'), 4)

    def test_raw_output_can_be_selected_for_diagnostics(self):
        result = self.run_runtime('burst', SKYSHIELD_PULL_PROGRESS='raw', SKYSHIELD_PULL_IDLE_TIMEOUT='0')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('layer-399 Downloading', result.stdout)

    def test_failed_pull_stops_before_starting_services(self):
        result = self.run_runtime('fail', SKYSHIELD_PULL_ATTEMPTS='2')
        self.assertEqual(result.returncode, 42, result.stdout)
        self.assertIn('failed after 2 attempts', result.stdout)
        self.assertEqual(self.lines('pulls'), ['application', 'application'])
        self.assertFalse(any(' up -d ' in f' {line} ' for line in self.lines('calls')))

    def test_failed_startup_shows_container_error_and_keeps_exit_status(self):
        result = self.run_runtime(FAKE_UP_EXIT='42')
        self.assertEqual(result.returncode, 42, result.stdout)
        self.assertIn('tianqiong-bootstrap-1  Exited (1)', result.stdout)
        self.assertIn('load Sigstore trusted root:', result.stdout)
        self.assertIn('SKYSHIELD_HTTPS_PROXY', result.stdout)
        self.assertIn('Hints (not additional errors;', result.stdout)
        self.assertIn('./deploy.sh logs bootstrap', result.stdout)
        self.assertNotIn('is ready:', result.stdout)
        self.assertEqual(sum(' up -d ' in f' {call} ' for call in self.lines('calls')), 1)

    def test_unavailable_diagnostics_do_not_mask_startup_failure(self):
        result = self.run_runtime(FAKE_UP_EXIT='42', FAKE_DIAGNOSTICS_FAIL='1')
        self.assertEqual(result.returncode, 42, result.stdout)
        self.assertIn('./deploy.sh logs bootstrap', result.stdout)
        self.assertNotIn('is ready:', result.stdout)

    def test_idle_timeout_can_be_disabled(self):
        result = self.run_runtime('delayed', SKYSHIELD_PULL_IDLE_TIMEOUT='0')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertNotIn('No pull output', result.stdout)
        self.assertEqual(self.lines('pulls'), ['application'])

    def test_invalid_limits_fail_before_docker_is_called(self):
        for key, value in [
            ('SKYSHIELD_PULL_IDLE_TIMEOUT', '-1'),
            ('SKYSHIELD_PULL_IDLE_TIMEOUT', '9999999999999999999999999'),
            ('SKYSHIELD_PULL_ATTEMPTS', '0'),
            ('SKYSHIELD_PULL_ATTEMPTS', '21'),
            ('SKYSHIELD_PULL_CONCURRENCY', '0'),
            ('SKYSHIELD_PULL_CONCURRENCY', '7'),
        ]:
            with self.subTest(key=key, value=value):
                result = self.run_runtime(**{key: value})
                self.assertEqual(result.returncode, 2, result.stdout)
                self.assertEqual(self.lines('calls'), [])

    def test_standalone_launcher_passes_selinux_label_disable_and_options(self):
        standalone = self.root / 'deploy.sh'
        shutil.copyfile(SCRIPT, standalone)
        standalone.chmod(0o755)
        env = dict(
            self.env,
            SKYSHIELD_RELEASE_RUNTIME='0',
            SKYSHIELD_PULL_IDLE_TIMEOUT='123',
            SKYSHIELD_PULL_ATTEMPTS='4',
            SKYSHIELD_PULL_CONCURRENCY='3',
            SKYSHIELD_IMAGE_REGISTRY='mirror.example.com/skyshield',
        )
        result = subprocess.run(
            [str(standalone), 'status'], env=env, cwd=self.root,
            text=True, capture_output=True, timeout=10,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.root / 'launcher-script').read_text(), standalone.read_text())
        call = next(line for line in self.lines('calls') if line.startswith('run '))
        self.assertIn('--security-opt label=disable', call)
        self.assertIn('SKYSHIELD_PULL_IDLE_TIMEOUT=123', call)
        self.assertIn('SKYSHIELD_PULL_ATTEMPTS=4', call)
        self.assertIn('SKYSHIELD_PULL_CONCURRENCY=3', call)
        self.assertIn('SKYSHIELD_IMAGE_REGISTRY=mirror.example.com/skyshield', call)
        self.assertIn('mirror.example.com/skyshield/skyshield-bootstrap:', call)
        self.assertTrue(call.endswith(' -s -- status'), call)

    def test_first_helper_download_shows_live_progress_in_tty_and_quiet_in_plain(self):
        # TTY mode shows live native docker pull progress (no --quiet).
        env_tty = dict(self.env, SKYSHIELD_RELEASE_RUNTIME='0', FAKE_IMAGE_MISSING='1', SKYSHIELD_PULL_PROGRESS='tty')
        res_tty = subprocess.run(['/bin/sh', str(SCRIPT), 'status'], env=env_tty, text=True, capture_output=True, timeout=10)
        self.assertEqual(res_tty.returncode, 0, res_tty.stderr)
        self.assertFalse(self.lines('helper-pull')[0].startswith('pull --quiet '))

        # Plain (non-TTY/CI) mode keeps --quiet to avoid ANSI noise in log files.
        (self.root / 'helper-pull').unlink()
        env_plain = dict(self.env, SKYSHIELD_RELEASE_RUNTIME='0', FAKE_IMAGE_MISSING='1', SKYSHIELD_PULL_PROGRESS='plain')
        res_plain = subprocess.run(['/bin/sh', str(SCRIPT), 'status'], env=env_plain, text=True, capture_output=True, timeout=10)
        self.assertEqual(res_plain.returncode, 0, res_plain.stderr)
        self.assertTrue(self.lines('helper-pull')[0].startswith('pull --quiet '))

    def test_podman_shim_and_daemon_permission_errors_give_clear_guidance(self):
        env_podman = dict(self.env, SKYSHIELD_RELEASE_RUNTIME='0', FAKE_DOCKER_CLI_VERSION='podman version 4.9.3')
        res_podman = subprocess.run(['/bin/sh', str(SCRIPT), 'up'], env=env_podman, text=True, capture_output=True, timeout=10)
        self.assertEqual(res_podman.returncode, 1)
        self.assertIn('Podman CLI shim detected', res_podman.stderr)

        env_perm = dict(self.env, SKYSHIELD_RELEASE_RUNTIME='0', FAKE_INFO_FAIL='1')
        res_perm = subprocess.run(['/bin/sh', str(SCRIPT), 'up'], env=env_perm, text=True, capture_output=True, timeout=10)
        self.assertEqual(res_perm.returncode, 1)
        self.assertIn('Permission denied accessing Docker daemon', res_perm.stderr)

    def test_updater_managed_runtime_compose_is_reused_without_downgrade(self):
        # Host launcher detects existing tianqiong_update_state volume, mounts it read-only,
        # and bypasses the first-install firmware prompt.
        launcher_env = {k: v for k, v in self.env.items() if k not in ('SKYSHIELD_PREPULL_FIRMWARE', 'CI')}
        launcher_env.update(
            SKYSHIELD_RELEASE_RUNTIME='0',
            FAKE_UPDATE_STATE_EXISTS='1',
            FAKE_IMAGE_MISSING='1',
            SKYSHIELD_FORCE_PROMPT='1',
        )
        res_host = subprocess.run(
            ['/bin/sh', str(SCRIPT), 'up'], env=launcher_env, input='',
            text=True, capture_output=True, timeout=10,
        )
        self.assertEqual(res_host.returncode, 0, res_host.stderr)
        self.assertNotIn('是否同时预下载固件安全分析镜像', res_host.stderr)
        run_call = next(line for line in self.lines('calls') if line.startswith('run '))
        self.assertIn('source=tianqiong_update_state,target=/var/lib/skyshield-update,readonly', run_call)

        # Runtime detects compose.runtime.json and preserves upgraded version & endpoint instead of reverting to v0.1.3.
        state_dir = self.root / 'update-state'
        updater_dir = state_dir / 'source' / '.local' / 'updater'
        updater_dir.mkdir(parents=True)
        runtime_compose = updater_dir / 'compose.runtime.json'
        runtime_compose.write_text(json.dumps({
            'services': {
                'server': {'environment': {'PUBLIC_HOST': 'asm.corp.local', 'PUBLIC_PORT': '3443'}},
            },
        }))
        (updater_dir / 'installed.json').write_text(json.dumps({'version': '0.2.0'}))
        (self.root / 'calls').unlink()
        res_rt = self.run_runtime(
            'success', args=('up',),
            SKYSHIELD_UPDATE_STATE_DIR=str(state_dir),
        )
        self.assertEqual(res_rt.returncode, 0, res_rt.stdout)
        self.assertIn('Detected updater-managed deployment', res_rt.stdout)
        self.assertIn('SkyShield v0.2.0 is ready: https://asm.corp.local:3443', res_rt.stdout)
        self.assertTrue(any(f'-f {runtime_compose}' in call for call in self.lines('calls')))

    def test_interactive_firmware_prompt_choices_and_bypass_conditions(self):
        base_env = {k: v for k, v in self.env.items() if k not in ('SKYSHIELD_PREPULL_FIRMWARE', 'CI')}
        base_env.update(SKYSHIELD_RELEASE_RUNTIME='0', FAKE_IMAGE_MISSING='1', SKYSHIELD_FORCE_PROMPT='1')

        # Answering "y" enables firmware prepull.
        res_yes = subprocess.run(
            ['/bin/sh', str(SCRIPT), 'up'], env=base_env, input='y\n',
            text=True, capture_output=True, timeout=10,
        )
        self.assertEqual(res_yes.returncode, 0, res_yes.stderr)
        self.assertIn('是否同时预下载固件安全分析镜像', res_yes.stderr)
        call_yes = next(line for line in self.lines('calls') if line.startswith('run '))
        self.assertIn('SKYSHIELD_PREPULL_FIRMWARE=1', call_yes)

        # Pressing Enter (default N) skips firmware prepull.
        (self.root / 'calls').unlink()
        res_default = subprocess.run(
            ['/bin/sh', str(SCRIPT), 'up'], env=base_env, input='\n',
            text=True, capture_output=True, timeout=10,
        )
        self.assertEqual(res_default.returncode, 0, res_default.stderr)
        self.assertIn('是否同时预下载固件安全分析镜像', res_default.stderr)
        call_default = next(line for line in self.lines('calls') if line.startswith('run '))
        self.assertIn('SKYSHIELD_PREPULL_FIRMWARE=0', call_default)

        # Explicit --with-firmware bypasses prompt cleanly.
        (self.root / 'calls').unlink()
        res_flag = subprocess.run(
            ['/bin/sh', str(SCRIPT), 'up', '--with-firmware'], env=base_env, input='',
            text=True, capture_output=True, timeout=10,
        )
        self.assertEqual(res_flag.returncode, 0, res_flag.stderr)
        self.assertNotIn('是否同时预下载固件安全分析镜像', res_flag.stderr)
        call_flag = next(line for line in self.lines('calls') if line.startswith('run '))
        self.assertIn('SKYSHIELD_PREPULL_FIRMWARE=1', call_flag)

        # Non-install action (status) never prompts.
        (self.root / 'calls').unlink()
        res_status = subprocess.run(
            ['/bin/sh', str(SCRIPT), 'status'], env=base_env, input='',
            text=True, capture_output=True, timeout=10,
        )
        self.assertEqual(res_status.returncode, 0, res_status.stderr)
        self.assertNotIn('是否同时预下载固件安全分析镜像', res_status.stderr)

        # Already cached firmware image skips prompt.
        (self.root / 'calls').unlink()
        cached_env = dict(base_env, FAKE_IMAGE_MISSING='0')
        res_cached = subprocess.run(
            ['/bin/sh', str(SCRIPT), 'up'], env=cached_env, input='',
            text=True, capture_output=True, timeout=10,
        )
        self.assertEqual(res_cached.returncode, 0, res_cached.stderr)
        self.assertNotIn('是否同时预下载固件安全分析镜像', res_cached.stderr)

    def test_realtime_socket_puller_streams_bytes_skips_cached_and_retries_only_stalled_image(self):
        sock_path = self.root / 'docker.sock'
        images_file = self.root / 'images.txt'
        log_file = self.root / 'socket-pull.log'
        img_cached = 'docker.io/library/redis@sha256:' + '1' * 64
        img_ok = 'docker.io/solder110/skyshield-frontend:v0.1.3'
        img_stall = 'docker.io/solder110/skyshield-server:v0.1.3'
        images_file.write_text('\n'.join([img_cached, img_ok, img_stall]) + '\n')

        with MockDockerSocket(sock_path, cached=[img_cached], stall_once=[img_stall]) as mock:
            res = subprocess.run(
                [
                    'python3', str(PULLER),
                    '--socket', str(sock_path),
                    '--images-file', str(images_file),
                    '--label', 'application images',
                    '--progress', 'tty',
                    '--width', '120',
                    '--concurrency', '2',
                    '--attempts', '2',
                    '--idle-timeout', '1',
                    '--retry-delay', '0.1',
                    '--log-file', str(log_file),
                ],
                text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=20,
            )
            self.assertEqual(res.returncode, 0, res.stdout)
            # Cached image was never pulled; healthy image pulled exactly once; stalled image retried once.
            self.assertNotIn(img_cached, mock.pull_counts)
            self.assertEqual(mock.pull_counts[img_ok], 1)
            self.assertEqual(mock.pull_counts[img_stall], 2)
            self.assertIn('(cached)', res.stdout)
            self.assertIn('skyshield-frontend:v0.1.3 (20.0MB,', res.stdout)
            self.assertIn('skyshield-server:v0.1.3 (20.0MB,', res.stdout)
            self.assertIn('no download progress for 1s', res.stdout)
            log_text = log_file.read_text()
            self.assertIn('CACHED ' + img_cached, log_text)
            self.assertIn('DONE ' + img_stall, log_text)

    def test_quiet_progress_stream_survives_one_second_poll(self):
        image = 'example.test/slow:1'
        images_file = self.root / 'images.txt'
        images_file.write_text(image + '\n')
        for entry in ('deploy', 'helper'):
            sock_path = self.root / f'{entry}.sock'
            with self.subTest(entry=entry), MockDockerSocket(sock_path, progress_gap=1.3) as mock:
                if entry == 'deploy':
                    result = self.run_runtime(
                        args=('pull',), SKYSHIELD_PULL_BACKEND='auto',
                        SKYSHIELD_DOCKER_SOCK_INTERNAL=str(sock_path),
                        SKYSHIELD_PULL_IDLE_TIMEOUT='3', FAKE_CONFIG_IMAGES=image,
                    )
                else:
                    result = subprocess.run(
                        ['python3', str(PULLER), '--socket', str(sock_path),
                         '--images-file', str(images_file), '--attempts', '1', '--idle-timeout', '0'],
                        text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=8,
                    )
                self.assertEqual(result.returncode, 0, result.stdout)
                self.assertIn('slow:1 (20.0MB,', result.stdout)
                self.assertEqual(mock.pull_counts, {image: 1})

    def test_deploy_inline_socket_puller_works_end_to_end_with_unix_socket(self):
        sock_path = self.root / 'docker-inline.sock'
        img1 = 'docker.io/solder110/skyshield-nginx:v0.1.3'
        img2 = 'docker.io/solder110/skyshield-frontend:v0.1.3'
        with MockDockerSocket(sock_path, cached=[img1], slow_ticks=8) as mock:
            result = self.run_runtime(
                'success',
                args=('pull',),
                SKYSHIELD_PULL_BACKEND='auto',
                SKYSHIELD_DOCKER_SOCK_INTERNAL=str(sock_path),
                SKYSHIELD_PULL_PROGRESS='tty',
                SKYSHIELD_PULL_IDLE_TIMEOUT='1',
                FAKE_CONFIG_IMAGES=f'{img1}\n{img2}\n{img1}',
            )
            self.assertEqual(result.returncode, 0, result.stdout)
            # Deduplicated: img1 checked as cached, img2 pulled once with slow ticks without false timeout.
            self.assertNotIn(img1, mock.pull_counts)
            self.assertEqual(mock.pull_counts[img2], 1)
            self.assertIn('(cached)', result.stdout)
            self.assertIn('skyshield-frontend:v0.1.3', result.stdout)
            self.assertNotIn('no download progress', result.stdout)

    def test_termination_stops_the_active_pull(self):
        env = dict(self.env, FAKE_MODE='stall', SKYSHIELD_PULL_IDLE_TIMEOUT='30')
        process = subprocess.Popen(
            ['/bin/sh', str(SCRIPT), 'up'], env=env,
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
        )
        try:
            pid_file = self.root / 'child-pid'
            deadline = time.monotonic() + 5
            while not pid_file.exists() and time.monotonic() < deadline:
                time.sleep(0.05)
            self.assertTrue(pid_file.exists(), 'fake pull did not start')
            process.terminate()
            output, _ = process.communicate(timeout=5)
            self.assertEqual(process.returncode, 143, output)
            state = Path(f'/proc/{int(pid_file.read_text())}/stat')
            self.assertTrue(not state.exists() or state.read_text().split()[2] == 'Z')
        finally:
            if process.poll() is None:
                process.kill()
                process.wait()

    def test_retry_in_existing_bootstrap_image(self):
        docker = shutil.which('docker')
        if not docker:
            self.skipTest('Docker is not installed')
        image = 'docker.io/solder110/skyshield-bootstrap:v0.1.0'
        if subprocess.run([docker, 'image', 'inspect', image], stdout=subprocess.DEVNULL,
                          stderr=subprocess.DEVNULL).returncode:
            self.skipTest('published bootstrap image is not available locally')
        result = subprocess.run([
            docker, 'run', '--rm', '-i', '--network', 'none',
            '--user', f'{os.getuid()}:{os.getgid()}',
            '--mount', f'type=bind,source={self.root},target=/state',
            '--env', 'PATH=/state/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin',
            '--env', 'FAKE_STATE=/state', '--env', 'FAKE_MODE=stall',
            '--env', 'SKYSHIELD_RELEASE_RUNTIME=1', '--env', 'SKYSHIELD_PULL_BACKEND=compose',
            '--env', 'SKYSHIELD_PULL_IDLE_TIMEOUT=1',
            '--env', 'SKYSHIELD_DEPLOY_LOG_DIR=/state/logs',
            '--env', 'SKYSHIELD_PULL_ATTEMPTS=2', '--entrypoint', '/bin/sh', image, '-s', '--', 'up', '--with-firmware',
        ], input=SCRIPT.read_text(), text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=30)
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('No pull output for 1 seconds', result.stdout)
        self.assertEqual(self.lines('pulls'), ['application', 'application', 'firmware'])


if __name__ == '__main__':
    unittest.main()
