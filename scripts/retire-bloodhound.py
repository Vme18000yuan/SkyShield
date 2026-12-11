#!/usr/bin/env python3
"""Remove the retired SkyShield BloodHound containers, preserving their data."""
import argparse
import datetime
import json
import os
from pathlib import Path
import shutil
import subprocess

PROJECT = "skyshield-bloodhound"
SERVICES = {"bloodhound", "graph-db", "app-db"}


def output(*args):
    return subprocess.check_output(["docker", *args], text=True, timeout=30)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dry-run", action="store_true")
    args = parser.parse_args()
    if not shutil.which("docker"):
        print("Docker 未安装，无需清理 BloodHound 容器。")
        return
    ids = output("ps", "-aq", "--filter", f"label=com.docker.compose.project={PROJECT}").split()
    if not ids:
        print("没有 SkyShield BloodHound 容器；历史数据保持不变。")
        return
    containers = json.loads(output("inspect", *ids))
    for item in containers:
        labels = item["Config"].get("Labels") or {}
        if labels.get("com.docker.compose.project") != PROJECT or labels.get("com.docker.compose.service") not in SERVICES:
            raise RuntimeError("发现非预期服务，未停止或删除任何容器。")
    names = [item["Name"].lstrip("/") for item in containers]
    if args.dry_run:
        print("将移除：" + ", ".join(names) + "；保留全部数据卷和镜像。")
        return
    # Inspect may contain credentials. Archive privately before removing containers.
    os.umask(0o077)
    archive = Path(__file__).resolve().parents[1] / ".local/bloodhound-retirement"
    archive.mkdir(mode=0o700, parents=True, exist_ok=True)
    archive.chmod(0o700)
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%S%fZ")
    with (archive / f"containers-{stamp}.json").open("x") as stream:
        json.dump(containers, stream, indent=2)
    subprocess.run(["docker", "stop", "--time", "30", *ids], check=True, timeout=180)
    # Deliberately omit --volumes: named and anonymous volumes must survive.
    subprocess.run(["docker", "rm", *ids], check=True, timeout=60)
    print("已移除 BloodHound 容器；数据卷、镜像和私有配置均保留。")


if __name__ == "__main__":
    main()
