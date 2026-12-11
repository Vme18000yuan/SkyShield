#!/usr/bin/env python3
"""Static-only firmware worker. Invoked inside the disposable, offline container.

The caller selects operations, never commands. Uploaded files are data. REA MCP
is private to this invocation; the agent cannot call arbitrary MCP methods.
"""
import contextlib
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import resource
import shutil
import signal
import subprocess
import sys
import tempfile
import triage
import reverse_result
import time
import uuid

import firmware_formats
import program_image
import ghidra_backend
import ghidra_profiles

WORK = Path('/work')
SAMPLE = Path('/sample.bin')
MAX_OUTPUT = 6 * 1024 * 1024
REA_OPERATIONS = {'list_procedures', 'search_strings', 'search_procedures',
                  'analyze_function', 'xrefs', 'trace_native_values', 'disassemble', 'security_map', 'recover_function'}


def digest(path):
    h = hashlib.sha256()
    with path.open('rb') as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b''):
            h.update(chunk)
    return h.hexdigest()


def safe_path(value, directory=False):
    if value == 'firmware' or not value and not directory:
        return SAMPLE
    value = value or '.'
    raw = Path(value)
    if raw.is_absolute() or '..' in raw.parts or '.private' in raw.parts or '\\' in value:
        raise ValueError('only task artifact paths are accepted')
    path = WORK / raw
    # Never dereference extracted symlinks, even when their target is inside work.
    current = WORK
    for part in raw.parts:
        current = current / part
        if current.is_symlink():
            raise ValueError('symlink artifacts are metadata only')
    resolved = path.resolve(strict=True)
    if resolved != WORK and WORK not in resolved.parents:
        raise ValueError('artifact is outside this task')
    if directory:
        if not resolved.is_dir():
            raise ValueError('directory required')
    elif not resolved.is_file():
        raise ValueError('regular file required')
    return resolved


def execute(args, timeout=900, env=None, output_tree=None):
    command = shutil.which(args[0])
    if not command:
        return {'status': 'unavailable', 'engine': args[0], 'error': 'engine is not installed'}
    # Files avoid unbounded pipe buffering. Each subprocess inherits file-size
    # bounds. The extraction monitor additionally bounds aggregate output.
    with tempfile.TemporaryFile() as out, tempfile.TemporaryFile() as err:
        proc = subprocess.Popen([command, *args[1:]], stdout=out, stderr=err,
                                env=env, start_new_session=True)
        started = time.monotonic()
        failure = None
        try:
            while proc.poll() is None:
                if time.monotonic() - started > timeout:
                    failure = 'parser timeout; coverage incomplete'
                    break
                if output_tree and tree_budget_exceeded(output_tree):
                    failure = 'extraction exceeded 2 GiB or 100000 entries; coverage incomplete'
                    break
                if os.fstat(out.fileno()).st_size > MAX_OUTPUT or os.fstat(err.fileno()).st_size > MAX_OUTPUT:
                    failure = 'parser output limit; coverage incomplete'
                    break
                time.sleep(0.2)
        finally:
            if proc.poll() is None:
                os.killpg(proc.pid, signal.SIGKILL)
            proc.wait()
        out.seek(0); err.seek(0)
        stdout, stderr = out.read(MAX_OUTPUT + 1), err.read(8193)
        truncated = len(stdout) > MAX_OUTPUT or len(stderr) > 8192
        return {'status': 'partial' if failure or truncated else 'complete' if proc.returncode == 0 else 'failed',
                'engine': args[0], 'argv': args[1:], 'exitCode': proc.returncode,
                'stdout': stdout[:MAX_OUTPUT].decode('utf-8', 'replace'),
                'stderr': stderr[:8192].decode('utf-8', 'replace'),
                'diagnosticTruncated': len(stderr) > 8192,
                'outputTruncated': len(stdout) > MAX_OUTPUT, 'error': failure}


def tree_budget_exceeded(root):
    size = count = 0
    for parent, dirs, files in os.walk(root, followlinks=False):
        count += len(dirs) + len(files)
        for name in files:
            with contextlib.suppress(OSError):
                size += (Path(parent) / name).lstat().st_size
        if count > 100000 or size > 2 * 1024**3:
            return True
    return False


