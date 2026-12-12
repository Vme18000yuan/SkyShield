#!/bin/sh
# Standalone switch for the local systemd-managed Docker Engine.
set -eu
command -v python3 >/dev/null 2>&1 || { echo '请先安装 Python 3。' >&2; exit 1; }
exec python3 -I - "$0" "$@" <<'DOCKER_PROXY_PY'
import argparse
import fcntl
import json
import os
from pathlib import Path
import re
import shutil
import socket
import stat
import subprocess
import sys
import tempfile
from urllib.parse import urlsplit


CONFIG = Path("/etc/docker/daemon.json")
BACKUP = CONFIG.with_name("skyshield-proxy.original.json")
OVERRIDE = Path("/etc/systemd/system/docker.service.d/zz-skyshield-proxy.conf")
LOCK = Path("/run/skyshield-docker-proxy.lock")
KEYS = ("http-proxy", "https-proxy")
# Removing daemon.json keys alone could reactivate a legacy systemd proxy.
DIRECT = (b"# Managed by SkyShield docker-proxy.sh\n[Service]\n"
          b"UnsetEnvironment=HTTP_PROXY HTTPS_PROXY ALL_PROXY http_proxy https_proxy all_proxy\n")


def run(*command):
    result = subprocess.run(command, capture_output=True, text=True, timeout=120)
    if result.returncode:
        # Configuration and subprocess errors may contain proxy passwords.
        raise RuntimeError("命令失败：" + " ".join(command[:2]) + "，请检查本机 Docker 服务和权限。")
    return result.stdout.strip()


def docker_info():
    info = json.loads(run("docker", "--host", "unix:///var/run/docker.sock", "info", "--format", "{{json .}}"))
    if any("rootless" in option for option in info.get("SecurityOptions") or []):
        raise RuntimeError("此开关只适用于系统级 Docker Engine。")
    return info


def effective(info):
    # The JSON field names differ from the Docker CLI template names.
    fields = {k.lower(): v for k, v in info.items()}
    return tuple((fields.get(k) or "").rstrip("/") for k in ("httpproxy", "httpsproxy"))


def display(value):
    if not value:
        return "直连"
    parsed = urlsplit(value)
    if not parsed.hostname:
        return "已配置（地址已隐藏）"
    return parsed.scheme + "://" + parsed.netloc.rsplit("@", 1)[-1]


def show(info):
    http, https = effective(info)
    print("本机 Docker Engine 的镜像代理")
    print("  HTTP  ", display(http))
    print("  HTTPS ", display(https))
    if (http or https) and info.get("NoProxy"):
        print("  NO_PROXY", info["NoProxy"])


def desktop_proxy():
    if not shutil.which("gsettings"):
        return ""
    def get(schema, key):
        return run("gsettings", "get", "org.gnome.system.proxy" + schema, key).strip("'")
    try:
        if get("", "mode") == "manual" and get(".http", "use-authentication") == "false":
            for protocol in (".https", ".http"):
                host, port = get(protocol, "host"), get(protocol, "port")
                if host and port and port != "0":
                    return "http://{}:{}".format("[" + host + "]" if ":" in host else host, port)
    except (OSError, RuntimeError, subprocess.TimeoutExpired):
        pass
    return ""


def proxy_url(explicit):
    env = ("SKYSHIELD_DOCKER_PROXY", "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy")
    value = explicit or next((os.environ[k] for k in env if os.environ.get(k)), "") or desktop_proxy() or "http://127.0.0.1:7897"
    if any(ch.isspace() or not ch.isprintable() for ch in value):
        raise ValueError("代理地址不能含空白或控制字符。")
    if value.isdecimal():
        value = "http://127.0.0.1:" + value
    if "://" not in value:
        value = "http://" + value
    url = urlsplit(value)
    if (url.scheme not in ("http", "https") or not url.hostname or not url.port or
            url.username is not None or url.path not in ("", "/") or url.query or url.fragment or
            not re.fullmatch(r"[a-zA-Z0-9.:%_\[\]-]+", url.netloc)):
        raise ValueError("请提供不含账号密码的 HTTP(S) 代理地址和端口，例如 http://127.0.0.1:7897。")
    return url.scheme + "://" + url.netloc


def read(path):
    if path.is_symlink() or (path.exists() and not path.is_file()):
        raise RuntimeError("拒绝修改非普通文件 " + str(path))
    return path.read_bytes() if path.exists() else None


def write(path, content):
    if content is None:
        if path.exists():
            path.unlink()
        return
    path.parent.mkdir(parents=True, exist_ok=True)
    original = path.stat() if path.exists() else None
    fd, name = tempfile.mkstemp(dir=path.parent, prefix=".skyshield-proxy-")
    try:
        with os.fdopen(fd, "wb") as stream:
            if original:
                os.fchown(fd, original.st_uid, original.st_gid)
                os.fchmod(fd, stat.S_IMODE(original.st_mode))
            stream.write(content)
            stream.flush()
            os.fsync(fd)
        os.replace(name, path)
    finally:
        if os.path.exists(name):
            os.unlink(name)


def encode(data):
    return (json.dumps(data, indent=2, ensure_ascii=False) + "\n").encode()


