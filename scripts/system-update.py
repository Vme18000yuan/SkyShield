#!/usr/bin/env python3
"""Upgrade an existing SkyShield deployment from the host terminal."""

import argparse
import contextlib
import datetime
import fcntl
import http.client
import importlib.util
import ipaddress
import json
import os
from pathlib import Path
import re
import shutil
import signal
import ssl
import stat
import subprocess
import sys
import tempfile
import time
import urllib.parse
import uuid

from release_source import COMPONENTS, REPOSITORY, latest_release_tag, published_image, published_images, resolve_registry

ROOT = Path(__file__).resolve().parent.parent
MODE = None
STATE = None
PORTABLE = False
PORTABLE_CONFIG = {}
PORTABLE_PROXY_KEYS = {
    "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
    "http_proxy", "https_proxy", "all_proxy", "no_proxy",
}
FIRMWARE_POLICY = None
ACTIVE = {"queued", "preparing", "backing_up", "updating", "restarting", "verifying"}
SECRET_NAMES = ("db_password", "jwt_secret", "ai_encryption_key")


def now():
    return datetime.datetime.now(datetime.timezone.utc).isoformat()


def private_json(path, value):
    if path.is_symlink():
        raise RuntimeError(f"状态文件不能是符号链接：{path}")
    fd, name = tempfile.mkstemp(prefix="." + path.name, dir=path.parent)
    temporary = Path(name)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as output:
            json.dump(value, output, ensure_ascii=False, indent=2)
            output.write("\n")
            output.flush()
            os.fsync(output.fileno())
        temporary.replace(path)
    finally:
        temporary.unlink(missing_ok=True)


def read_json(path, default=None):
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        return default


def directory(path):
    if path.is_symlink():
        raise RuntimeError(f"更新目录不能是符号链接：{path}")
    path.mkdir(exist_ok=True, mode=0o700)


def state_path(mode):
    return ROOT / ".local" / ("updater-local" if mode == "local" else "updater")


def import_deployment(name):
    path = ROOT / "scripts" / (name + ".py")
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def native():
    return import_deployment("local-deploy")


def command(args, *, cwd=None, env=None, output=None, log=None, timeout=1800):
    args = [str(value) for value in args]
    if args[0] == "git":
        args[1:1] = ["-c", "safe.directory=" + str(ROOT)]
    with subprocess.Popen(
        args, cwd=cwd or ROOT, env=env, text=True, start_new_session=True,
        stdout=output or log or subprocess.PIPE,
        stderr=log or subprocess.PIPE,
    ) as process:
        try:
            stdout, stderr = process.communicate(timeout=timeout)
        except (subprocess.TimeoutExpired, KeyboardInterrupt) as error:
            with contextlib.suppress(ProcessLookupError):
                os.killpg(process.pid, signal.SIGTERM)
            try:
                process.communicate(timeout=10)
            except subprocess.TimeoutExpired:
                with contextlib.suppress(ProcessLookupError):
                    os.killpg(process.pid, signal.SIGKILL)
                process.communicate()
            if isinstance(error, KeyboardInterrupt):
                raise
            raise RuntimeError(f"{args[0]} 执行超时，已停止该步骤。") from error
        if process.returncode:
            detail = f" {stderr.strip()}" if stderr and args[0] == "git" else ""
            raise RuntimeError(f"{args[0]} 执行失败（退出码 {process.returncode}）。{detail}")
        return stdout.strip() if stdout else ""


_DEFAULT_COMMAND = command


def docker_server_major():
    try:
        raw = command(["docker", "version", "--format", "{{.Server.Version}}"], timeout=10)
    except (RuntimeError, OSError):
        return 26
    match = re.match(r"^(\d+)\.", raw.strip())
    return int(match.group(1)) if match else 26


def compose(*, base_only=False, portable_file=None):
    if PORTABLE:
        path = portable_file or STATE / "compose.runtime.json"
        if portable_file is None and not path.is_file():
            path = ROOT / "compose.release.yaml"
        return ["docker", "compose", "--project-name", "tianqiong", "--project-directory", "/usr/local/share/skyshield", "-f", path]
    args = ["docker", "compose", "-f", ROOT / "compose.tianqiong.yaml"]
    if not base_only:
        args += ["-f", ROOT / "compose.hub.yaml"]
        for path in (ROOT / ".local/network/compose.network.yaml", state_path("docker") / "compose.release.json"):
            if path.is_file() and not path.is_symlink():
                args += ["-f", path]
    local_override = ROOT / ".local/compose.local.yaml"
    if local_override.is_file() and not local_override.is_symlink():
        args += ["-f", local_override]
    return args


def _inspect_container(service, *, base_only=False, allow_missing=False):
    if PORTABLE:
        ids = command(["docker", "ps", "--all", "--quiet", "--filter", "label=com.docker.compose.project=tianqiong", "--filter", "label=com.docker.compose.service=" + service], timeout=15).splitlines()
    else:
        ids = command(compose(base_only=base_only) + ["ps", "--all", "--quiet", service], timeout=15).splitlines()
    if allow_missing and not ids:
        return None
    if len(ids) != 1:
        raise RuntimeError(f"当前目录没有唯一的 Docker 服务容器：{service}。")
    info = json.loads(command(["docker", "inspect", ids[0]], timeout=15))[0]
    labels = info["Config"].get("Labels") or {}
    if PORTABLE:
        if labels.get("com.docker.compose.project") != "tianqiong" or labels.get("com.docker.compose.service") != service:
            raise RuntimeError("Docker 服务身份不匹配。")
        if service == "server" and labels.get("org.skyshield.deployment") != "portable":
            raise RuntimeError("便携更新不能用于源码部署或自动迁移部署方式。")
        return info
    directory_label = labels.get("com.docker.compose.project.working_dir")
    if not directory_label or Path(directory_label).resolve() != ROOT:
        raise RuntimeError("Docker 容器属于其他部署目录。请在原部署目录运行脚本。")
    return info


def container(service, *, base_only=False):
    return _inspect_container(service, base_only=base_only, allow_missing=False)


