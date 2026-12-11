#!/usr/bin/env python3
"""Install pinned intranet adapters; never scan or change system services."""
import hashlib
import argparse
import json
import os
import re
from pathlib import Path
import shutil
import subprocess
import time

ROOT = Path(__file__).resolve().parents[1]
DEST = Path(os.environ.get("SKYSHIELD_INTRANET_TOOLS_DIR", ROOT / ".local/intranet-tools"))
PINS = {"fscan": ("https://github.com/shadow1ng/fscan.git", "477d81b0083a4b88fb99e4f8eb6fbab538bc8881"),
        "impacket": ("https://github.com/fortra/impacket.git", "c456746d7a0f0bb25e8968a59f25aae1ad519935"),
        "netexec": ("https://github.com/Pennyw0rth/NetExec.git", "c7dc286ba65daf10402cdc470e531b84e6d3d911")}

def run(*args, cwd=None):
    subprocess.run(args, cwd=cwd, check=True)

def network_run(*args, cwd=None):
    for attempt in range(4):
        try:
            run(*args, cwd=cwd)
            return
        except subprocess.CalledProcessError:
            if attempt == 3:
                raise
            time.sleep(2 ** attempt)

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--only", choices=PINS.keys())
    args = parser.parse_args()
    DEST.mkdir(parents=True, exist_ok=True, mode=0o700)
    for name, (url, commit) in PINS.items():
        if args.only and args.only != name:
            continue
        source = DEST / "sources" / name
        if not source.exists():
            source.parent.mkdir(exist_ok=True)
            network_run("git", "clone", "--no-checkout", "--filter=blob:none", url, str(source))
        network_run("git", "-C", str(source), "fetch", "--depth=1", "origin", commit)
        run("git", "-C", str(source), "checkout", "--detach", commit)
        if name == "netexec":
            # NetExec derives its package version from the release tag. A
            # shallow fetch by commit alone does not necessarily include it.
            network_run("git", "-C", str(source), "fetch", "--depth=1", "origin", "refs/tags/v1.5.1:refs/tags/v1.5.1")
            tagged_commit = subprocess.check_output(
                ["git", "-C", str(source), "rev-parse", "v1.5.1^{commit}"], text=True
            ).strip()
            if tagged_commit != commit:
                raise RuntimeError("NetExec release tag does not match the pinned commit")
        if name == "fscan":
            run("python3", str(ROOT / "scripts/intranet-fscan/patch.py"), str(source), commit)
            modules = ["netbios", "smb", "redis", "mongodb", "memcached", "ssh", "ftp", "mysql", "mssql", "postgresql", "oracle", "rdp", "vnc", "webtitle", "webpoc"]
            tags = ",".join(["plugin_selective", *["plugin_" + name for name in modules]])
            run("go", "build", "-trimpath", "-ldflags=-s -w", "-tags", tags, "-o", str(DEST / "fscan.new"), ".", cwd=source)
            names = []
            for poc in (source / "webscan/pocs").iterdir():
                if poc.suffix not in (".yaml", ".yml"):
                    continue
                match = re.search(r"^name:\s*['\"]?([^'\"\r\n]+)", poc.read_text(), re.M)
                if match:
                    names.append(match.group(1).strip())
            (DEST / "fscan.new").replace(DEST / "fscan")
            metadata = {"version": "2.2.2-skyshield.3", "commit": commit, "sha256": hashlib.sha256((DEST / "fscan").read_bytes()).hexdigest(), "features": ["service_selection", "brute_force", "web_poc", "redis_file_write"], "pocs": sorted(set(names))}
            (DEST / "fscan.json").write_text(json.dumps(metadata))
        elif name == "netexec":
            uv = shutil.which("uv") or str(Path.home() / ".local/bin/uv")
            venv = DEST / "venvs/netexec"
            run(uv, "venv", "--allow-existing", "--python", "/usr/bin/python3", str(venv))
            run(uv, "pip", "install", "--python", str(venv / "bin/python"), "-r", str(ROOT / "scripts/intranet-netexec/requirements.txt"))
            run(uv, "pip", "install", "--python", str(venv / "bin/python"), "--no-deps", str(source))
        elif name == "impacket":
            uv = shutil.which("uv") or str(Path.home() / ".local/bin/uv")
            venv = DEST / "venvs/impacket"
            run(uv, "venv", "--allow-existing", "--python", "/usr/bin/python3", str(venv))
            run(uv, "pip", "install", "--python", str(venv / "bin/python"), str(source))
            shutil.copyfile(ROOT / "scripts/intranet-impacket/smb_inventory.py", DEST / "impacket-inventory.py")
    print("Intranet adapters installed:", DEST)

if __name__ == "__main__":
    main()
