import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch, MagicMock

from test_firmware_formats import hiflying_fixture

spec = importlib.util.spec_from_file_location('worker', Path(__file__).with_name('worker.py'))
worker = importlib.util.module_from_spec(spec)
spec.loader.exec_module(worker)


class BoundaryTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        worker.WORK = Path(self.tmp.name)
        worker.SAMPLE = worker.WORK / 'sample.bin'
        worker.SAMPLE.write_bytes(b'fixture')

    def tearDown(self):
        self.tmp.cleanup()

    def test_path_escape_and_symlinks(self):
        (worker.WORK / 'link').symlink_to('/etc/passwd')
        for path in ['../outside', '/etc/passwd', 'link', '.private/checkpoints/secret']:
            with self.assertRaises(ValueError):
                worker.safe_path(path)
        self.assertEqual(worker.safe_path('firmware'), worker.SAMPLE)

    def test_frame_strings_are_candidates_not_vulnerabilities(self):
        worker.SAMPLE.write_bytes(b'\x00frame_length\x00strcpy\x00')
        result = worker.string_page(worker.SAMPLE, 0, '')
        self.assertEqual(result['status'], 'partial')
        self.assertEqual([r['offset'] for r in result['strings']], [1, 14])
        self.assertFalse(result['hasMore'])

    def test_read_pagination_does_not_drop_bytes(self):
        data = b'a' * 32001
        worker.SAMPLE.write_bytes(data)
        chunks = []; offset = 0
        while True:
            page = worker.read_page(worker.SAMPLE, offset)
            chunks.append(page['content']); offset = page['nextOffset']
            if not page['hasMore']:
                break
        self.assertEqual(''.join(chunks).encode(), data)

    def test_missing_tool_is_unavailable(self):
        self.assertEqual(worker.execute(['skyshield-nonexistent-parser'])['status'], 'unavailable')

    def test_directory_sbom_does_not_hash_directory_as_a_prepared_program(self):
        (worker.WORK / 'rootfs').mkdir()
        with patch.object(worker, 'execute', return_value={'status': 'complete', 'stdout': '{}'}):
            result = worker.analyze({'request': {'operation': 'sbom', 'path': 'rootfs'},
                'imageSha256': worker.digest(worker.SAMPLE), 'invocationId': 'b2cf0596-49c8-4c0f-bbea-6bef63b4ed55'})
        self.assertEqual(result['status'], 'complete')
        self.assertNotIn('analysisModel', result)
        self.assertTrue((worker.WORK / result['sbomPath']).is_file())

    def test_auto_backend_keeps_rea_failure_and_uses_headless(self):
        output = worker.WORK / 'query'; output.mkdir()
        with patch.object(worker, 'rea', side_effect=RuntimeError('unsupported ABI')):
            with patch.object(worker.ghidra_backend, 'query', return_value={'status': 'partial', 'backend': 'ghidra'}) as fallback:
                result = worker.reverse({'operation': 'list_procedures'}, worker.SAMPLE, output)
        self.assertEqual(result['backend'], 'ghidra')
        self.assertIn('unsupported ABI', result['fallbackFrom']['error'])
        fallback.assert_called_once()

    def test_explicit_rea_choice_does_not_switch_backend(self):
        with patch.object(worker, 'rea', side_effect=RuntimeError('unsupported ABI')):
            with patch.object(worker.ghidra_backend, 'query') as fallback:
                result = worker.reverse({'operation': 'list_procedures', 'backend': 'rea'}, worker.SAMPLE, worker.WORK)
        self.assertEqual(result['status'], 'failed')
        fallback.assert_not_called()

    def test_rea_page_cache_is_atomic_and_keeps_export_provenance(self):
        output = worker.WORK / 'query'; output.mkdir()
        client = MagicMock()
        observed = {'structuredContent': {'normalized_result': [{'name': f'f_{n}'} for n in range(85)]}}
        def call(name, arguments):
            if name == 'export_evidence_bundle':
                Path(arguments['path']).write_text('{"fixture":"static observations"}')
            return observed if name == 'list_procedures' else {'content': []}
        client.call.side_effect = call
        with patch.object(worker.shutil, 'which', return_value='/usr/bin/rea'), patch.object(worker, 'MCP', return_value=client) as start:
            first = worker.rea({'operation': 'list_procedures', 'path': 'firmware'}, worker.SAMPLE, output)
            next_output = worker.WORK / 'next'; next_output.mkdir()
            second = worker.rea({'operation': 'list_procedures', 'path': 'firmware', 'offset': 40}, worker.SAMPLE, next_output)
            start.assert_called_once()
        self.assertEqual(second['result']['functions'][0]['name'], 'f_40')
        self.assertTrue(second['queryReused'])
        self.assertEqual(first['bundleSha256'], second['bundleSha256'])
        self.assertEqual(first['bundlePath'], second['bundlePath'])
        self.assertFalse((output / 'query-cache.json').exists())

    def test_synthetic_model_accompanies_later_inventory(self):
        result = worker.analyze({'request': {'operation': 'prepare_program', 'architecture': 'riscv32',
            'baseAddress': '0x23000000', 'entryPoint': '0x23000000', 'instructionSet': 'rv32imac', 'abi': 'ilp32',
            'reason': 'Test load model, not original metadata'}, 'imageSha256': worker.digest(worker.SAMPLE),
            'invocationId': '2931d7cd-6ffb-41e9-9dda-e4ce36ea46e1'})
        with patch.object(worker, 'execute', return_value={'status': 'complete', 'stdout': 'ELF'}):
            observed = worker.analyze({'request': {'operation': 'inventory', 'path': result['programPath']},
                'imageSha256': worker.digest(worker.SAMPLE), 'invocationId': 'e21a5a59-917f-4525-8123-9d02e507173e'})
        self.assertEqual(observed['analysisModel']['kind'], 'synthetic-analysis-elf')
        self.assertEqual(observed['analysisModel']['sourceSha256'], worker.digest(worker.SAMPLE))

    def test_carve_preserves_requested_bytes_and_rejects_outside_range(self):
        image_sha = worker.digest(worker.SAMPLE)
        result = worker.analyze({'request': {'operation': 'carve', 'offset': 1, 'length': 3},
            'imageSha256': image_sha, 'invocationId': 'ba94968d-a991-4aa8-8fda-8447f8bd8b27'})
        self.assertEqual((worker.WORK / result['carvedArtifact']['path']).read_bytes(), b'ixt')
        self.assertEqual(worker.digest(worker.SAMPLE), image_sha)
        with self.assertRaises(ValueError):
            worker.analyze({'request': {'operation': 'carve', 'offset': 7, 'length': 1},
                'imageSha256': image_sha, 'invocationId': 'f2a1c02c-44c1-42dd-aa98-54bfffd24a44'})

    def test_same_raw_bytes_can_have_distinct_load_models(self):
        rows = [{'languageId': lang, 'processor': cpu, 'addressBits': 32, 'endian': endian,
                 'compilerSpecs': [{'id': 'default'}]} for lang, cpu, endian in
                [('MIPS:BE:32:default', 'MIPS', 'big'), ('ARM:LE:32:v7', 'ARM', 'little')]]
        paths = []
        for i, row in enumerate(rows):
            with patch.object(worker.ghidra_profiles, 'languages', return_value=rows):
                result = worker.analyze({'request': {'operation': 'prepare_program', 'languageId': row['languageId'],
                    'compilerSpecId': 'default', 'baseAddress': '0x1000', 'entryPoint': '0x1000', 'reason': 'Alternative test hypotheses'},
                    'imageSha256': worker.digest(worker.SAMPLE), 'invocationId': '291611cd-1ac3-4bd3-8231-12c49b87a16' + str(i)})
            paths.append(worker.WORK / result['programPath'])
        self.assertEqual(paths[0].read_bytes(), paths[1].read_bytes())
        self.assertEqual(worker.prepared_model(paths[0])['languageId'], rows[0]['languageId'])
        self.assertEqual(worker.prepared_model(paths[1])['languageId'], rows[1]['languageId'])

    def test_embedded_lzma_does_not_hide_other_container_partitions(self):
        worker.SAMPLE.write_bytes(b'generic-container-prefix' +
            hiflying_fixture(b'embedded-static-data' * 100)[256:] + b'other-partition')
        with patch.object(worker, 'execute', return_value={'status': 'complete', 'stdout': '', 'stderr': ''}) as execute:
            result = worker.analyze({'request': {'operation': 'extract'}, 'imageSha256': worker.digest(worker.SAMPLE),
                                     'invocationId': '5e0946d9-9a58-48fb-b3ee-6e0479b3d2b9'})
        self.assertEqual(execute.call_args.args[0][-1], str(worker.SAMPLE))
        self.assertEqual(result['decodedPayload']['trailingBytes'], 15)
        self.assertTrue((worker.WORK / result['decodedPayload']['path']).is_file())

    def test_unknown_operation_never_executes_sample(self):
        response = {'request': {'operation': 'exec'}, 'imageSha256': worker.digest(worker.SAMPLE),
                    'invocationId': 'b3233eb2-dab5-49b2-b670-7e9b35f0e451'}
        with self.assertRaisesRegex(ValueError, 'not allowed'):
            worker.analyze(response)

    def test_grype_db_detection_requires_vulnerability_db_file(self):
        empty = worker.WORK / 'empty-db'
        empty.mkdir()
        self.assertFalse(worker.has_grype_db(empty))
        populated = worker.WORK / 'pop-db' / '6'
        populated.mkdir(parents=True)
        (populated / 'vulnerability.db').write_bytes(b'sqlite')
        self.assertTrue(worker.has_grype_db(worker.WORK / 'pop-db'))
        with patch.dict('os.environ', {'GRYPE_DB_CACHE_DIR': str(worker.WORK / 'pop-db')}):
            self.assertEqual(worker.resolve_grype_db_dir(), worker.WORK / 'pop-db')


if __name__ == '__main__':
    unittest.main()
