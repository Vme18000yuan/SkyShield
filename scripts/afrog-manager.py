#!/usr/bin/env python3
"""Manage the independently versioned, read-only afrog MCP service."""
import argparse
import datetime
import fcntl
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import secrets
import shutil
import sqlite3
import stat
import subprocess
import sys
import tempfile
import time
import urllib.request
import uuid
import zipfile

ROOT = Path(__file__).resolve().parent.parent
SOURCE = ROOT / "tools" / "afrog"
VERSION = re.compile(r"v[0-9]+\.[0-9]+\.[0-9]+\Z")
MAX_ARCHIVE = 160 * 1024 * 1024
TOOLS = {"server_status", "observe_findings", "observe_evidence", "observe_observations"}


def now():
    return datetime.datetime.now(datetime.timezone.utc).isoformat()


def atomic_json(path, value):
    if path.is_symlink():
        raise RuntimeError("拒绝覆盖符号链接状态文件")
    fd, temporary = tempfile.mkstemp(prefix=".write-", dir=path.parent)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as output:
            json.dump(value, output, ensure_ascii=False, indent=2)
            output.write("\n")
            output.flush()
            os.fsync(output.fileno())
        os.replace(temporary, path)
    finally:
        Path(temporary).unlink(missing_ok=True)


def load(path, default=None):
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        return default