def optional_container(service, *, base_only=False):
    return _inspect_container(service, base_only=base_only, allow_missing=True)


def select_mode(explicit):
    if PORTABLE:
        if explicit not in (None, "docker"):
            raise RuntimeError("便携 Docker 更新只支持 --mode docker。")
        return "docker"
    if explicit:
        return explicit
    modes = []
    if (native().PGDATA / "PG_VERSION").is_file():
        modes.append("local")
    if shutil.which("docker") and (ROOT / "compose.tianqiong.yaml").is_file():
        try:
            container("postgres", base_only=True)
        except (RuntimeError, OSError):
            pass
        else:
            modes.append("docker")
    if len(modes) == 1:
        return modes[0]
    message = "同时发现本地和 Docker 部署" if modes else "无法确定现有部署方式"
    raise RuntimeError(message + "，请指定 --mode local 或 --mode docker。")


def local_revision():
    deployment = native()
    process = deployment.read_state().get("server")
    if deployment.alive(process):
        try:
            entries = Path("/proc", str(process["pid"]), "environ").read_bytes().split(b"\0")
        except OSError:
            return ""
        for entry in entries:
            if entry.startswith(b"SKYSHIELD_BUILD_REVISION="):
                return entry.partition(b"=")[2].decode("ascii", errors="replace")
        return ""
    return read_json(deployment.DATA / "build-revision.json", {}).get("revision", "")


def current_revision():
    if MODE == "local":
        revision = local_revision()
    else:
        revisions = set()
        for name in COMPONENTS:
            info = optional_container(name) if name == "bootstrap" else container(name)
            if info is None:
                continue
            revisions.add((info["Config"].get("Labels") or {}).get("org.opencontainers.image.revision", ""))
        revision = revisions.pop() if len(revisions) == 1 else ""
    return revision if isinstance(revision, str) and re.fullmatch(r"[0-9a-f]{40}", revision) else ""


@contextlib.contextmanager
def locked_deployment():
    for path in (ROOT / ".local", STATE, STATE / "socket"):
        directory(path)
    lock_path = ROOT / ".local/deployment.lock"
    with os.fdopen(os.open(lock_path, os.O_CREAT | os.O_WRONLY | os.O_NOFOLLOW, 0o600), "a") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as error:
            raise RuntimeError("部署或升级正在进行，请等待完成后再试。") from error
        yield


def previous_local_state():
    # The first local updater stored its record and maintenance marker in
    # the Docker state directory. Keep those backups and their paths intact.
    legacy = state_path("docker")
    if MODE == "local" and legacy.is_dir() and not legacy.is_symlink():
        try:
            if read_json(legacy / "daemon.json", {}).get("mode") == "local":
                return legacy
        except PermissionError:
            pass
    return None


def operation_records():
    candidates = [STATE, previous_local_state()]
    for path in candidates:
        if path is None:
            continue
        record_path = path / "operation.json"
        record = read_json(record_path)
        if not record:
            continue
        recorded_mode = record.get("mode") or read_json(path / "daemon.json", {}).get("mode", MODE)
        if recorded_mode == MODE:
            yield record_path, record


def retire_legacy_daemon(path):
    lock_path = path / "daemon.lock"
    if not lock_path.is_file():
        return
    with os.fdopen(os.open(lock_path, os.O_RDONLY | os.O_NOFOLLOW), "r") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            return
        except BlockingIOError:
            record = read_json(path / "daemon.json", {})
            pid = record.get("pid")
            if type(pid) is not int or pid <= 1 or record.get("root") != str(ROOT) or record.get("mode") != MODE:
                raise RuntimeError("有旧更新进程占用状态目录，请先由原部署用户停止它。") from None
            proc = Path("/proc", str(pid))
            tick = (proc / "stat").read_text().rsplit(")", 1)[1].split()[19]
            args = (proc / "cmdline").read_bytes().split(b"\0")
            old_command = os.fsencode(ROOT / "scripts/system-update.py")
            if proc.stat().st_uid != os.geteuid() or tick != record.get("startTicks") or args[1:5] != [old_command, b"serve", b"--mode", MODE.encode()]:
                raise RuntimeError("旧更新进程身份不匹配，请先由原部署用户停止它。") from None
            os.kill(pid, signal.SIGTERM)
            for _ in range(50):
                try:
                    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    return
                except BlockingIOError:
                    time.sleep(0.1)
    raise RuntimeError("旧更新进程未退出，请停止后重试。")


def retire_previous_updaters():
    for path in (STATE, previous_local_state()):
        if path is not None:
            retire_legacy_daemon(path)


def require_recovery_acknowledgement():
    for path, record in operation_records():
        if record["status"] in ACTIVE:
            # We hold the deployment lock, so a foreground operation cannot
            # still be applying migrations. Its last stage survives a kill.
            status = "failed" if record["status"] in {"queued", "preparing"} else "needs_recovery"
            record.update(status=status, message="上一次升级被中断，请检查日志和备份。", updatedAt=now())
            private_json(path, record)
        if record["status"] == "needs_recovery":
            raise RuntimeError("上一次升级需要恢复。请查看 ./update.sh status，确认恢复后再解除锁定。")


def git_is_ancestor(first, second):
    result = subprocess.run(
        ["git", "-c", "safe.directory=" + str(ROOT), "merge-base", "--is-ancestor", first, second],
        cwd=ROOT, capture_output=True, timeout=30,
    )
    if result.returncode not in (0, 1):
        raise RuntimeError("无法确认版本的 Git 提交关系，请检查源码历史和分支。")
    return result.returncode == 0


def same_release_source(first, second):
    return not command(["git", "diff", "--name-only", first, second, "--", ".", ":(exclude)updates"])


def may_upgrade_from(previous, target):
    return git_is_ancestor(previous, target) or (
        git_is_ancestor(target, previous) and same_release_source(target, previous)
    )


def checkout_revision():
    if not (ROOT / ".git").exists():
        raise RuntimeError("升级需要项目的 Git 克隆目录。")
    if command(["git", "rev-parse", "--show-toplevel"], timeout=10) != str(ROOT):
        raise RuntimeError("请在 SkyShield 的原 Git 克隆目录执行升级。")
    return command(["git", "rev-parse", "HEAD"], timeout=10)


