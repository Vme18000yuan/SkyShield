"""Guard the portable release against host paths, builds and shipped secrets."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parent.parent
VERSION = (ROOT / 'VERSION').read_text().strip()
TAG = 'v' + VERSION
PROXY_KEYS = ('HTTP_PROXY', 'HTTPS_PROXY', 'ALL_PROXY', 'NO_PROXY',
              'http_proxy', 'https_proxy', 'all_proxy', 'no_proxy')


class PortableReleaseTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        env = {key: value for key, value in os.environ.items() if key != 'SKYSHIELD_IMAGE_TAG'}
        env['PUBLIC_HOST'] = 'release.example'
        cls.spec = json.loads(subprocess.check_output(
            ['docker', 'compose', '--env-file', '/dev/null', '-f', str(ROOT / 'compose.release.yaml'),
             '--profile', 'tools', 'config', '--format', 'json'],
            env=env))

    def test_images_are_sufficient_without_source_or_host_tools(self):
        self.assertNotIn('secrets', self.spec)
        for name, service in self.spec['services'].items():
            self.assertNotIn('build', service, name)
            self.assertTrue(service.get('image'), name)
            for mount in service.get('volumes', []):
                if mount['type'] == 'bind':
                    self.assertEqual(mount['source'], '/var/run/docker.sock', name)
                    self.assertEqual(mount['target'], '/var/run/docker.sock', name)
        for name in ('server', 'frontend', 'bootstrap', 'nginx', 'firmware-worker'):
            self.assertEqual(self.spec['services'][name]['image'], 'docker.io/solder110/skyshield-' + name + ':' + TAG)
        for name in ('server', 'bootstrap', 'migrate'):
            self.assertEqual(self.spec['services'][name]['environment']['RELEASE_VERSION'], VERSION)

    def test_new_install_has_no_model_or_runtime_credentials(self):
        for name, service in self.spec['services'].items():
            for key in service.get('environment', {}):
                if any(secret in key for secret in ('API_KEY', 'JWT_SECRET', 'DB_PASSWORD', 'ENCRYPTION_KEY', 'POSTGRES_PASSWORD')):
                    self.assertTrue(key.endswith('_FILE'), (name, key))
        self.assertNotIn('ENGINE_INSTALL_DEVELOPMENT_MODE', self.spec['services']['bootstrap']['environment'])

    def test_firmware_and_init_share_persisted_named_volumes(self):
        services = self.spec['services']
        self.assertIn('init', services['postgres']['depends_on'])
        self.assertEqual(services['init']['entrypoint'], ['/usr/local/bin/skyshield-release-init'])
        volume = services['server']['environment']['SKYSHIELD_FIRMWARE_DATA_VOLUME']
        self.assertEqual(self.spec['volumes']['firmware_data']['name'], volume)
        self.assertTrue(any(m['source'] == 'firmware_data' and m['target'] == '/opt/skyshield/firmware'
                            for m in services['server']['volumes']))

    def assert_proxy_scope(self, spec, expected_https):
        self.assertEqual(spec['services']['bootstrap']['environment']['HTTPS_PROXY'], expected_https)
        for name, service in spec['services'].items():
            if name != 'bootstrap':
                for key in PROXY_KEYS:
                    self.assertFalse(service.get('environment', {}).get(key), (name, key))

    def test_deployment_proxy_is_scoped_to_bootstrap_in_release_compose(self):
        for https in ('', 'http://https-proxy.example:8080'):
            with self.subTest(https=https):
                env = dict(os.environ, SKYSHIELD_HTTP_PROXY='http://init-proxy.example:8080', SKYSHIELD_HTTPS_PROXY=https)
                spec = json.loads(subprocess.check_output(
                    ['docker', 'compose', '--env-file', '/dev/null', '-f', str(ROOT / 'compose.release.yaml'),
                     '--profile', '*', 'config', '--format', 'json'], env=env))
                self.assert_proxy_scope(spec, https or env['SKYSHIELD_HTTP_PROXY'])

    def test_launcher_scopes_proxy_in_cached_image_and_saved_updater_configuration(self):
        image = 'docker.io/solder110/skyshield-bootstrap:' + TAG
        if subprocess.run(['docker', 'image', 'inspect', image], stdout=subprocess.DEVNULL,
                          stderr=subprocess.DEVNULL).returncode:
            self.skipTest('current bootstrap image is not available locally')
        for managed in (False, True):
            with self.subTest(managed=managed), tempfile.TemporaryDirectory() as directory:
                args = ['docker', 'run', '--rm', '-i', '--pull', 'never', '--network', 'none',
                        '--read-only', '--tmpfs', '/tmp:rw,nosuid,nodev,size=16m',
                        '--env', 'SKYSHIELD_RELEASE_RUNTIME=1',
                        '--env', 'SKYSHIELD_HTTP_PROXY=http://init-proxy.example:8080',
                        '--env', 'SKYSHIELD_HTTPS_PROXY=', '--entrypoint', '/bin/sh']
                expected = 'http://init-proxy.example:8080'
                if managed:
                    saved = json.loads(json.dumps(self.spec))
                    for name, service in saved['services'].items():
                        service.setdefault('environment', {}).update({key: 'http://legacy-proxy.example:8080'
                                                                      for key in PROXY_KEYS})
                    saved['services']['bootstrap']['environment']['HTTPS_PROXY'] = 'http://saved-init-proxy.example:8080'
                    path = Path(directory) / 'source/.local/updater/compose.runtime.json'
                    path.parent.mkdir(parents=True)
                    path.write_text(json.dumps(saved))
                    args += ['--mount', f'type=bind,source={directory},target=/state,readonly',
                             '--env', 'SKYSHIELD_UPDATE_STATE_DIR=/state']
                    expected = 'http://saved-init-proxy.example:8080'
                args += [image, '-s', '--', 'config', '--format', 'json']
                result = subprocess.run(args, input=(ROOT / 'deploy.sh').read_text(), text=True,
                                        capture_output=True, timeout=30)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assert_proxy_scope(json.loads(result.stdout), expected)

    def test_cached_launcher_prepares_local_proxy_without_changing_resident_networks(self):
        image = 'docker.io/solder110/skyshield-bootstrap:' + TAG
        if subprocess.run(['docker', 'image', 'inspect', image], stdout=subprocess.DEVNULL,
                          stderr=subprocess.DEVNULL).returncode:
            self.skipTest('current bootstrap image is not available locally')
        with tempfile.TemporaryDirectory() as directory:
            fixture = Path(directory)
            (fixture / 'bin').mkdir()
            wrapper = fixture / 'bin/docker'
            wrapper.write_text('''#!/usr/bin/env python3
import os, pathlib, subprocess, sys
args = sys.argv[1:]
if args[0] == 'version':
    print('linux/amd64' if 'Server.Os' in args[-1] else '29.0.0')
elif args[0] == 'volume':
    sys.exit(1)
elif args[0] == 'inspect':
    print('172.30.0.5')
elif args[0] == 'compose':
    if 'config' in args:
        os.execv('/usr/bin/docker', ['/usr/bin/docker', *args])
    elif 'pull' in args:
        print('fixture images cached')
    elif 'ps' in args:
        print('postgres-fixture')
    elif 'up' in args:
        if args[-1] != 'postgres':
            rendered = subprocess.check_output(['/usr/bin/docker', *args[:args.index('up')],
                                                '--profile', '*', 'config', '--format', 'json'])
            path = pathlib.Path('/fixture/rendered.json')
            path.write_bytes(rendered)
            path.chmod(0o644)
    else:
        sys.exit(90)
else:
    sys.exit(91)
''')
            wrapper.chmod(0o755)
            proxy = 'http://fixture:literal$PASSWORD@127.0.0.1:7897'
            args = ['docker', 'run', '--rm', '-i', '--pull', 'never', '--network', 'none',
                    '--read-only', '--tmpfs', '/tmp:rw,nosuid,nodev,size=16m',
                    '--mount', f'type=bind,source={directory},target=/fixture',
                    '--env', 'PATH=/fixture/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin',
                    '--env', 'SKYSHIELD_RELEASE_RUNTIME=1', '--env', 'SKYSHIELD_PULL_BACKEND=compose',
                    '--env', 'SKYSHIELD_DEPLOY_LOG_DIR=/tmp/pull-logs', '--env', 'SKYSHIELD_PREPULL_FIRMWARE=0',
                    '--env', 'SKYSHIELD_PROXY_CONFIGURED=1', '--env', 'SKYSHIELD_HTTP_PROXY=' + proxy,
                    '--entrypoint', '/bin/sh', image, '-s', '--', 'up']
            result = subprocess.run(args, input=(ROOT / 'deploy.sh').read_text(), text=True,
                                    capture_output=True, timeout=30)
            self.assertEqual(result.returncode, 0, result.stderr)
            spec = json.loads((fixture / 'rendered.json').read_text())
            # Compose escapes literal dollars in exported configuration so that
            # reading the result again preserves the actual environment value.
            self.assert_proxy_scope(spec, proxy.replace('$', '$$'))
            bootstrap = spec['services']['bootstrap']
            self.assertEqual(bootstrap['network_mode'], 'host')
            self.assertNotIn('networks', bootstrap)
            self.assertEqual(bootstrap['environment']['DB_HOST'], '172.30.0.5')
            self.assertNotIn('ENGINE_INSTALL_DEVELOPMENT_MODE', bootstrap['environment'])
            self.assertNotIn('ports', spec['services']['postgres'])
            for name in ('server', 'frontend', 'agent', 'nginx'):
                self.assertNotIn('network_mode', spec['services'][name])
                self.assertIn('default', spec['services'][name]['networks'])
            self.assertNotIn('literal$PASSWORD', result.stderr + result.stdout)


if __name__ == '__main__':
    unittest.main()