def files(path, offset):
    rows = []
    count = 0
    more = False
    for parent, dirs, names in os.walk(path, followlinks=False):
        dirs[:] = sorted(d for d in dirs if d != '.private')
        for name in sorted(names):
            item = Path(parent) / name
            if count < offset:
                count += 1
                continue
            if len(rows) == 100:
                more = True
                break
            stat = item.lstat()
            kind = 'symlink' if item.is_symlink() else 'file' if item.is_file() else 'special'
            rows.append({'path': str(item.relative_to(WORK)), 'size': stat.st_size, 'kind': kind,
                         'metadataOrigin': 'extracted-host-view-not-original-permissions'})
            count += 1
        if more:
            break
    return {'status': 'complete', 'files': rows, 'nextOffset': offset + len(rows), 'hasMore': more}


def read_page(path, offset):
    with path.open('rb') as f:
        f.seek(offset)
        data = f.read(16001)
    chunk = data[:16000]
    return {'status': 'complete', 'byteOffset': offset, 'nextOffset': offset + len(chunk),
            'hasMore': len(data) > len(chunk), 'encoding': 'utf-8-with-replacement',
            'content': chunk.decode('utf-8', 'replace')}


def string_page(path, offset, query):
    with path.open('rb') as f:
        f.seek(offset); data = f.read(8 * 1024 * 1024)
    rows = []; end = len(data)
    for match in re.finditer(rb'[\x20-\x7e]{5,4096}', data):
        value = match.group().decode('ascii')
        if query and query.lower() not in value.lower():
            continue
        rows.append({'offset': offset + match.start(), 'value': value})
        if len(rows) == 100:
            end = match.end(); break
    if end == len(data) and offset + end < path.stat().st_size:
        end = max(1, end - 4096)
    return {'status': 'partial', 'scope': 'ASCII strings only; absence is not proof',
            'strings': rows, 'nextOffset': offset + end, 'hasMore': offset + end < path.stat().st_size}


PATTERNS = {
    'private-key': rb'-----BEGIN (?:RSA |EC |OPENSSH )?PRIVATE KEY-----',
    'credential-candidate': triage.ASSIGNMENT.pattern,
    'console-candidate': rb'(?i)(?:console=|getty|/bin/(?:a)?sh)',
    'tls-verification-candidate': rb'(?i)(?:SSL_VERIFYPEER|verify\s*=\s*False|verify_certificate\s*=\s*0)',
    'ota-candidate': rb'(?i)(?:sysupgrade|fw_setenv|rollback|signature|upgrade)',
    'memory-sink-candidate': rb'\b(?:strcpy|strcat|sprintf|gets|memcpy|system|popen)\b',
}


def rules(path, offset):
    with path.open('rb') as f:
        f.seek(offset); data = f.read(4 * 1024 * 1024)
    matches = []
    end = len(data)
    for key, pattern in PATTERNS.items():
        for m in re.finditer(pattern, data):
            matches.append({'rule': key, 'offset': offset + m.start(), 'length': len(m.group())})
    matches.sort(key=lambda x: x['offset'])
    if len(matches) > 200:
        matches = matches[:200]; end = matches[-1]['offset'] - offset + 1
    elif offset + end < path.stat().st_size:
        end = max(1, end - 256)
    yara = []
    try:
        import yara_x
        compiled = yara_x.compile(Path('/opt/firmware/static.yar').read_text())
        yara = [r.identifier for r in compiled.scan(data[:end]).matching_rules]
    except ImportError:
        yara = ['YARA-X unavailable']
    return {'status': 'partial', 'candidates': matches, 'yaraRules': yara,
            'scope': 'candidate locations only; review control/data flow before reporting a vulnerability',
            'nextOffset': offset + end, 'hasMore': offset + end < path.stat().st_size}


