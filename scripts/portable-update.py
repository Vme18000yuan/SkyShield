#!/usr/bin/env python3
"""Run the existing updater for a portable installation, inside Bootstrap."""
import fcntl
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

from release_source import REPOSITORY, latest_release_tag

STATE = Path("/var/lib/skyshield-update")
ENVIRONMENT = {"PUBLIC_HOST", "PUBLIC_PORT", "OAST_PUBLIC_URL", "OAST_HTTP_LISTEN", "OAST_DNS_LISTEN", "OAST_DNS_ZONE", "OAST_DNS_ANSWER_IP", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy"}


def saved_configuration(server, nginx):
    environment = {}
    for item in server["Config"].get("Env", []):
        key, separator, value = item.partition("=")
        if separator and key in ENVIRONMENT:
            environment[key] = value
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
    return {"environment": environment, "ports": ports, "extraNetworks": extra}


def initialize_checkout(root):
    if (root / ".git").is_dir():
        return
    if root.exists():
        raise RuntimeError("管理目录中已有非 Git 内容，未覆盖；请检查更新状态卷。")
    tag = latest_release_tag()
    with tempfile.TemporaryDirectory(prefix="checkout-", dir=STATE) as temporary:
        stage = Path(temporary) / "source"
        with (STATE / "bootstrap.log").open("ab") as log:
            for args in [
                ["git", "-c", "http.version=HTTP/1.1", "clone", "--filter=blob:none", "--no-checkout", REPOSITORY, str(stage)],
                ["git", "-C", str(stage), "sparse-checkout", "set", "--no-cone", "/compose.release.yaml", "/VERSION", "/.gitignore"],
                ["git", "-C", str(stage), "checkout", "--detach", "refs/tags/" + tag],
            ]:
                result = subprocess.run(args, stdout=log, stderr=subprocess.STDOUT, timeout=600)
                if result.returncode:
                    raise RuntimeError("获取更新资源失败；日志位于更新状态卷 bootstrap.log，现有服务未变更。")
        stage.rename(root)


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
        read_only = "status" in sys.argv[1:]
        if read_only and not (root / ".git").exists():
            print(json.dumps({"mode": "docker", "deployment": "portable", "installed": None, "operation": None, "message": "首次更新尚未运行；现有容器未变更。"}, ensure_ascii=False))
            return 0
        if not read_only:
            initialize_checkout(root)
        updater.ROOT = root
        if not read_only:
            system_id = updater.query("SELECT system_identifier FROM pg_control_system()")
            identity_path = STATE / "deployment.json"
            identity = {"postgresSystemID": system_id, "secretsVolume": "tianqiong_secrets"}
            previous = updater.read_json(identity_path)
            if previous and previous != identity:
                raise RuntimeError("数据库部署身份发生变化，拒绝复用另一安装的更新状态。")
            updater.private_json(identity_path, identity)
            secrets = updater.ROOT / ".local" / "secrets"
            secrets.mkdir(parents=True, exist_ok=True, mode=0o700)
            for name in updater.SECRET_NAMES:
                raw = subprocess.check_output(["docker", "exec", postgres["Id"], "cat", "/run/secrets/" + name], timeout=15)
                if not raw.strip() or len(raw) > 65536 or (secrets / name).is_symlink():
                    raise RuntimeError("便携部署密钥无效；未生成或轮换密钥。")
                with (secrets / name).open("wb") as output:
                    output.write(raw)
                (secrets / name).chmod(0o600)
            updater.PORTABLE_CONFIG = saved_configuration(server, nginx)
            updater.private_json(updater.ROOT / ".local/portable-runtime.json", updater.PORTABLE_CONFIG)
        return updater.main()


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        print("便携 Docker 更新：" + str(error), file=sys.stderr)
        raise SystemExit(1)
