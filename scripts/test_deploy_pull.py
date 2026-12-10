"""Exercise the standalone deployer's pull supervision without a Docker daemon."""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import time
import unittest

ROOT = Path(__file__).resolve().parent.parent
SCRIPT = ROOT / 'deploy.sh'

FAKE_DOCKER = r'''#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$FAKE_STATE/calls"
case "$1" in
  image) [ "${FAKE_IMAGE_MISSING:-0}" != 1 ] ;;
  pull) printf '%s\n' "$*" >> "$FAKE_STATE/helper-pull" ;;
  run)
    cat > "$FAKE_STATE/launcher-script"
    ;;
  version)
    case "$*" in *Server.Os*) echo linux/amd64 ;; *) echo 29.2.1 ;; esac
    ;;
  volume) exit 1 ;;
  compose)
    case " $* " in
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
        self.env = dict(os.environ, PATH=f'{self.bin}:{os.environ["PATH"]}',
                        FAKE_STATE=str(self.root), FAKE_MODE='success',
                        SKYSHIELD_RELEASE_RUNTIME='1', SKYSHIELD_PULL_IDLE_TIMEOUT='2',
                        SKYSHIELD_DEPLOY_LOG_DIR=str(self.root / 'logs'), SKYSHIELD_PULL_PROGRESS='plain',
                        SKYSHIELD_PULL_ATTEMPTS='1')

    def run_runtime(self, mode='success', **settings):
        env = dict(self.env, FAKE_MODE=mode, **settings)
        return subprocess.run(['/bin/sh', str(SCRIPT), 'up'], env=env, text=True,
                              stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=25)

    def lines(self, name):
        path = self.root / name
        return path.read_text().splitlines() if path.exists() else []

    def test_stalled_pull_retries_and_stops_its_child_process(self):
        result = self.run_runtime('stall', SKYSHIELD_PULL_IDLE_TIMEOUT='1', SKYSHIELD_PULL_ATTEMPTS='2')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('No pull output for 1 seconds', result.stdout)
        self.assertEqual(self.lines('pulls'), ['application', 'application', 'firmware'])
        self.assertTrue(any(' up -d ' in f' {line} ' for line in self.lines('calls')))
        pid = int((self.root / 'child-pid').read_text())
        # A killed orphan can briefly remain as a zombie until its parent reaps it.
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
        self.assertEqual(self.lines('pulls'), ['application', 'firmware'])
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

    def test_idle_timeout_can_be_disabled(self):
        result = self.run_runtime('delayed', SKYSHIELD_PULL_IDLE_TIMEOUT='0')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertNotIn('No pull output', result.stdout)
        self.assertEqual(self.lines('pulls'), ['application', 'firmware'])

    def test_invalid_limits_fail_before_docker_is_called(self):
        for key, value in [('SKYSHIELD_PULL_IDLE_TIMEOUT', '-1'),
                           ('SKYSHIELD_PULL_IDLE_TIMEOUT', '9999999999999999999999999'),
                           ('SKYSHIELD_PULL_ATTEMPTS', '0'), ('SKYSHIELD_PULL_ATTEMPTS', '21')]:
            with self.subTest(key=key, value=value):
                result = self.run_runtime(**{key: value})
                self.assertEqual(result.returncode, 2, result.stdout)
                self.assertEqual(self.lines('calls'), [])

    def test_standalone_launcher_passes_script_and_options_to_bootstrap(self):
        standalone = self.root / 'deploy.sh'
        shutil.copyfile(SCRIPT, standalone)
        standalone.chmod(0o755)
        env = dict(self.env, SKYSHIELD_RELEASE_RUNTIME='0', SKYSHIELD_PULL_IDLE_TIMEOUT='123',
                   SKYSHIELD_PULL_ATTEMPTS='4')
        result = subprocess.run([str(standalone), 'status'], env=env, cwd=self.root,
                                text=True, capture_output=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.root / 'launcher-script').read_text(), standalone.read_text())
        call = next(line for line in self.lines('calls') if line.startswith('run '))
        self.assertIn('SKYSHIELD_PULL_IDLE_TIMEOUT=123', call)
        self.assertIn('SKYSHIELD_PULL_ATTEMPTS=4', call)
        self.assertIn('--entrypoint /bin/sh', call)
        self.assertTrue(call.endswith(' -s -- status'), call)

    def test_first_helper_download_suppresses_layer_redraw(self):
        env = dict(self.env, SKYSHIELD_RELEASE_RUNTIME='0', FAKE_IMAGE_MISSING='1')
        result = subprocess.run(['/bin/sh', str(SCRIPT), 'status'], env=env, text=True, capture_output=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(self.lines('helper-pull')[0].startswith('pull --quiet '))

    def test_termination_stops_the_active_pull(self):
        env = dict(self.env, FAKE_MODE='stall', SKYSHIELD_PULL_IDLE_TIMEOUT='30')
        process = subprocess.Popen(['/bin/sh', str(SCRIPT), 'up'], env=env,
                                   stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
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
            '--env', 'SKYSHIELD_RELEASE_RUNTIME=1', '--env', 'SKYSHIELD_PULL_IDLE_TIMEOUT=1',
            '--env', 'SKYSHIELD_DEPLOY_LOG_DIR=/state/logs',
            '--env', 'SKYSHIELD_PULL_ATTEMPTS=2', '--entrypoint', '/bin/sh', image, '-s', '--', 'up',
        ], input=SCRIPT.read_text(), text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=30)
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('No pull output for 1 seconds', result.stdout)
        self.assertEqual(self.lines('pulls'), ['application', 'application', 'firmware'])


if __name__ == '__main__':
    unittest.main()