class MCP:
    def __init__(self, env, diagnostic):
        self.log = diagnostic.open('wb')
        self.p = subprocess.Popen(['rea', 'mcp'], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                  stderr=self.log, env=env, start_new_session=True)
        self.seq = 0

    def request(self, method, params):
        self.seq += 1
        self.p.stdin.write((json.dumps({'jsonrpc': '2.0', 'id': self.seq, 'method': method,
                                       'params': params}) + '\n').encode()); self.p.stdin.flush()
        while True:
            line = self.p.stdout.readline(MAX_OUTPUT + 1)
            if not line or len(line) > MAX_OUTPUT:
                raise RuntimeError('REA response missing or exceeds evidence capacity')
            reply = json.loads(line)
            if reply.get('id') == self.seq and 'method' not in reply:
                if 'error' in reply:
                    raise RuntimeError(str(reply['error']))
                return reply['result']
            if 'method' in reply and 'id' in reply:
                # No client sampling, filesystem, execution or approval handlers.
                self.p.stdin.write((json.dumps({'jsonrpc': '2.0', 'id': reply['id'], 'error': {
                    'code': -32601, 'message': 'client requests are disabled'}}) + '\n').encode())
                self.p.stdin.flush()

    def call(self, name, args):
        value = self.request('tools/call', {'name': name, 'arguments': args})
        if value.get('isError'):
            raise RuntimeError(json.dumps(value, ensure_ascii=False)[:10000])
        return value

    def close(self):
        if self.p.poll() is None:
            self.p.stdin.close()
            try:
                self.p.wait(timeout=5)
            except subprocess.TimeoutExpired:
                os.killpg(self.p.pid, signal.SIGKILL); self.p.wait()
        self.log.close()


def rea(req, path, output):
    if not shutil.which('rea'):
        return {'status': 'unavailable', 'error': 'REA is not installed'}
    cp = WORK / '.private' / 'checkpoints' / digest(path)
    cp.mkdir(parents=True, exist_ok=True, mode=0o700)
    paged = req['operation'] in ('list_procedures', 'search_procedures', 'search_strings', 'xrefs')
    cache_key = {key: value for key, value in req.items() if key not in ('offset', 'backend')}
    cache = cp / ('query-v2-' + hashlib.sha256(json.dumps(cache_key, sort_keys=True).encode()).hexdigest() + '.json')
    if paged and cache.is_file():
        saved = json.loads(cache.read_text())
        observed = saved.pop('observed')
        return dict(saved, **reverse_result.page(observed, req['operation'], req.get('offset', 0)), queryReused=True)
    env = dict(os.environ, HOME='/tmp/home', XDG_CACHE_HOME='/tmp/cache',
               REA_GHIDRA_CHECKPOINT_DIR=str(cp), REA_MCP_TOOL_FAMILIES='direct,enhanced,session,application',
               REA_GHIDRA_STARTUP_TIMEOUT_MS='1200000')
    Path(env['HOME']).mkdir(exist_ok=True)
    with (cp / '.platform-lock').open('w') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if req.get('format') or program_image.riscv_elf_profile(path):
            # REA 6.10.1 excludes its RISC-V calling-convention overrides
            # from owned checkpoint mode. Headless has a separate model cache.
            env.pop('REA_GHIDRA_CHECKPOINT_DIR', None)
        client = MCP(env, output / 'rea-diagnostic.log')
        try:
            client.request('initialize', {'protocolVersion': '2025-03-26', 'capabilities': {},
                                         'clientInfo': {'name': 'skyshield-firmware', 'version': '1.0'}})
            client.p.stdin.write(b'{"jsonrpc":"2.0","method":"notifications/initialized"}\n'); client.p.stdin.flush()
            opening = {'path': str(path), 'provider_id': 'ghidra'}
            if req.get('format'):
                opening.update(format='raw-binary', architecture=req['architecture'], entry_point=req['entryPoint'])
                # REA owned checkpoints do not support raw/custom import profiles.
                env.pop('REA_GHIDRA_CHECKPOINT_DIR', None)
            client.call('open_binary', opening)
            op = req['operation']; args = {}
            if op in {'analyze_function', 'trace_native_values'}:
                args['procedure'] = req.get('procedure', '')
                if op == 'analyze_function': args['detail'] = 'complete'
                else: args.update(offset=req.get('offset', 0), limit=1000)
            elif op in {'search_strings', 'search_procedures'}:
                args.update(pattern=req.get('query', ''), mode='literal', detail='complete')
            elif op == 'xrefs': args['address'] = req.get('address', '')
            else: args['detail'] = 'complete'
            observed = client.call(op, args)
            bundle = output / 'rea-evidence.json'
            exported = client.call('export_evidence_bundle', {'path': str(bundle)})
            closed = client.call('close_binary', {})
            compact = reverse_result.page(observed, op, req.get('offset', 0))
            saved = {'status': 'partial', 'backend': 'rea',
                    'bundlePath': str(bundle.relative_to(WORK)),
                    'bundleSha256': digest(bundle), 'export': exported, 'close': closed}
            if paged:
                temporary = output / 'query-cache.json'
                temporary.write_text(json.dumps(dict(saved, observed=observed)))
                temporary.replace(cache)
            return dict(saved, **compact)
        finally:
            client.close()