def clean_checkout():
    revision = checkout_revision()
    if command(["git", "status", "--porcelain", "--untracked-files=normal"], timeout=30):
        raise RuntimeError("源码存在未提交修改。请先提交或保存修改。")
    return revision


def latest_release():
    tag = latest_release_tag()
    ref = "refs/tags/" + tag
    command(["git", "check-ref-format", ref], timeout=10)
    for attempt in range(3):
        try:
            command(["git", "-c", "http.version=HTTP/1.1", "fetch", "--no-tags", REPOSITORY, ref], timeout=180)
            break
        except RuntimeError:
            if attempt == 2:
                raise
            print(f"获取发布源码失败，重试（{attempt + 2}/3）；现有服务继续运行。", flush=True)
            time.sleep(attempt + 1)
    revision = command(["git", "rev-parse", "FETCH_HEAD^{commit}"], timeout=10)
    return {"tag": tag, "version": tag.removeprefix("v"), "revision": revision, "images": {}}


def database_command(program, *args):
    if MODE == "docker":
        return ["docker", "exec", container("postgres")["Id"], program, "-U", "tianqiong", "-d", "tianqiong", *args], None
    deployment = native()
    return [
        deployment.pg_binary(program), "-h", "127.0.0.1", "-p", str(deployment.PG_PORT),
        "-U", "postgres", "-d", deployment.DB_NAME, *args,
    ], deployment.environment()


def query(sql, log=None):
    args, env = database_command("psql", "-X", "-v", "ON_ERROR_STOP=1", "-Atc", sql)
    if log is None:
        return command(args, env=env, timeout=30)
    # Keep the result separate from PostgreSQL diagnostics.
    with tempfile.TemporaryFile(mode="w+") as result:
        command(args, env=env, output=result, log=log, timeout=30)
        result.seek(0)
        return result.read().strip()


def ensure_idle(log):
    sql = """SELECT
      (SELECT count(*) FROM scan_task WHERE status IN ('pending','running')) +
      (SELECT count(*) FROM ai_run WHERE status IN ('running','stopping') AND lease_until > clock_timestamp()) +
      (SELECT count(*) FROM ai_task WHERE (queued OR status='running') AND deleted_at IS NULL)
    """
    if query(sql, log) != "0":
        raise RuntimeError("存在待处理或运行中的任务，请结束任务后重试。")


def bridge_portable_maintenance(log, cleanup):
    # Releases before the standalone updater did not mount its state volume.
    # Put the same maintenance marker in that running container before the
    # final idle check, so it cannot accept a new task during the first upgrade.
    info = container("server")
    if not info["State"].get("Running"):
        return
    if any(m.get("Name") == "tianqiong_update_state" and m.get("Destination") == "/run/skyshield-updater" for m in info.get("Mounts", [])):
        return
    identity = info["Id"]
    command(["docker", "exec", "--user", "0", identity, "mkdir", "-p", "/run/skyshield-updater"], log=log, timeout=15)
    command(["docker", "cp", STATE / "socket/maintenance", identity + ":/run/skyshield-updater/maintenance"], log=log, timeout=15)

    def remove_marker():
        with contextlib.suppress(RuntimeError, OSError):
            command(["docker", "exec", "--user", "0", identity, "rm", "-f", "/run/skyshield-updater/maintenance"], log=log, timeout=15)

    cleanup.callback(remove_marker)


def preflight(log):
    secret_dir = ROOT / ".local/secrets"
    docker_root = None
    if MODE == "local":
        deployment = native()
        if not (deployment.PGDATA / "PG_VERSION").is_file() or not deployment.BIN.is_dir():
            raise RuntimeError("未找到现有本地部署，请在原部署目录运行。")
        secret_dir = deployment.SECRETS
        deployment.go_binary()
        for program in ("node", "pnpm"):
            deployment.executable(program)
        state = deployment.read_state()
        for name in ("agent", "frontend", "server"):
            if deployment.alive(state.get(name)) and not state[name].get("owned"):
                raise RuntimeError(f"{name} 由其他方式启动，请先由原启动方式停止。")
    else:
        info = json.loads(command(["docker", "info", "--format", "{{json .}}"], timeout=15))
        if info.get("OSType") != "linux" or info.get("Architecture") not in ("x86_64", "amd64"):
            raise RuntimeError("SkyShield 发布镜像目前仅支持 Linux amd64。")
        docker_root = info.get("DockerRootDir")
        for service in ("postgres", "redis", "loki", "agent"):
            command(["docker", "image", "inspect", container(service)["Image"]], log=log, timeout=30)
    for name in SECRET_NAMES:
        path = secret_dir / name
        if path.is_symlink() or not path.is_file() or not path.stat().st_size:
            raise RuntimeError(f"部署密钥缺失或无效：{path}")
    try:
        if MODE == "local" and Path(query("SHOW data_directory", log)).resolve() != deployment.PGDATA.resolve():
            raise RuntimeError("当前 PostgreSQL 数据目录与本地部署不匹配。")
        database_bytes = int(query("SELECT pg_database_size(current_database())", log))
    except (RuntimeError, ValueError) as error:
        raise RuntimeError("无法验证现有数据库。请使用原部署配置启动 PostgreSQL 后重试。") from error
    if shutil.disk_usage(ROOT).free < database_bytes + 10 * 1024**3:
        raise RuntimeError("磁盘可用空间不足以保存数据库备份并预留 10 GiB。")
    if docker_root and os.path.isdir(docker_root):
        try:
            if os.stat(docker_root).st_dev != os.stat(ROOT).st_dev:
                if shutil.disk_usage(docker_root).free < 4 * 1024**3:
                    raise RuntimeError(f"Docker 镜像存储目录 {docker_root} 可用空间不足 4 GiB，请先清理磁盘后重试。")
        except OSError:
            pass
    ensure_idle(log)


