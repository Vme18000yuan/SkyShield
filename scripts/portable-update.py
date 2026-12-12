#!/usr/bin/env python3
"""Run the existing updater for a portable installation, inside Bootstrap."""
import fcntl
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time

from release_source import REPOSITORY, latest_release_tag

STATE = Path("/var/lib/skyshield-update")
PROXY_ENVIRONMENT = {
    "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
    "http_proxy", "https_proxy", "all_proxy", "no_proxy",
}
ENVIRONMENT = {
    "PUBLIC_HOST", "PUBLIC_PORT",
    "OAST_PUBLIC_URL", "OAST_HTTP_LISTEN", "OAST_DNS_LISTEN", "OAST_DNS_ZONE", "OAST_DNS_ANSWER_IP",
    "TIANQIONG_AI_SANDBOX_FALLBACK",
    "ENGINE_INSTALL_REGISTRY",
}


def requested_action(argv):
    skip_next = False
    for arg in argv:
        if skip_next:
            skip_next = False
            continue
        if arg == "--mode":
            skip_next = True
            continue
        if arg.startswith("-"):
            continue
        return arg
    return "upgrade"


def saved_configuration(server, nginx, agent=None, bootstrap=None):
    environment = {}
    for item in server["Config"].get("Env", []):
        key, separator, value = item.partition("=")
        if separator and key in ENVIRONMENT:
            environment[key] = value
    # Older releases shared the proxy with server. Retain it for initialization
    # only, preferring the actual bootstrap container's configuration.
    bootstrap_environment = {}
    for info in (server, bootstrap):
        if info is None:
            continue
        for item in info["Config"].get("Env", []):
            key, separator, value = item.partition("=")
            if separator and key in PROXY_ENVIRONMENT:
                bootstrap_environment[key] = value
    if agent and not environment.get("ENGINE_INSTALL_REGISTRY"):
        for item in agent["Config"].get("Env", []):
            key, separator, value = item.partition("=")
            if separator and key == "ENGINE_INSTALL_REGISTRY" and value:
                environment[key] = value
                break
    if not environment.get("TIANQIONG_AI_SANDBOX_FALLBACK") and os.environ.get("SKYSHIELD_AI_SANDBOX_FALLBACK"):
        environment["TIANQIONG_AI_SANDBOX_FALLBACK"] = os.environ["SKYSHIELD_AI_SANDBOX_FALLBACK"]
    if not environment.get("ENGINE_INSTALL_REGISTRY") and os.environ.get("ENGINE_INSTALL_REGISTRY"):
        environment["ENGINE_INSTALL_REGISTRY"] = os.environ["ENGINE_INSTALL_REGISTRY"]
    ports = {}
    for name, info in [("server", server), ("nginx", nginx)]:
        ports[name] = []
        for key, bindings in (info["HostConfig"].get("PortBindings") or {}).items():
            target, protocol = key.split("/")
            for binding in bindings or []:
                port = {"target": int(target), "published": binding["HostPort"], "protocol": protocol}
                # Docker represents an all-interface bind as an empty string;
                # Compose requires host_ip to be omitted in that case.
                if binding.get("HostIp"):
                    port["host_ip"] = binding["HostIp"]
                ports[name].append(port)
    extra = {}
    for name, network in server["NetworkSettings"].get("Networks", {}).items():
        if name != "tianqiong_default":
            extra[name] = [alias for alias in (network.get("Aliases") or []) if alias != server.get("Id")]
    return {"environment": environment, "bootstrapEnvironment": bootstrap_environment, "ports": ports, "extraNetworks": extra}


def initialize_checkout(root):
    if (root / ".git").is_dir():
        return
    if root.exists():
        raise RuntimeError("管理目录中已有非 Git 内容，未覆盖；请检查更新状态卷。")
    tag = latest_release_tag()
    last_error = None
    for attempt in range(3):
        with tempfile.TemporaryDirectory(prefix="checkout-", dir=STATE) as temporary:
            stage = Path(temporary) / "source"
            ok = True
            with (STATE / "bootstrap.log").open("ab") as log:
                for args in [
                    ["git", "-c", "http.version=HTTP/1.1", "clone", "--filter=blob:none", "--no-checkout", REPOSITORY, str(stage)],
                    ["git", "-C", str(stage), "sparse-checkout", "set", "--no-cone", "/compose.release.yaml", "/VERSION", "/.gitignore"],
                    ["git", "-C", str(stage), "checkout", "--detach", "refs/tags/" + tag],
                ]:
                    try:
                        result = subprocess.run(args, stdout=log, stderr=subprocess.STDOUT, timeout=600)
                    except subprocess.TimeoutExpired as exc:
                        last_error = exc
                        ok = False
                        break
                    if result.returncode:
                        last_error = RuntimeError(f"git 退出码 {result.returncode}")
                        ok = False
                        break
            if ok:
                stage.rename(root)
                return
        if attempt < 2:
            print(f"初始化发布源码失败，正在重试（{attempt + 2}/3）；现有服务继续运行。", file=sys.stderr, flush=True)
            time.sleep(attempt + 1)
    raise RuntimeError("获取更新资源失败；日志位于更新状态卷 bootstrap.log，现有服务未变更。") from last_error