def prepared_model(path):
    if not path.is_file() or WORK not in path.parents:
        return None
    registered = model_record(path)
    return json.loads(registered.read_text()) if registered.is_file() else None


def model_record(path):
    key = hashlib.sha256((str(path.relative_to(WORK)) + '\0' + digest(path)).encode()).hexdigest()
    return WORK / '.private' / 'prepared-programs' / ('model-' + key + '.json')


def prepare_program(req, path, output):
    prepare = ghidra_profiles.prepare if req.get('languageId') else program_image.prepare
    program, model = prepare(path, output, req)
    model['sourceArtifact'] = req.get('path', 'firmware')
    model['programPath'] = str(program.relative_to(WORK))
    (output / 'analysis-model.json').write_text(json.dumps(model, ensure_ascii=False, indent=2))
    record = model_record(program)
    record.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    # Identical models can be prepared at multiple artifact paths. Never
    # overwrite a committed record while another query is reading it.
    if not record.exists():
        temporary = output / 'registered-model.json'
        temporary.write_text(json.dumps(model, ensure_ascii=False))
        with contextlib.suppress(FileExistsError):
            os.link(temporary, record)
    return program, model


def reverse(req, path, output):
    backend = req.get('backend') or 'auto'
    if backend not in ('auto', 'rea', 'ghidra'):
        raise ValueError('backend must be auto, rea or ghidra')
    model = prepared_model(path)
    if req.get('format') == 'raw-binary' and (req.get('languageId') or req.get('architecture') in ('riscv32', 'riscv64')):
        path, model = prepare_program(req, path, output)
        req = dict(req)
        req.pop('format', None)
    if req['operation'] in ('disassemble', 'security_map', 'recover_function') or backend == 'ghidra' or backend == 'auto' and model and model['kind'] == 'raw-analysis-model':
        result = ghidra_backend.query(req, path, output, WORK, execute, model)
        if backend != 'ghidra':
            result['routingReason'] = 'Ghidra static query or explicit processor/load model'
    else:
        try:
            result = rea(req, path, output)
        except (RuntimeError, OSError) as error:
            result = {'status': 'failed', 'backend': 'rea', 'error': str(error)[:12000]}
        if backend == 'auto' and result.get('status') in ('failed', 'unavailable'):
            refusal = result
            result = ghidra_backend.query(req, path, output, WORK, execute, model)
            result['fallbackFrom'] = refusal
    if model:
        result = {'analysisModel': model, **result}
    return result