def plan(action, proxy, old_config, old_override, backup):
    if old_override not in (None, DIRECT):
        raise RuntimeError("发现其他内容，已保留 " + str(OVERRIDE))
    data = json.loads(old_config) if old_config is not None else {}
    if not isinstance(data, dict) or not isinstance(data.get("proxies", {}), dict):
        raise ValueError("daemon.json 或 proxies 字段格式错误。")
    proxies = data.get("proxies", {}).copy()
    original = {key: proxies.pop(key) for key in KEYS if key in proxies}
    if action == "restore":
        if backup is None:
            raise RuntimeError("尚无脚本保存的原配置。")
        saved = json.loads(backup)
        desired = saved["proxies"]
        if not isinstance(desired, dict) or not set(desired).issubset(KEYS):
            raise ValueError("代理备份格式错误。")
    else:
        desired = dict.fromkeys(KEYS, proxy) if action == "on" else {}
    proxies.update(desired)
    if proxies:
        data["proxies"] = proxies
    else:
        data.pop("proxies", None)
    config = old_config if original == desired else encode(data)
    if action == "restore" and not data and not saved["existed"]:
        config = None
    snapshot = encode({"existed": old_config is not None, "proxies": original})
    return config, DIRECT if action == "off" else None, snapshot


def restart():
    run("systemctl", "daemon-reload")
    run("systemctl", "restart", "docker.service")
    return docker_info()


def check_proxy(proxy):
    url = urlsplit(proxy)
    try:
        with socket.create_connection((url.hostname, url.port), timeout=4):
            pass
    except OSError:
        raise RuntimeError("无法连接代理端口，请先启动本机代理并检查地址。") from None


def switch(action, proxy, dry_run):
    info = docker_info()
    old_config, old_override = read(CONFIG), read(OVERRIDE)
    backup = read(BACKUP) if action == "restore" or os.geteuid() == 0 else None
    config, override, snapshot = plan(action, proxy, old_config, old_override, backup)
    target = (proxy, proxy) if action == "on" else ("", "")
    if action == "on" and not dry_run:
        check_proxy(proxy)
    if action != "restore" and effective(info) == target and config == old_config and (action == "off" or override == old_override):
        show(info)
        print("已经生效，无需重启 Docker。")
        return

    command = run("systemctl", "show", "docker.service", "--property=ExecStart", "--value")
    if not command or re.search(r"--(?:config-file|http-proxy|https-proxy)(?:=|\s)", command):
        raise RuntimeError("请先检查 docker.service 自定义启动参数，未修改配置。")
    if not dry_run and os.geteuid() != 0:
        elevate(action, proxy)
    if action == "restore":
        print("将恢复首次切换前的 Docker 代理配置。")
    else:
        print("目标镜像代理", display(proxy))
    print("切换会重启本机 Docker 服务，可能中断正在运行的容器。", flush=True)
    if dry_run:
        print("仅预览，未写入配置或重启服务。")
        return
    with tempfile.NamedTemporaryFile(prefix="skyshield-dockerd-", suffix=".json") as candidate:
        candidate.write(config or b"{}")
        candidate.flush()
        run("dockerd", "--validate", "--config-file=" + candidate.name)
    if backup is None:
        write(BACKUP, snapshot)
    installed = []
    started_restart = False
    try:
        if config != old_config:
            write(CONFIG, config)
            installed.append((CONFIG, old_config))
        if override != old_override:
            write(OVERRIDE, override)
            installed.append((OVERRIDE, old_override))
        started_restart = True
        current = restart()
        if action != "restore" and effective(current) != target:
            raise RuntimeError("Docker 实际使用的代理与目标不一致。")
    except (Exception, KeyboardInterrupt) as exc:
        print("切换未完成，正在恢复切换前的 Docker 配置。", file=sys.stderr)
        for path, content in reversed(installed):
            write(path, content)
        if started_restart and installed:
            restart()
        if backup is None:
            BACKUP.unlink()
        raise RuntimeError("已回滚本次切换。{}".format(exc)) from exc
    if action == "restore":
        BACKUP.unlink()
    show(current)


def elevate(action, proxy):
    # Resolve desktop settings before sudo strips the current user's environment.
    print("需要 sudo 权限修改系统级 Docker 配置并重启服务，可能中断正在运行的容器。", flush=True)
    os.execvp("sudo", ["sudo", "--", "/bin/sh", os.path.abspath(sys.argv[1]), action] + ([proxy] if proxy else []))


def main():
    parser = argparse.ArgumentParser(prog=sys.argv[1], description="切换本机系统级 Docker Engine 镜像代理。")
    parser.add_argument("action", nargs="?", choices=("status", "on", "off", "restore"), default="status",
                        help="查看、开启、关闭或恢复原配置。默认只查看。")
    parser.add_argument("proxy", nargs="?", help="on 可指定代理 URL 或端口，例如 http://127.0.0.1:7897")
    parser.add_argument("--dry-run", action="store_true", help="预览变更，不写入或重启。")
    args = parser.parse_args(sys.argv[2:])
    if args.proxy and args.action != "on":
        parser.error("仅 on 接受代理参数。")
    if args.action == "status":
        show(docker_info())
        return
    proxy = proxy_url(args.proxy) if args.action == "on" else ""
    if args.dry_run:
        switch(args.action, proxy, True)
        return
    if os.geteuid() != 0:
        try:
            switch(args.action, proxy, False)
        except PermissionError:
            elevate(args.action, proxy)
        return
    with LOCK.open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        switch(args.action, proxy, False)


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, KeyError, subprocess.TimeoutExpired) as exc:
        print("Docker 代理切换失败：{}".format(exc), file=sys.stderr)
        sys.exit(1)
DOCKER_PROXY_PY