def stop_applications(log):
    if MODE == "docker":
        for name in ("agent", "nginx", "frontend", "server"):
            command(["docker", "stop", "--time", "60", container(name)["Id"]], log=log, timeout=90)
        return
    deployment = native()
    with (deployment.DATA / "local-deploy.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        state = deployment.read_state()
        for name in ("agent", "frontend", "server"):
            deployment.stop_managed(state, name)


def backup_database(destination, log):
    dump = destination / "database.dump"
    args, env = database_command("pg_dump", "-Fc")
    with dump.open("xb") as output:
        dump.chmod(0o600)
        command(args, env=env, output=output, log=log, timeout=1800)
        output.flush()
        os.fsync(output.fileno())
    with dump.open("rb") as source:
        if source.read(5) != b"PGDMP":
            raise RuntimeError("数据库备份格式无效。")
    env_file = ROOT / ".env"
    if env_file.is_file():
        shutil.copy2(env_file, destination / ".env")
    secrets = native().SECRETS if MODE == "local" else ROOT / ".local/secrets"
    shutil.copytree(secrets, destination / "secrets")
    if MODE == "local":
        deployment = native()

        def retain_binary(source, target):
            try:
                os.link(source, target)
            except OSError:
                shutil.copy2(source, target)
            return target

        shutil.copytree(deployment.BIN, destination / "bin", copy_function=retain_binary, symlinks=True)
        for name in ("frontend-build.json", "build-revision.json"):
            source = deployment.DATA / name
            if source.is_file():
                shutil.copy2(source, destination / name)
    else:
        previous_images = {}
        for name in COMPONENTS:
            info = optional_container(name) if name == "bootstrap" else container(name)
            if info is not None:
                previous_images[name] = info["Image"]
        private_json(destination / "previous-images.json", previous_images)
        override = STATE / "compose.release.json"
        if override.is_file():
            shutil.copy2(override, destination / override.name)
        for relative in (".local/compose.local.yaml", ".local/network/compose.network.yaml", ".local/portable-runtime.json"):
            source = ROOT / relative
            if source.is_file() and not source.is_symlink():
                shutil.copy2(source, destination / source.name)
        if PORTABLE and (STATE / "compose.runtime.json").is_file():
            shutil.copy2(STATE / "compose.runtime.json", destination / "compose.runtime.json")


def image_overlay(images, *, network_enabled):
    services = {name: {"image": images[name]} for name in COMPONENTS}
    bootstrap_services = ("migrate", "volume-preflight", "cert-init")
    if network_enabled:
        bootstrap_services += ("network-helper",)
    services.update({name: {"image": images["bootstrap"]} for name in bootstrap_services})
    return {"services": services}


def prepare_portable_runtime(target, log, *, compose_file=None, destination=None):
    # Render the release first, then replace port arrays. Compose's normal merge
    # would append an old/default published port instead of replacing it.
    env = dict(os.environ, SKYSHIELD_IMAGE_TAG=target["tag"])
    spec = json.loads(command(["docker", "compose", "--env-file", "/dev/null", "--project-name", "tianqiong", "-f", compose_file or ROOT / "compose.release.yaml", "--profile", "tools", "config", "--format", "json"], env=env))
    saved_env = PORTABLE_CONFIG.get("environment", {})
    retained_env = {key: value for key, value in saved_env.items() if key not in PORTABLE_PROXY_KEYS}
    # Accept legacy snapshots, but keep their proxy only on initialization.
    bootstrap_env = {key: value for key, value in saved_env.items() if key in PORTABLE_PROXY_KEYS}
    bootstrap_env.update({key: value for key, value in PORTABLE_CONFIG.get("bootstrapEnvironment", {}).items()
                          if key in PORTABLE_PROXY_KEYS})
    for name, service in spec["services"].items():
        component = "bootstrap" if name in ("init", "migrate", "cert-init", "volume-preflight", "bootstrap") else name
        if component in target["images"]:
            service["image"] = target["images"][component]
        if name in ("server", "bootstrap", "migrate", "cert-init"):
            service.setdefault("environment", {}).update(retained_env)
        if name == "bootstrap":
            service.setdefault("environment", {}).update(bootstrap_env)
        else:
            service.setdefault("environment", {}).update({key: "" for key in PORTABLE_PROXY_KEYS})
        if name == "agent" and retained_env.get("ENGINE_INSTALL_REGISTRY"):
            service.setdefault("environment", {})["ENGINE_INSTALL_REGISTRY"] = retained_env["ENGINE_INSTALL_REGISTRY"]
        if name in PORTABLE_CONFIG.get("ports", {}):
            service["ports"] = PORTABLE_CONFIG["ports"][name]
        if name in ("server", "bootstrap", "migrate") and "firmware-worker" in target["images"]:
            service.setdefault("environment", {})["SKYSHIELD_FIRMWARE_WORKER_IMAGE"] = target["images"]["firmware-worker"]
    for name, aliases in PORTABLE_CONFIG.get("extraNetworks", {}).items():
        spec.setdefault("networks", {})[name] = {"name": name, "external": True}
        spec["services"]["server"].setdefault("networks", {})[name] = {"aliases": aliases}
    if docker_server_major() >= 26:
        spec.setdefault("volumes", {})["update_state"] = {"name": "tianqiong_update_state", "external": True}
        spec["services"]["server"].setdefault("volumes", []).append({
            "type": "volume", "source": "update_state", "target": "/run/skyshield-updater", "read_only": True,
            "volume": {"subpath": "source/.local/updater/socket"},
        })
    else:
        print("提示：检测到宿主机 Docker Engine < 26，跳过 volume.subpath 挂载并改用维护标记桥接模式。", flush=True)
    destination = destination or STATE / "compose.runtime.json"
    private_json(destination, spec)
    command(["docker", "compose", "--project-name", "tianqiong", "-f", destination, "config", "--quiet"], log=log, timeout=30)


def bootstrap_uses_loopback_proxy(service):
    for key, value in service.get("environment", {}).items():
        if key.lower() not in ("http_proxy", "https_proxy", "all_proxy") or not value:
            continue
        host = urllib.parse.urlsplit(value).hostname or ""
        if host.lower().rstrip(".") == "localhost":
            return True
        try:
            if ipaddress.ip_address(host).is_loopback:
                return True
        except ValueError:
            continue
    return False


def start_portable_runtime(log):
    args = compose()
    up = ["up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "900"]
    spec = read_json(STATE / "compose.runtime.json")
    bootstrap = spec["services"]["bootstrap"]
    if not bootstrap_uses_loopback_proxy(bootstrap):
        command(args + up, log=log, timeout=1200)
        return

    # Match deploy.sh: only the one-shot container needs the host's loopback.
    # Resolve the private DB address after Compose has applied any DB changes.
    bootstrap.pop("networks", None)
    bootstrap["network_mode"] = "host"
    if bootstrap["environment"].get("DB_HOST") == "postgres":
        command(args + up + ["postgres"], log=log, timeout=1200)
        network = container("postgres")["NetworkSettings"]["Networks"].get("tianqiong_default", {})
        bootstrap["environment"]["DB_HOST"] = str(ipaddress.IPv4Address(network.get("IPAddress", "")))
    # Never persist a transient bridge IP in the saved deployment configuration.
    with tempfile.TemporaryDirectory(prefix="bootstrap-", dir=STATE) as stage:
        runtime = Path(stage) / "compose.json"
        private_json(runtime, spec)
        command(compose(portable_file=runtime) + up, log=log, timeout=1200)


def has_local_firmware_worker():
    try:
        server = optional_container("server")
        if server is not None:
            for item in server["Config"].get("Env", []):
                if item.startswith("SKYSHIELD_FIRMWARE_WORKER_IMAGE="):
                    ref = item.partition("=")[2].strip()
                    if ref:
                        try:
                            command(["docker", "image", "inspect", ref], timeout=10)
                            return True
                        except RuntimeError:
                            pass
                    break
        ids = command(["docker", "images", "--quiet", "--filter", "reference=*skyshield-firmware-worker*"], timeout=10).splitlines()
        return bool([item for item in ids if item.strip()])
    except (RuntimeError, OSError):
        return False


def should_pull_firmware():
    explicit = FIRMWARE_POLICY
    if explicit is None:
        raw = os.environ.get("SKYSHIELD_PREPULL_FIRMWARE", "").strip().lower()
        if raw in ("1", "true", "yes"):
            explicit = True
        elif raw in ("0", "false", "no"):
            explicit = False
    major = docker_server_major()
    if explicit is True:
        if major < 26:
            raise RuntimeError("固件安全工作台需要 Docker Engine 26 或更高版本（当前检测到 " + str(major) + ".x）。")
        return True
    if explicit is False or major < 26:
        return False
    return has_local_firmware_worker()


def _load_deploy_pull():
    path = Path(__file__).with_name("deploy-pull.py")
    if not path.is_file():
        return None
    spec = importlib.util.spec_from_file_location("deploy_pull", path)
    if spec is None or spec.loader is None:
        return None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def _socket_puller_ready():
    if os.environ.get("SKYSHIELD_PULL_BACKEND", "auto").strip().lower() == "cli":
        return None, None
    if command is not _DEFAULT_COMMAND:
        return None, None
    sock_path = os.environ.get("SKYSHIELD_DOCKER_SOCK_INTERNAL") or "/var/run/docker.sock"
    try:
        mode = os.stat(sock_path).st_mode
    except OSError:
        return None, None
    if not stat.S_ISSOCK(mode) or not os.access(sock_path, os.R_OK | os.W_OK):
        return None, None
    return _load_deploy_pull(), sock_path


def _parse_int_env(name, default, low, high):
    try:
        value = int(os.environ.get(name, str(default)))
    except ValueError:
        return default
    return max(low, min(high, value))


def pull_images_with_progress(items, label, log, *, platform="linux/amd64"):
    deduped = []
    seen = set()
    for name, ref in items:
        if ref and ref not in seen:
            seen.add(ref)
            deduped.append((name, ref))
    if not deduped:
        return
    puller, sock_path = _socket_puller_ready()
    if puller is not None and sock_path:
        progress = os.environ.get("SKYSHIELD_PULL_PROGRESS", "auto").strip().lower()
        if progress == "auto":
            progress = "tty" if (sys.stderr.isatty() and os.environ.get("TERM", "dumb") != "dumb") else "plain"
        if progress not in ("tty", "plain", "raw"):
            progress = "plain"
        width = _parse_int_env("COLUMNS", 100, 40, 240)
        concurrency = _parse_int_env("SKYSHIELD_PULL_CONCURRENCY", 2, 1, 6)
        attempts = _parse_int_env("SKYSHIELD_PULL_ATTEMPTS", 3, 1, 20)
        idle_timeout = _parse_int_env("SKYSHIELD_PULL_IDLE_TIMEOUT", 300, 0, 86400)
        log_dir = STATE if STATE and STATE.is_dir() else None
        fd, pull_log_path = tempfile.mkstemp(prefix=".pull-", suffix=".log", dir=log_dir)
        os.close(fd)
        try:
            supervisor = puller.PullSupervisor(
                socket_path=sock_path,
                images=[ref for _, ref in deduped],
                label=label,
                mode=progress,
                width=width,
                concurrency=concurrency,
                attempts=attempts,
                idle_timeout=idle_timeout,
                retry_delay=5.0,
                log_path=pull_log_path,
                platform=platform,
            )
            ok = supervisor.run()
            if log is not None:
                try:
                    data = Path(pull_log_path).read_bytes()
                    if data:
                        log.write(data)
                        log.flush()
                except OSError:
                    pass
            if not ok:
                raise RuntimeError(f"拉取{label}失败，请查看更新日志并检查网络或镜像仓库。")
            return
        finally:
            Path(pull_log_path).unlink(missing_ok=True)
    for name, ref in deduped:
        print(f"准备 {name} 镜像。", flush=True)
        ensure_image(ref, log)


def prepare_images(target, log):
    target["images"] = published_images(target["revision"])
    pull_names = list(COMPONENTS)
    if PORTABLE:
        pull_fw = should_pull_firmware()
        try:
            target["images"]["firmware-worker"] = published_image("firmware-worker", target["revision"])
        except RuntimeError:
            if pull_fw:
                raise
            reg = resolve_registry()
            target["images"]["firmware-worker"] = f"{reg}/skyshield-firmware-worker:sha-{target['revision'][:12]}"
            print("提示：未获取到新版固件镜像摘要，跳过固件镜像预拉取。", flush=True)
        if pull_fw:
            pull_names.append("firmware-worker")
        else:
            print("跳过固件安全分析镜像预拉取（本机未启用固件工作台；后续可运行 ./deploy.sh pull-firmware 或 ./update.sh --with-firmware）。", flush=True)
    target["requiredImages"] = list(pull_names)
    pull_images_with_progress([(name, target["images"][name]) for name in pull_names], "应用镜像", log, platform="linux/amd64")
    for name in pull_names:
        image = target["images"][name]
        info = json.loads(command(["docker", "image", "inspect", image], timeout=15))[0]
        if (info["Os"], info["Architecture"]) != ("linux", "amd64") or (info["Config"].get("Labels") or {}).get("org.opencontainers.image.revision") != target["revision"]:
            raise RuntimeError("拉取的 Docker 镜像与发布源码不匹配。")


def ensure_image(image, log):
    if "@sha256:" in image:
        try:
            command(["docker", "image", "inspect", image], timeout=15)
        except RuntimeError:
            pass
        else:
            print("  已缓存相同摘要，复用现有镜像。", flush=True)
            return
    for attempt in range(3):
        try:
            command(["docker", "pull", "--platform", "linux/amd64", image], log=log)
            return
        except RuntimeError:
            if attempt == 2:
                raise
            print(f"  下载失败，正在重试（{attempt + 2}/3）；现有服务继续运行。", flush=True)
            time.sleep(attempt + 1)


def prepare_runtime_images(target, network_enabled, log):
    # Resolve the target Compose files before switching the checkout or stopping
    # applications. A missing infrastructure image must fail while still online.
    with tempfile.TemporaryDirectory(prefix="compose-preflight-", dir=STATE) as temporary:
        stage = Path(temporary)
        files = ("compose.release.yaml",) if PORTABLE else ("compose.tianqiong.yaml", "compose.hub.yaml")
        args = ["docker", "compose", "--project-name", "tianqiong", "--project-directory", ROOT]
        for name in files:
            path = stage / name
            path.write_text(command(["git", "show", target["revision"] + ":" + name], timeout=30), encoding="utf-8")
            args += ["-f", path]
        if not PORTABLE:
            network = ROOT / ".local/network/compose.network.yaml"
            if network.is_file() and not network.is_symlink():
                args += ["-f", network]
            override = stage / "images.json"
            private_json(override, image_overlay(target["images"], network_enabled=network_enabled))
            args += ["-f", override]
            local = ROOT / ".local/compose.local.yaml"
            if local.is_file() and not local.is_symlink():
                args += ["-f", local]
        env = dict(os.environ, SKYSHIELD_IMAGE_TAG="sha-" + target["revision"][:12])
        spec = json.loads(command(args + ["config", "--format", "json"], env=env))
        if not PORTABLE:
            for name in COMPONENTS:
                if spec["services"][name]["image"] != target["images"][name]:
                    raise RuntimeError(f"本地 Compose 配置覆盖了 {name} 的发布镜像，请先处理该覆盖后再升级。")
        known = set(target["images"].values())
        dep_items = []
        for name, service in spec["services"].items():
            image = service.get("image")
            if PORTABLE and name in (*COMPONENTS, "init", "migrate", "cert-init", "volume-preflight", "firmware-worker"):
                continue  # The verified digest replaces this tag at cutover.
            if image and image not in known:
                dep_items.append((f"依赖服务 {name}", image))
                known.add(image)
        if dep_items:
            pull_images_with_progress(dep_items, "依赖服务镜像", log, platform="linux/amd64")
        if PORTABLE:
            prepare_portable_runtime(target, log, compose_file=stage / "compose.release.yaml", destination=STATE / "compose.next.json")


def probe_nginx_ready(info):
    if info["State"].get("Health"):
        return info["State"]["Health"].get("Status") == "healthy"
    host = "127.0.0.1"
    port = None
    bindings = (info.get("HostConfig", {}).get("PortBindings") or {}).get("443/tcp") or []
    for binding in bindings:
        if binding.get("HostPort"):
            port = int(binding["HostPort"])
            bind_ip = (binding.get("HostIp") or "").strip()
            if bind_ip and bind_ip not in ("0.0.0.0", "::", "[::]"):
                host = bind_ip
            break
    if port is None and info.get("HostConfig", {}).get("NetworkMode") == "host":
        raw_port = PORTABLE_CONFIG.get("environment", {}).get("PUBLIC_PORT") or os.environ.get("PUBLIC_PORT") or "8443"
        try:
            port = int(raw_port)
        except ValueError:
            port = 8443
    if port is None:
        return True
    context = ssl._create_unverified_context()
    conn = http.client.HTTPSConnection(host, port, timeout=5, context=context)
    try:
        conn.request("GET", "/health")
        resp = conn.getresponse()
        resp.read(256)
        return 200 <= resp.status < 500
    except (OSError, http.client.HTTPException):
        return False
    finally:
        conn.close()


def verify_runtime(target, log):
    if MODE == "local":
        deployment = native()
        if (current_revision() != target["revision"]
                or not deployment.http_ready(deployment.HTTP_PORT, "/healthChecks/readiness")
                or not deployment.http_ready(deployment.FRONTEND_PORT, "/")):
            raise RuntimeError("本地服务健康检查或源码版本检查未通过。")
        return
    required = target.get("requiredImages") or list(target["images"].keys())
    expected = {name: json.loads(command(["docker", "image", "inspect", target["images"][name]], timeout=15))[0]["Id"]
                for name in required}
    deadline = time.monotonic() + 300
    while time.monotonic() < deadline:
        healthy = True
        for name in COMPONENTS:
            info = container(name)
            state = info["State"]
            if name == "bootstrap":
                healthy &= state["Status"] == "exited" and state["ExitCode"] == 0
            elif name == "nginx":
                healthy &= state["Running"] and probe_nginx_ready(info)
            else:
                healthy &= state["Running"] and state.get("Health", {}).get("Status", "healthy") == "healthy"
            healthy &= info["Image"] == expected[name]
        for name in (("init", "migrate", "volume-preflight", "cert-init") if PORTABLE else ("migrate", "volume-preflight", "cert-init")):
            info = container(name)
            state = info["State"]
            healthy &= state["Status"] == "exited" and state["ExitCode"] == 0 and info["Image"] == expected["bootstrap"]
        healthy &= container("agent")["State"]["Running"]
        if healthy and query(
            "SELECT count(*) FROM agent a JOIN agent_runtime_status s ON s.agent_id=a.id "
            "JOIN deployment_agent_bootstrap b ON b.instance_id=a.instance_id "
            "WHERE a.status='online' AND s.last_heartbeat>now()-interval '1 minute'", log,
        ) != "0":
            return
        time.sleep(3)
    raise RuntimeError("新版本服务、镜像或 Agent 健康检查未通过。")


def prune_frontend_builds(backup):
    frontend = ROOT / "frontend"
    if MODE != "local" or not frontend.is_dir():
        return
    current = native().active_frontend_stage()
    previous = read_json(backup / "frontend-build.json", {}).get("stage")
    keep = {current, previous}
    for process in Path("/proc").glob("[0-9]*"):
        try:
            if (process / "cwd").resolve() != frontend:
                continue
            for item in (process / "environ").read_bytes().split(b"\0"):
                if item.startswith(b"SKYSHIELD_NEXT_STAGE_DIR="):
                    keep.add(os.fsdecode(item.partition(b"=")[2]))
        except OSError:
            pass
    for path in frontend.glob(".next-skyshield-stage-*"):
        if path.name not in keep and not path.is_symlink() and path.is_dir() and re.fullmatch(r"\.next-skyshield-stage-[A-Za-z0-9-]+", path.name):
            shutil.rmtree(path)
            (frontend / ("tsconfig." + path.name + ".json")).unlink(missing_ok=True)


def prune_successful_backups(current):
    for path in STATE.glob("operation-*"):
        if path == current or path.is_symlink() or not path.is_dir():
            continue
        record = read_json(path / "operation.json", {})
        previous = read_json(path / "previous.json", {})
        if record.get("status") == "succeeded" and (record.get("mode") or previous.get("mode")) == MODE:
            shutil.rmtree(path)


def set_stage(operation, folder, status, message):
    operation.update(status=status, message=message, updatedAt=now())
    private_json(STATE / "operation.json", operation)
    private_json(folder / "operation.json", operation)
    print(message, flush=True)


def install(target, previous, running, network_enabled):
    operation = {"id": str(uuid.uuid4()), "mode": MODE, "version": target["version"], "revision": target["revision"], "createdAt": now()}
    folder = STATE / ("operation-" + operation["id"])
    directory(folder)
    operation["logFile"] = str(folder / "update.log")
    stopped = False
    try:
        with (folder / "update.log").open("xb") as log, contextlib.ExitStack() as cleanup:
            set_stage(operation, folder, "preparing", "检查现有部署、任务和备份空间。")
            preflight(log)
            if MODE == "docker":
                print("校验并拉取新版本的 Docker 镜像。", flush=True)
                prepare_images(target, log)
                prepare_runtime_images(target, network_enabled, log)
            if clean_checkout() != previous:
                raise RuntimeError("准备期间源码发生变更，请重新运行升级。")
            private_json(folder / "target.json", target)
            private_json(folder / "previous.json", {"revision": previous, "runtimeRevision": running, "mode": MODE})
            for location in (STATE, previous_local_state()):
                if location is None:
                    continue
                directory(location / "socket")
                marker = location / "socket/maintenance"
                private_json(marker, {"operationId": operation["id"]})
                cleanup.callback(marker.unlink, missing_ok=True)
            if PORTABLE:
                bridge_portable_maintenance(log, cleanup)
            ensure_idle(log)
            set_stage(operation, folder, "backing_up", "停止应用并备份数据库、密钥和配置。")
            stopped = True
            stop_applications(log)
            backup_database(folder, log)
            command(["git", "update-ref", "refs/skyshield/rollback", previous], log=log, timeout=15)
            set_stage(operation, folder, "updating", f"安装 SkyShield {target['tag']}。")
            if git_is_ancestor(previous, target["revision"]) and previous != target["revision"]:
                command(["git", "-c", "core.hooksPath=/dev/null", "merge", "--ff-only", target["revision"]], log=log, timeout=120)
            env = dict(os.environ, SKYSHIELD_UPDATER_CHILD="1")
            if MODE == "docker":
                if PORTABLE:
                    # The preserved configuration was validated while services
                    # were still running; back up the old file before replacing it.
                    (STATE / "compose.next.json").replace(STATE / "compose.runtime.json")
                    start_portable_runtime(log)
                else:
                    private_json(STATE / "compose.release.json", image_overlay(target["images"], network_enabled=network_enabled))
                    env["SKYSHIELD_IMAGE_TAG"] = "sha-" + target["revision"][:12]
                    env["SKYSHIELD_UPDATER_IMAGES_READY"] = "1"
                    command(["bash", ROOT / "docker.sh", "pull"], env=env, log=log, timeout=3600)
            else:
                env["SKYSHIELD_UPDATE_REVISION"] = target["revision"]
                command(["pnpm", "install", "--frozen-lockfile"], cwd=ROOT / "frontend", env=env, log=log)
                command(["bash", ROOT / "local.sh", "start", "--no-tools-install"], env=env, log=log, timeout=7200)
            set_stage(operation, folder, "verifying", "验证新版本服务。")
            verify_runtime(target, log)
            private_json(STATE / "installed.json", {"revision": target["revision"], "version": target["version"], "installedAt": now(), "mode": MODE})
            set_stage(operation, folder, "succeeded", f"升级完成：SkyShield {target['tag']}。备份位于 {folder}")
            if MODE == "docker":
                print("提示：如需释放旧版本镜像占用的磁盘空间，可按需运行 docker image prune。", flush=True)
            try:
                prune_frontend_builds(folder)
                prune_successful_backups(folder)
            except (OSError, RuntimeError, ValueError) as error:
                print(f"未能清理部分历史构建或备份：{error}", file=sys.stderr)
    except (Exception, KeyboardInterrupt) as error:
        message = "升级已中断。" if isinstance(error, KeyboardInterrupt) else str(error)
        set_stage(operation, folder, "needs_recovery" if stopped else "failed", message)
        hint = "应用已进入停机或安装阶段，请按文档恢复。" if stopped else "升级未进入停机阶段。"
        raise RuntimeError(f"{hint} 日志：{operation['logFile']}") from error


def upgrade(confirmed):
    with locked_deployment():
        require_recovery_acknowledgement()
        previous = checkout_revision()
        if PORTABLE:
            settings = {"SKYSHIELD_INHERIT_HOST_NETWORK": "0"}
        else:
            module = import_deployment("deployment-network")
            settings = module.settings(ROOT)
            os.environ.update({key: settings[key] for key in module.PROXY_KEYS if key in settings})
        target = latest_release()
        running = current_revision()
        revision = target["revision"]
        if not may_upgrade_from(previous, revision) or (running and not may_upgrade_from(running, revision)):
            raise RuntimeError("当前源码或部署版本与发布版本分叉，或已领先发布版本，无法快进升级。")
        if running == revision:
            retire_previous_updaters()
            print(f"已是最新正式版 SkyShield {target['tag']}（{revision[:12]}），本次未切换版本。")
            if MODE == "docker":
                print("应用镜像跟随 GitHub 正式版，单独更新 Docker Hub 的 latest 标签不会触发升级。")
            return
        if clean_checkout() != previous:
            raise RuntimeError("检查期间源码发生变更，请重新运行升级。")
        inherit = settings.get("SKYSHIELD_INHERIT_HOST_NETWORK", "1")
        if MODE == "docker" and inherit not in ("0", "1"):
            raise RuntimeError("SKYSHIELD_INHERIT_HOST_NETWORK 只能是 0 或 1。")
        print(f"部署方式 {MODE}，目标 SkyShield {target['tag']} ({revision[:12]})。升级会暂时中断服务。", flush=True)
        if not confirmed:
            if not sys.stdin.isatty():
                raise RuntimeError("请在终端确认升级，或显式传入 --confirm。")
            if input("确认升级？[y/N] ").strip().lower() not in {"y", "yes"}:
                print("已取消升级。")
                return
        retire_previous_updaters()
        require_recovery_acknowledgement()
        install(target, previous, running, network_enabled=inherit == "1")


def acknowledge_recovery():
    with locked_deployment():
        records = [(path, record) for path, record in operation_records() if record["status"] == "needs_recovery" or record["status"] in ACTIVE]
        if not records:
            raise RuntimeError("没有需要确认的恢复操作。")
        if PORTABLE:
            info = optional_container("server")
            if info is not None:
                shared_marker = any(m.get("Name") == "tianqiong_update_state" and m.get("Destination") == "/run/skyshield-updater" for m in info.get("Mounts", []))
                if info["State"].get("Running") and not shared_marker:
                    command(["docker", "exec", "--user", "0", info["Id"], "rm", "-f", "/run/skyshield-updater/maintenance"], timeout=15)
        for path, record in records:
            retire_legacy_daemon(path.parent)
            record.update(status="failed", message="管理员已确认恢复，可以重新升级。", updatedAt=now(), recoveryAcknowledgedAt=now())
            private_json(path, record)
            (path.parent / "socket/maintenance").unlink(missing_ok=True)
        print("已解除恢复锁定。")


def interrupt(_signal, _frame):
    raise KeyboardInterrupt


def main():
    global MODE, STATE, FIRMWARE_POLICY
    parser = argparse.ArgumentParser(prog="update.sh", description="在部署主机上安装 SkyShield 最新正式版本。")
    parser.add_argument("action", nargs="?", default="upgrade", metavar="{upgrade,status,acknowledge-recovery}",
                        choices=("upgrade", "apply", "status", "acknowledge-recovery", "serve"))
    parser.add_argument("--mode", choices=("local", "docker"), help="本地或 Docker 部署；省略时自动识别")
    parser.add_argument("--confirm", action="store_true", help="明确确认升级或恢复，无需交互")
    fw_group = parser.add_mutually_exclusive_group()
    fw_group.add_argument("--with-firmware", action="store_true", help="便携 Docker 更新时一并拉取/更新固件安全分析镜像")
    fw_group.add_argument("--without-firmware", action="store_true", help="便携 Docker 更新时跳过固件安全分析镜像拉取")
    args = parser.parse_args()
    if args.with_firmware:
        FIRMWARE_POLICY = True
    elif args.without_firmware:
        FIRMWARE_POLICY = False
    else:
        FIRMWARE_POLICY = None
    if args.action == "serve":
        # A unit created by a previous release can still have this ExecStart.
        # Exit successfully so Restart=on-failure does not schedule more checks.
        return 0
    signal.signal(signal.SIGTERM, interrupt)
    signal.signal(signal.SIGHUP, interrupt)
    try:
        MODE = select_mode(args.mode)
        STATE = state_path(MODE)
        if args.action == "status":
            records = [record for _, record in operation_records()]
            record = max(records, key=lambda item: (item["status"] == "needs_recovery", item.get("updatedAt", "")), default=None)
            print(json.dumps({"mode": MODE, "installed": read_json(STATE / "installed.json"), "operation": record}, ensure_ascii=False, indent=2))
        elif args.action == "acknowledge-recovery":
            if not args.confirm:
                raise RuntimeError("确认服务已恢复后，请附加 --confirm。")
            acknowledge_recovery()
        else:
            upgrade(args.confirm)
    except (OSError, RuntimeError, ValueError, subprocess.TimeoutExpired) as error:
        print(f"系统更新：{error}", file=sys.stderr)
        return 1
    except KeyboardInterrupt:
        print("已中断升级。", file=sys.stderr)
        return 130
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