def _validate_portable_containers(updater):
    server = updater.container("server")
    postgres = updater.container("postgres")
    nginx = updater.container("nginx")
    if any(info["HostConfig"].get("NetworkMode") == "host" for info in (server, nginx)):
        raise RuntimeError("此更新入口要求标准便携网桥部署；不会自动迁移网络方式。")
    for name, info in [("server", server), ("postgres", postgres)]:
        if not any(m.get("Type") == "volume" and m.get("Name") == "tianqiong_secrets" and m.get("Destination") == "/run/secrets" for m in info["Mounts"]):
            raise RuntimeError(name + " 的持久密钥卷与便携部署不匹配。")
    for info, destination, volume in [
        (server, "/opt/lunafox", "lunafox_data"),
        (server, "/opt/skyshield/firmware", "tianqiong_firmware_data"),
        (postgres, "/var/lib/postgresql/data", "tianqiong_postgres_data"),
        (nginx, "/etc/nginx/ssl", "tianqiong_ssl"),
    ]:
        if not any(m.get("Type") == "volume" and m.get("Destination") == destination and m.get("Name") == volume for m in info["Mounts"]):
            raise RuntimeError("检测到自定义数据挂载，未更换或迁移数据；请按原配置手动升级。")
    return server, postgres, nginx


def main():
    os.umask(0o077)
    STATE.mkdir(parents=True, exist_ok=True, mode=0o700)
    with (STATE / "launcher.lock").open("a") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise RuntimeError("另一个便携更新操作正在运行。") from None
        spec = importlib.util.spec_from_file_location("system_update", Path(__file__).with_name("system-update.py"))
        updater = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(updater)
        updater.PORTABLE = True
        root = STATE / "source"
        # Deployment discovery must work before the first managed checkout
        # exists; subprocesses still need an existing working directory.
        updater.ROOT = STATE
        updater.MODE = "docker"
        updater.STATE = root / ".local/updater"
        action = requested_action(sys.argv[1:])
        has_state = (root / ".git").exists() or (updater.STATE / "operation.json").exists()

        if action == "status":
            if not has_state:
                _validate_portable_containers(updater)
                print(json.dumps({"mode": "docker", "deployment": "portable", "installed": None, "operation": None, "message": "首次更新尚未运行；现有容器未变更。"}, ensure_ascii=False))
                return 0
            updater.ROOT = root if root.exists() else STATE
            return updater.main()

        if action == "acknowledge-recovery":
            updater.ROOT = root if root.exists() else STATE
            return updater.main()

        if has_state:
            updater.ROOT = root if root.exists() else STATE
            updater.require_recovery_acknowledgement()
            updater.ROOT = STATE

        server, postgres, nginx = _validate_portable_containers(updater)
        agent = updater.optional_container("agent")
        bootstrap = updater.optional_container("bootstrap")
        initialize_checkout(root)
        updater.ROOT = root
        system_id = updater.query("SELECT system_identifier FROM pg_control_system()")
        identity_path = STATE / "deployment.json"
        identity = {"postgresSystemID": system_id, "secretsVolume": "tianqiong_secrets"}
        previous = updater.read_json(identity_path)
        if previous and previous != identity:
            raise RuntimeError("数据库部署身份发生变化，拒绝复用另一安装的更新状态。")
        updater.private_json(identity_path, identity)
        secrets = updater.ROOT / ".local" / "secrets"
        secrets.mkdir(parents=True, exist_ok=True, mode=0o700)
        try:
            for name in updater.SECRET_NAMES:
                raw = subprocess.check_output(["docker", "exec", postgres["Id"], "cat", "/run/secrets/" + name], timeout=15)
                if not raw.strip() or len(raw) > 65536 or (secrets / name).is_symlink():
                    raise RuntimeError("便携部署密钥无效；未生成或轮换密钥。")
                with (secrets / name).open("wb") as output:
                    output.write(raw)
                (secrets / name).chmod(0o600)
            updater.PORTABLE_CONFIG = saved_configuration(server, nginx, agent=agent, bootstrap=bootstrap)
            updater.private_json(updater.ROOT / ".local/portable-runtime.json", updater.PORTABLE_CONFIG)
            return updater.main()
        finally:
            shutil.rmtree(secrets, ignore_errors=True)


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        print("便携 Docker 更新：" + str(error), file=sys.stderr)
        raise SystemExit(1)