def digest(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def gateway_digest():
    return hashlib.sha256(b"".join((SOURCE / name).read_bytes() for name in ["Dockerfile", "gateway.go", "readonly-policy.yaml"])).hexdigest()


def version_order(version):
    if not VERSION.fullmatch(version):
        raise ValueError("无效的稳定版本")
    return tuple(map(int, version[1:].split(".")))


def release(version=None):
    if version is not None and not VERSION.fullmatch(version):
        raise ValueError("版本格式必须为 v主版本.次版本.补丁版本")
    suffix = "tags/" + version if version else "latest"
    url = "https://api.github.com/repos/zan8in/afrog/releases/" + suffix
    request = urllib.request.Request(url, headers={"User-Agent": "SkyShield-afrog-updater", "Accept": "application/vnd.github+json"})
    with urllib.request.urlopen(request, timeout=30) as response:
        raw = response.read(2 * 1024 * 1024 + 1)
    if len(raw) > 2 * 1024 * 1024:
        raise ValueError("上游版本信息过大")
    data = json.loads(raw)
    if data.get("draft") or data.get("prerelease") or not VERSION.fullmatch(data.get("tag_name", "")):
        raise ValueError("只接受正式发布的稳定版本")
    if version and data["tag_name"] != version:
        raise ValueError("上游返回的版本不匹配")
    return data


def select_asset(data, arch):
    version = data["tag_name"]
    filename = f"afrog_{version[1:]}_linux_{arch}.zip"
    assets = [item for item in data.get("assets", []) if item.get("name") == filename]
    if len(assets) != 1:
        raise ValueError("上游没有当前架构的唯一 Linux 安装包")
    asset = assets[0]
    expected_url = f"https://github.com/zan8in/afrog/releases/download/{version}/{filename}"
    if asset.get("browser_download_url") != expected_url or not 0 < asset.get("size", 0) <= MAX_ARCHIVE:
        raise ValueError("安装包地址或大小无效")
    checksum = asset.get("digest", "") or ""
    if not re.fullmatch(r"sha256:[0-9a-f]{64}", checksum):
        raise ValueError("上游未提供安装包 SHA-256，保留当前版本")
    return {"version": version, "asset": filename, "url": expected_url, "sha256": checksum[7:], "size": asset["size"]}


def download(asset, destination):
    request = urllib.request.Request(asset["url"], headers={"User-Agent": "SkyShield-afrog-updater"})
    total = 0
    checksum = hashlib.sha256()
    with urllib.request.urlopen(request, timeout=60) as response, destination.open("xb") as output:
        while True:
            block = response.read(1024 * 1024)
            if not block:
                break
            total += len(block)
            if total > min(MAX_ARCHIVE, asset["size"]):
                raise ValueError("安装包超过声明大小")
            checksum.update(block)
            output.write(block)
    if total != asset["size"] or checksum.hexdigest() != asset["sha256"]:
        raise ValueError("afrog 安装包 SHA-256 或大小校验失败，当前服务未变更")


def unpack(archive, destination):
    with zipfile.ZipFile(archive) as package:
        for name, output in [("afrog", "afrog"), ("LICENSE", "LICENSE.afrog")]:
            matches = [item for item in package.infolist() if item.filename == name]
            if len(matches) != 1:
                raise ValueError(f"安装包缺少唯一的 {name}")
            item = matches[0]
            if item.is_dir() or stat.S_ISLNK(item.external_attr >> 16) or item.file_size > MAX_ARCHIVE:
                raise ValueError("安装包文件类型或解压大小无效")
            with package.open(item) as source, (destination / output).open("xb") as target:
                shutil.copyfileobj(source, target)
        (destination / "afrog").chmod(0o755)


def snapshot_database(source, destination):
    source = source.resolve(strict=True)
    if not source.is_file() or source.stat().st_size > 2 * 1024 * 1024 * 1024:
        raise ValueError("请选择不超过 2 GiB 的 afrog SQLite 数据库文件")
    started = time.monotonic()
    def progress(_status, _remaining, _total):
        if time.monotonic() - started > 120:
            raise RuntimeError("创建数据库一致性快照超时")
    original = sqlite3.connect(source.as_uri() + "?mode=ro", uri=True, timeout=10)
    snapshot = sqlite3.connect(destination)
    try:
        original.execute("PRAGMA query_only=ON")
        columns = {row[1] for row in original.execute('PRAGMA table_info("result")')}
        if not {"id", "vulid", "vulname", "severity"}.issubset(columns):
            raise ValueError("该文件不是可识别的 afrog 结果数据库")
        original.backup(snapshot, pages=256, progress=progress)
        if snapshot.execute("PRAGMA quick_check").fetchone() != ("ok",):
            raise ValueError("数据库快照完整性检查失败")
    finally:
        snapshot.close()
        original.close()


class Manager:
    def __init__(self, directory, port=16870):
        if directory.is_symlink():
            raise RuntimeError("afrog 状态目录不能是符号链接")
        self.directory = directory.resolve()
        self.directory.mkdir(parents=True, exist_ok=True, mode=0o700)
        self.directory.chmod(0o700)
        self.project = "skyshield-afrog-" + hashlib.sha256(str(self.directory).encode()).hexdigest()[:8]
        self.container = self.project + "-mcp"
        self.port = port
        self.state_file = self.directory / "state.json"
        self.compose_file = self.directory / "compose.json"
        self.state = load(self.state_file, {})
        if self.state.get("port"):
            self.port = self.state["port"]

    def command(self, args, *, log=None, check=True, timeout=600, input=None, stdin=None):
        result = subprocess.run(args, input=input, stdin=stdin, stdout=log or subprocess.PIPE, stderr=subprocess.STDOUT, timeout=timeout)
        if check and result.returncode:
            # Configuration secrets never appear in command arguments or output.
            detail = "" if log else (result.stdout or b"").decode(errors="replace")[-1800:]
            raise RuntimeError(f"命令失败（{args[0]}，退出码 {result.returncode}）：{detail}")
        return result

    def docker(self, *args, **kwargs):
        return self.command(["docker", *map(str, args)], **kwargs)

    def compose(self, *args, **kwargs):
        return self.command(["docker", "compose", "-p", self.project, "-f", str(self.compose_file), *args], **kwargs)

    def inspect(self, kind, name):
        return json.loads(self.docker(kind, "inspect", name).stdout)[0]

    def token(self):
        path = self.directory / "token"
        if path.is_symlink():
            raise RuntimeError("凭据路径不能是符号链接")
        if not path.exists():
            with path.open("x") as output:
                output.write(secrets.token_hex(32) + "\n")
            path.chmod(0o600)
        return path

    def owned_volume(self, name):
        if self.inspect("volume", name).get("Labels", {}).get("org.skyshield.afrog.owner") != self.project:
            raise RuntimeError("拒绝操作不属于当前 afrog 服务的数据卷")

    def volume(self):
        name = self.project + "-data-" + uuid.uuid4().hex[:12]
        self.docker("volume", "create", "--label", "org.skyshield.afrog.owner=" + self.project, name)
        return name

    def credential_volume(self, image):
        name = self.project + "-credentials"
        existing = self.docker("volume", "inspect", name, check=False)
        token = self.token().read_bytes()
        if existing.returncode:
            self.docker("volume", "create", "--label", "org.skyshield.afrog.owner=" + self.project, name)
            self.docker("run", "--rm", "-i", "--network", "none", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--entrypoint", "/bin/sh",
                        "--mount", f"type=volume,source={name},target=/run/secrets", image, "-c", "umask 077; cat > /run/secrets/afrog_token", input=token)
        self.owned_volume(name)
        result = self.docker("run", "--rm", "--network", "none", "--read-only", "--cap-drop", "ALL", "--entrypoint", "/usr/bin/sha256sum",
                            "--mount", f"type=volume,source={name},target=/run/secrets,readonly", image, "/run/secrets/afrog_token")
        if result.stdout.decode().split()[0] != hashlib.sha256(token).hexdigest():
            raise RuntimeError("afrog 凭据卷与本地凭据不一致，拒绝隐式轮换密钥")
        return name

    def clone(self, source, destination, image):
        self.owned_volume(source)
        self.owned_volume(destination)
        self.docker("run", "--rm", "--network", "none", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--entrypoint", "/bin/bash",
                    "--mount", f"type=volume,source={source},target=/source,readonly", "--mount", f"type=volume,source={destination},target=/destination", image,
                    "-o", "pipefail", "-c", "tar -C /source -cf - . | tar -C /destination -xf -")

    def render(self, current):
        return {"services": {"afrog": {
            "image": current["image"], "container_name": self.container,
            "restart": "unless-stopped", "read_only": True, "init": True,
            "cap_drop": ["ALL"], "security_opt": ["no-new-privileges:true"],
            "mem_limit": "512m", "cpus": "1", "pids_limit": 96,
            "volumes": [f"{current['volume']}:/root", f"{self.project}-credentials:/run/secrets:ro"],
            "tmpfs": ["/tmp:rw,noexec,nosuid,size=64m"],
            "healthcheck": {"test": ["CMD", "/usr/local/bin/afrog-observe", "--self-check"], "interval": "10s", "timeout": "40s", "retries": 6, "start_period": "15s"},
            "networks": {"private": {"aliases": ["afrog-observe"]}},
            "labels": {"org.skyshield.afrog.owner": self.project, "org.skyshield.afrog.version": current["version"]},
        }, "relay": {
            "image": current["image"], "container_name": self.project + "-relay", "command": ["--relay"],
            "restart": "unless-stopped", "read_only": True, "init": True,
            "cap_drop": ["ALL"], "security_opt": ["no-new-privileges:true"],
            "mem_limit": "128m", "cpus": "0.5", "pids_limit": 32,
            "ports": [f"127.0.0.1:{self.port}:16870"],
            "volumes": [f"{self.project}-credentials:/run/secrets:ro"],
            "healthcheck": {"test": ["CMD", "/usr/local/bin/afrog-observe", "--self-check"], "interval": "10s", "timeout": "40s", "retries": 6, "start_period": "15s"},
            "depends_on": {"afrog": {"condition": "service_healthy"}},
            "networks": ["private", "ingress"],
            "labels": {"org.skyshield.afrog.owner": self.project},
        }}, "volumes": {current["volume"]: {"external": True}, self.project + "-credentials": {"external": True}}, "networks": {"private": {"internal": True}, "ingress": {}}}

    def start(self, current):
        self.credential_volume(current["image"])
        atomic_json(self.compose_file, self.render(current))
        with (self.directory / "service.log").open("ab") as log:
            self.compose("up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "120", log=log, timeout=160)
        # Docker health alone does not prove that the published host port works.
        local = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        with local.open(f"http://127.0.0.1:{self.port}/healthz", timeout=5) as response:
            if response.status != 200 or response.read(16) != b"ok\n":
                raise RuntimeError("afrog 本机入口健康检查失败")

    def stop(self):
        if self.compose_file.exists():
            with (self.directory / "service.log").open("ab") as log:
                self.compose("stop", log=log, timeout=45)

    def verify_image(self, image, volume):
        self.owned_volume(volume)
        name = self.project + "-verify-" + uuid.uuid4().hex[:10]
        credentials = self.credential_volume(image)
        self.docker("run", "-d", "--name", name, "--network", "none", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--memory", "512m", "--pids-limit", "96",
                    "--mount", f"type=volume,source={volume},target=/root", "--mount", f"type=volume,source={credentials},target=/run/secrets,readonly", "--tmpfs", "/tmp:rw,noexec,nosuid,size=64m", image)
        try:
            for _ in range(30):
                result = self.docker("exec", name, "/usr/local/bin/afrog-observe", "--self-check", check=False, timeout=45)
                if result.returncode == 0:
                    report = json.loads(result.stdout)
                    if report.get("mode") == "readonly" and set(report.get("tools", {})) == TOOLS and report.get("catalogSize") == len(TOOLS):
                        return report
                    raise RuntimeError("afrog MCP 工具或只读策略不兼容")
                if not self.inspect("container", name)["State"]["Running"]:
                    raise RuntimeError("afrog MCP 兼容性检查进程退出")
                time.sleep(1)
            raise RuntimeError("afrog MCP 兼容性检查超时")
        finally:
            with (self.directory / "compatibility.log").open("ab") as log:
                self.docker("logs", name, log=log, check=False)
            self.docker("rm", "-f", name, check=False)

    def artifact(self, asset):
        cache = self.directory / "artifacts" / asset["sha256"]
        manifest = load(cache / "manifest.json")
        if manifest:
            for filename in ["afrog", "LICENSE.afrog"]:
                if (cache / filename).is_symlink() or digest(cache / filename) != manifest.get(filename):
                    raise RuntimeError("本地 afrog 安装包缓存校验失败")
            if manifest.get("archiveSha256") != asset["sha256"]:
                raise RuntimeError("本地安装包来源校验失败")
            return cache
        cache.parent.mkdir(exist_ok=True, mode=0o700)
        with tempfile.TemporaryDirectory(prefix="download-", dir=self.directory) as temp:
            stage = Path(temp)
            archive = stage / "release.zip"
            print(f"下载并校验 afrog {asset['version']}…", flush=True)
            download(asset, archive)
            unpack(archive, stage)
            archive.unlink()
            atomic_json(stage / "manifest.json", {"archiveSha256": asset["sha256"], "afrog": digest(stage / "afrog"), "LICENSE.afrog": digest(stage / "LICENSE.afrog")})
            if cache.exists():
                raise RuntimeError("检测到未完成的安装包缓存，请保留日志后清理该缓存目录")
            prepared = cache.parent / (".prepared-" + uuid.uuid4().hex)
            try:
                shutil.copytree(stage, prepared)
                os.replace(prepared, cache)
            finally:
                if prepared.exists():
                    shutil.rmtree(prepared)
        return cache

    def build(self, asset):
        artifact = self.artifact(asset)
        with tempfile.TemporaryDirectory(prefix="build-", dir=self.directory) as temp:
            stage = Path(temp)
            for filename in ["afrog", "LICENSE.afrog"]:
                shutil.copy2(artifact / filename, stage / filename)
            for name in ["Dockerfile", "gateway.go", "readonly-policy.yaml"]:
                shutil.copyfile(SOURCE / name, stage / name)
            label = gateway_digest()
            tag = f"skyshield-afrog:{asset['version']}-{label[:12]}"
            print("构建独立 afrog 镜像…", flush=True)
            with (self.directory / "build.log").open("wb") as log:
                self.docker("build", "--label", "org.skyshield.afrog.version=" + asset["version"], "--label", "org.skyshield.afrog.sha256=" + asset["sha256"], "-t", tag, stage, log=log, timeout=900)
            return {**asset, "image": self.inspect("image", tag)["Id"], "gatewayDigest": label, "installedAt": now()}

    def write_connection(self):
        token = self.token().read_text().strip()
        endpoint = self.state.get("connectionEndpoint") or f"http://127.0.0.1:{self.port}/mcp"
        config = {"displayName": "afrog_readonly", "transport": "http", "endpoint": endpoint, "enabled": False,
                  "insecure": False, "env": {"Authorization": "Bearer " + token}, "agents": []}
        atomic_json(self.directory / "mcp-connection.json", config)

    def activate(self, candidate):
        previous = self.state.get("current")
        journal = {"previous": previous, "candidate": candidate, "port": self.port, "startedAt": now()}
        atomic_json(self.directory / "pending.json", journal)
        try:
            self.start(candidate)
        except BaseException:
            self.stop()
            if previous:
                self.start(previous)
            raise
        self.state = {**self.state, "current": candidate, "previous": previous, "port": self.port, "updatedAt": now()}
        atomic_json(self.state_file, self.state)
        self.write_connection()
        (self.directory / "pending.json").unlink()

    def install(self, asset):
        current = self.state.get("current") or {}
        if current.get("version") == asset["version"]:
            if current.get("sha256") != asset["sha256"]:
                raise RuntimeError("已安装版本的上游校验和发生变化，拒绝替换同名版本")
            if current.get("gatewayDigest") == gateway_digest():
                print("已是指定版本，现有数据和回退点保持不变。")
                return
        candidate = self.build(asset)
        temporary = self.volume()
        try:
            report = self.verify_image(candidate["image"], temporary)
        finally:
            self.owned_volume(temporary)
            self.docker("volume", "rm", temporary)
        if report["serverInfo"].get("version", "").lstrip("v") != asset["version"].lstrip("v"):
            raise RuntimeError("程序自报版本与下载版本不匹配")
        previous = self.state.get("current")
        candidate["volume"] = self.volume()
        # A pending journal is durable before stopping the old service.
        atomic_json(self.directory / "pending.json", {"previous": previous, "candidate": candidate, "port": self.port, "startedAt": now()})
        try:
            if previous:
                print("保存旧数据卷，验证新版本的数据副本…", flush=True)
                self.stop()
                self.clone(previous["volume"], candidate["volume"], candidate["image"])
                self.verify_image(candidate["image"], candidate["volume"])
            self.activate(candidate)
        except BaseException:
            if previous:
                self.start(previous)
            raise
        print(json.dumps(self.status(), ensure_ascii=False, indent=2))

    def rollback(self):
        previous = self.state.get("previous")
        if not previous:
            raise RuntimeError("没有可回退的版本")
        self.owned_volume(previous["volume"])
        self.inspect("image", previous["image"])
        atomic_json(self.directory / "pending.json", {"previous": self.state["current"], "candidate": previous, "port": self.port, "startedAt": now()})
        self.stop()
        self.activate(previous)
        print(json.dumps(self.status(), ensure_ascii=False, indent=2))

    def import_database(self, source):
        previous = self.state.get("current")
        if not previous:
            raise RuntimeError("请先安装 afrog")
        with tempfile.TemporaryDirectory(prefix="import-", dir=self.directory) as temporary:
            snapshot = Path(temporary) / "afrog.db"
            snapshot_database(source, snapshot)
            candidate = {**previous, "volume": self.volume(), "importedAt": now()}
            atomic_json(self.directory / "pending.json", {"previous": previous, "candidate": candidate, "port": self.port, "startedAt": now()})
            try:
                self.stop()
                self.clone(previous["volume"], candidate["volume"], candidate["image"])
                with snapshot.open("rb") as source_file:
                    self.docker("run", "--rm", "-i", "--network", "none", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--entrypoint", "/bin/sh",
                                "--mount", f"type=volume,source={candidate['volume']},target=/root", candidate["image"], "-c",
                                "set -e; mkdir -p /root/.config/afrog; rm -f /root/.config/afrog/afrog.db-wal /root/.config/afrog/afrog.db-shm; cat > /root/.config/afrog/afrog.db", stdin=source_file)
                self.verify_image(candidate["image"], candidate["volume"])
                self.activate(candidate)
            except BaseException:
                self.start(previous)
                raise
        print("afrog 数据库快照已导入，原数据卷保留，可使用 rollback 恢复。")

    def recover(self):
        pending = load(self.directory / "pending.json")
        if not pending:
            return
        # A completed state write wins over an interrupted journal cleanup.
        if self.state.get("current") == pending.get("candidate"):
            self.start(self.state["current"])
        elif pending.get("previous"):
            self.start(pending["previous"])
        else:
            self.stop()
        (self.directory / "pending.json").unlink()

    def status(self):
        current = self.state.get("current")
        health = "not_installed"
        if current:
            result = self.docker("container", "inspect", self.container, check=False)
            if result.returncode == 0:
                status = json.loads(result.stdout)[0]["State"]
                health = status.get("Health", {}).get("Status", status["Status"])
            else:
                health = "missing"
        return {"version": current.get("version") if current else None, "health": health,
                "previousVersion": (self.state.get("previous") or {}).get("version"),
                "endpoint": f"http://127.0.0.1:{self.port}/mcp", "privateNetwork": self.project + "_private",
                "connectionFile": str(self.directory / "mcp-connection.json"), "pendingRecovery": (self.directory / "pending.json").exists()}

    def connect(self, container, executable=None):
        if not self.state.get("current"):
            raise RuntimeError("请先安装并启动 afrog")
        if executable:
            endpoint = f"http://127.0.0.1:{self.port}/mcp"
            command = [str(executable.resolve()), "afrog-mcp-configure"]
        else:
            server = self.inspect("container", container)
            if server["Config"].get("Labels", {}).get("com.docker.compose.service") != "server":
                raise RuntimeError("指定容器不是项目的 Server 服务")
            network = self.project + "_private"
            if server["HostConfig"]["NetworkMode"] == "host":
                endpoint = f"http://127.0.0.1:{self.port}/mcp"
            else:
                if network not in server["NetworkSettings"]["Networks"]:
                    self.docker("network", "connect", network, container)
                endpoint = "http://afrog-observe:16870/mcp"
            command = ["docker", "exec", "-i", container, "/usr/local/bin/server", "afrog-mcp-configure"]
        config = {"displayName": "afrog_readonly", "transport": "http", "endpoint": endpoint, "enabled": False,
                  "insecure": False, "env": {"Authorization": "Bearer " + self.token().read_text().strip()}, "agents": []}
        result = self.command(command, input=json.dumps(config).encode(), timeout=45)
        self.state["connectionEndpoint"] = endpoint
        atomic_json(self.state_file, self.state)
        self.write_connection()
        print(result.stdout.decode().strip())


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description="afrog 只读 MCP 服务安装、版本检查、更新及回退")
    parser.add_argument("action", choices=["install", "check", "update", "rollback", "status", "start", "stop", "recover", "connect", "import-db"])
    parser.add_argument("--version", help="固定稳定版本，例如 v3.5.12；update 默认读取最新正式版本")
    parser.add_argument("--state-dir", type=Path, default=ROOT / ".local" / "afrog")
    parser.add_argument("--port", type=int, default=16870)
    parser.add_argument("--server-container", default="tianqiong-server-1", help="connect 的目标 Server 容器")
    parser.add_argument("--server-bin", type=Path, help="本地部署的 Server 可执行文件；沿用当前环境中的数据库与加密密钥配置")
    parser.add_argument("--database", type=Path, help="import-db 读取的现有 afrog SQLite 文件")
    args = parser.parse_args()
    if not 1024 <= args.port <= 65535:
        parser.error("端口必须在 1024–65535 范围内")
    manager = Manager(args.state_dir, args.port)
    with (manager.directory / "manager.lock").open("a") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise RuntimeError("另一个 afrog 管理操作正在进行") from None
        if args.action == "status":
            print(json.dumps(manager.status(), ensure_ascii=False, indent=2)); return
        if args.action == "check":
            upstream = release()
            current = manager.state.get("current") or {}
            available = not current or version_order(upstream["tag_name"]) > version_order(current["version"])
            print(json.dumps({"installedVersion": current.get("version"), "latestVersion": upstream["tag_name"], "updateAvailable": available, "releaseUrl": upstream["html_url"]}, ensure_ascii=False, indent=2)); return
        if args.action == "recover":
            manager.recover(); return
        if (manager.directory / "pending.json").exists():
            raise RuntimeError("检测到中断的操作，请先运行 ./afrog.sh recover")
        if args.action in {"install", "update"}:
            if args.action == "install" and manager.state.get("current"):
                raise RuntimeError("afrog 已安装；请使用 update 或 status")
            if args.action == "update" and not manager.state.get("current"):
                raise RuntimeError("afrog 尚未安装；请先运行 install")
            version = args.version or (load(SOURCE / "release.json")["version"] if args.action == "install" else None)
            arch = {"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(platform.machine())
            if platform.system() != "Linux" or not arch:
                raise RuntimeError("当前管理脚本支持 Ubuntu/Linux amd64 和 arm64")
            asset = select_asset(release(version), arch)
            current = manager.state.get("current") or {}
            if args.action == "update" and not args.version and version_order(asset["version"]) < version_order(current["version"]):
                raise RuntimeError("上游 latest 低于当前版本，不进行自动降级")
            pinned = load(SOURCE / "release.json")
            if asset["version"] == pinned["version"] and asset["sha256"] != pinned["assets"][arch]["sha256"]:
                raise RuntimeError("默认版本与仓库锁定的 SHA-256 不一致")
            manager.install(asset)
        elif args.action == "rollback":
            manager.rollback()
        elif args.action == "stop":
            manager.stop()
        elif args.action == "start":
            if not manager.state.get("current"):
                raise RuntimeError("afrog 尚未安装")
            manager.start(manager.state["current"])
        elif args.action == "connect":
            manager.connect(args.server_container, args.server_bin)
        elif args.action == "import-db":
            if not args.database:
                parser.error("import-db 需要 --database /路径/afrog.db")
            manager.import_database(args.database)


if __name__ == "__main__":
    try:
        main()
    except (Exception, KeyboardInterrupt) as error:
        print("afrog 管理失败：" + str(error), file=sys.stderr)
        sys.exit(1)