def analyze(payload):
    req = payload['request']; op = req['operation']; offset = req.get('offset', 0)
    if not isinstance(offset, int) or offset < 0:
        raise ValueError('invalid offset')
    if digest(SAMPLE) != payload['imageSha256']:
        raise ValueError('immutable firmware SHA256 mismatch')
    output = WORK / 'artifacts' / str(uuid.UUID(payload['invocationId']))
    output.mkdir(parents=True, exist_ok=False, mode=0o700)
    if op == 'languages':
        return dict(ghidra_profiles.catalog(req.get('query', ''), offset), operation=op,
                    targetSha256=payload['imageSha256'])
    if op == 'formats':
        from unblob.handlers import BUILTIN_HANDLERS, BUILTIN_DIR_HANDLERS
        handlers = {h.NAME: h for h in (*BUILTIN_HANDLERS, *BUILTIN_DIR_HANDLERS)}
        names = sorted(handlers)
        names = [name for name in names if req.get('query', '').lower() in name.lower()]
        details = []
        for name in names[offset:offset + 50]:
            extractor = getattr(handlers[name], 'EXTRACTOR', None)
            deps = extractor.get_dependencies() if extractor else []
            missing = [d for d in deps if not shutil.which(d)]
            details.append({'name': name, 'dependencies': deps, 'missingDependencies': missing,
                            'extractorInstalled': bool(extractor) and not missing})
        return {'status': 'complete', 'handlers': names[offset:offset + 50], 'total': len(names),
                'details': details,
                'nextOffset': min(len(names), offset + 50), 'hasMore': offset + 50 < len(names),
                'additionalParsers': ['hiflying-lpx70-v1', 'lzma-alone-header-candidates'],
                'scope': 'Installed format handlers; recognition and extractor availability must be checked per artifact',
                'operation': op, 'targetSha256': payload['imageSha256']}
    if op == 'files':
        result = files(safe_path(req.get('path', ''), directory=True), offset)
        result['targetSha256'] = payload['imageSha256']; return result
    requested = req.get('path', 'firmware')
    if op in ('sbom', 'triage') and requested not in ('', 'firmware') and (WORK / requested).is_dir():
        path = safe_path(requested, directory=True)
        target_hash = payload['imageSha256']
    else:
        path = safe_path(requested)
        target_hash = digest(path)
    if op == 'triage':
        result = triage.scan(path, WORK, SAMPLE, offset, prepared=prepared_model(path) is not None)
    elif op == 'inventory':
        result = execute(['file', '-b', str(path)])
        result.update(size=path.stat().st_size, sha256=target_hash, formatProbe=firmware_formats.probe(path))
        with path.open('rb') as header_file:
            magic = header_file.read(4)
        if magic == b'\xd0\x0d\xfe\xed' and path.stat().st_size < 8 * 1024**2:
            result['deviceTree'] = execute(['dtc', '-I', 'dtb', '-O', 'dts', str(path)])
    elif op == 'regions':
        report = output / 'binwalk.json'
        result = {'formatProbe': firmware_formats.probe(path)}
        result.update(execute(['binwalk', '--quiet', '--search-all', '--threads', '1', '--log', str(report), str(path)]))
        if report.is_file():
            result['reportPath'] = str(report.relative_to(WORK))
            result['scope'] = 'signature candidates; confirm actual partition structure'
            if report.stat().st_size <= MAX_OUTPUT:
                try:
                    rows = json.loads(report.read_text())
                    candidates = [c for row in rows for c in row.get('Analysis', {}).get('file_map', [])]
                    result.update(signatureCount=len(candidates), signatures=candidates[:25], signaturesTruncated=len(candidates) > 25)
                except (ValueError, TypeError, AttributeError):
                    result['summaryError'] = 'cannot summarize producer report; read reportPath'
    elif op == 'read': result = read_page(path, offset)
    elif op == 'carve':
        length = req.get('length')
        if type(length) is not int or not 0 < length <= 1024**3 or offset + length > path.stat().st_size:
            raise ValueError('carve needs a positive length up to 1 GiB and a range wholly inside the source')
        carved = output / 'carved.bin'
        with path.open('rb') as source, carved.open('xb') as dest:
            source.seek(offset); remaining = length
            while remaining:
                data = source.read(min(remaining, 1024**2))
                if not data:
                    raise ValueError('source truncated during carve')
                dest.write(data); remaining -= len(data)
        result = {'status': 'complete', 'carvedArtifact': {'path': str(carved.relative_to(WORK)),
                  'sourceOffset': offset, 'size': length, 'sha256': digest(carved)},
                  'scope': 'Exact source byte range; format and partition interpretation remain unverified'}
    elif op == 'strings': result = string_page(path, offset, req.get('query', ''))
    elif op == 'rules': result = rules(path, offset)
    elif op == 'extract':
        target = output / 'extracted'
        target.mkdir(mode=0o700)
        (output / 'recursive').mkdir(mode=0o700)
        inspection = firmware_formats.probe(path)
        decoded = firmware_formats.extract_lzma(path, target, inspection)
        # A generic embedded stream may be only one of several partitions.
        # Keep scanning the original container in that case; only the fully
        # validated HiFlying envelope can be replaced by its whole payload.
        inner = decoded['path'] if 'path' in decoded and inspection.get('container') else path
        result = {'formatProbe': inspection, 'decoderStatus': decoded['status'], 'decoderAttempts': decoded['attempts']}
        if 'path' in decoded:
            result['decodedPayload'] = dict(decoded['payload'], path=str(decoded['path'].relative_to(WORK)),
                provenance='derived from source bytes; no filesystem or architecture is implied')
        extraction = execute(['unblob', '--process-num', '1', '--depth', '5', '--randomness-depth', '0',
                          '--report', str(output / 'unblob.json'), '--log', str(output / 'unblob.log'),
                          '--extract-dir', str(output / 'recursive'), str(inner)], output_tree=output)
        result.update(status='partial' if 'path' in decoded else extraction['status'], engine='firmware-extract',
                      recursiveExtraction=extraction, extractionSummary=firmware_formats.summarize_unblob(output / 'unblob.json'))
        if 'path' not in decoded:
            # Generic Unblob output remains available even when no bounded
            # LZMA candidate was accepted. Never interpret that as encryption.
            target = output / 'recursive'
        result['outputDirectory'] = str(target.relative_to(WORK))
        result['recursiveDirectory'] = str((output / 'recursive').relative_to(WORK))
        result['reportPath'] = str((output / 'unblob.json').relative_to(WORK))
        result['coverageNote'] = 'Analyze decodedPayload first when present, even without a filesystem (MCU/RTOS code may embed Web resources). Read producer report for unextracted ranges and dependency errors. High entropy or no extracted children does not prove encryption. Output modes are not original filesystem metadata.'
        if result['status'] == 'complete': result['status'] = 'partial'
    elif op == 'filesystem_metadata':
        result = execute(['unsquashfs', '-lln', str(path)])
        result['metadataOrigin'] = 'original-squashfs-inode-table'
        result['scope'] = 'SquashFS only; other filesystems require an explicit metadata parser'
    elif op == 'elf':
        result = execute(['readelf', '-W', '-h', '-l', '-S', '-d', '-s', str(path)])
    elif op == 'prepare_program':
        program, model = prepare_program(req, path, output)
        result = {'status': 'partial', 'programPath': str(program.relative_to(WORK)), 'analysisModel': model,
                  'scope': 'Byte-preserving conversion to an analysis load model; query the returned programPath next'}
    elif op == 'sbom':
        result = execute(['syft', ('dir:' if path.is_dir() else 'file:') + str(path), '-o', 'cyclonedx-json'])
        if result['status'] == 'complete':
            sbom = output / 'sbom.json'; sbom.write_text(result['stdout'])
            result['sbomPath'] = str(sbom.relative_to(WORK))
    elif op == 'cve':
        db_dir = resolve_grype_db_dir()
        env = dict(os.environ, GRYPE_DB_AUTO_UPDATE='false', GRYPE_CHECK_FOR_APP_UPDATE='false',
                   GRYPE_DB_CACHE_DIR=str(db_dir))
        result = execute(['grype', 'sbom:' + str(path), '-o', 'json'], env=env)
        result['scope'] = 'version matches require patch/configuration/reachability review; offline DB required'
    elif op == 'certificate': result = execute(['openssl', 'x509', '-in', str(path), '-noout', '-text', '-fingerprint', '-sha256'])
    elif op in REA_OPERATIONS: result = reverse(req, path, output)
    else: raise ValueError('operation is not allowed')
    model = prepared_model(path)
    if model and 'analysisModel' not in result:
        result = {'analysisModel': model, **result}
    result.update(operation=op, artifact=req.get('path', 'firmware'), request=req, targetSha256=target_hash,
                  analyzedAt=time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()))
    return result


def has_grype_db(directory):
    return directory.is_dir() and any(directory.rglob('vulnerability.db'))


def resolve_grype_db_dir():
    for candidate in (Path('/grype-db'), Path(os.environ.get('GRYPE_DB_CACHE_DIR', '/opt/grype-db')), Path('/opt/grype-db')):
        if has_grype_db(candidate):
            return candidate
    return Path(os.environ.get('GRYPE_DB_CACHE_DIR', '/opt/grype-db'))


def sync_grype_db():
    target = Path(os.environ.get('GRYPE_DB_CACHE_DIR', '/grype-db'))
    target.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ, GRYPE_DB_CACHE_DIR=str(target), GRYPE_DB_AUTO_UPDATE='true', GRYPE_CHECK_FOR_APP_UPDATE='false')
    result = execute(['grype', 'db', 'update'], timeout=900, env=env)
    result['dbDir'] = str(target)
    result['dbReady'] = has_grype_db(target)
    return result


def doctor():
    rows = []
    for command in ['file', 'unblob', 'binwalk', 'readelf', 'unsquashfs', 'ubireader_extract_files',
                    'jefferson', 'dtc', 'openssl', 'syft', 'grype', 'rea', 'java']:
        path = shutil.which(command)
        rows.append({'name': command, 'available': bool(path), 'detail': path or '未安装'})
    rows.append({'name': 'Ghidra', 'available': Path(os.environ.get('GHIDRA_INSTALL_DIR', '/missing')).is_dir(),
                 'detail': os.environ.get('GHIDRA_INSTALL_DIR', '未配置')})
    db_dir = resolve_grype_db_dir()
    db_ready = has_grype_db(db_dir)
    rows.append({'name': 'Grype offline DB', 'available': db_ready,
                 'detail': f'离线漏洞库就绪（{db_dir}）；扫描时不联网' if db_ready else '尚未同步离线 CVE 库；可执行 ./deploy.sh sync-firmware-db 按需下载'})
    try:
        import yara_x
        ready = True
    except ImportError:
        ready = False
    rows.append({'name': 'YARA-X', 'available': ready, 'detail': '候选规则，需上下文复核'})
    try:
        from unblob.handlers import BUILTIN_HANDLERS, BUILTIN_DIR_HANDLERS
        deps = sorted({d for h in (*BUILTIN_HANDLERS, *BUILTIN_DIR_HANDLERS)
                       if getattr(h, 'EXTRACTOR', None) for d in h.EXTRACTOR.get_dependencies()})
        missing = [d for d in deps if not shutil.which(d)]
        rows.append({'name': 'Unblob external extractors', 'available': not missing,
                     'detail': ('缺少: ' + ', '.join(missing)) if missing else f'{len(deps)} 个外部解包依赖可用'})
    except ImportError:
        rows.append({'name': 'Unblob external extractors', 'available': False, 'detail': 'Unblob 未安装'})
    return rows


if __name__ == '__main__':
    # CPU/RAM/container timeouts bound parsers; they are not AI turn budgets.
    # Sync mode may write the multi-GiB SQLite CVE DB into persistent storage.
    if sys.argv[1:] != ['sync-grype-db']:
        resource.setrlimit(resource.RLIMIT_FSIZE, (1024**3, 1024**3))
    signal.alarm(1750)
    try:
        if sys.argv[1:] == ['doctor']:
            response = doctor()
        elif sys.argv[1:] == ['sync-grype-db']:
            response = sync_grype_db()
        elif sys.argv[1:] == ['analyze']:
            response = analyze(json.load(sys.stdin))
        else:
            raise ValueError('unknown worker mode')
    except Exception as error:
        response = {'status': 'failed', 'error': str(error), 'coverage': 'incomplete'}
    encoded = json.dumps(response, ensure_ascii=False)
    if len(encoded.encode()) > 7 * 1024**2:
        encoded = json.dumps({'status': 'failed', 'error': 'evidence capacity exceeded; use a narrower query', 'coverage': 'incomplete'})
    print(encoded)
