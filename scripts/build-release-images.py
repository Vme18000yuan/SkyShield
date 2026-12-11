#!/usr/bin/env python3
"""Clean, reproducible release image builder with optional OCI zstd compression.

Always builds directly from each component's Dockerfile (never stacking
incremental FROM patches onto prior release images, which previously added
~600 MB of dead duplicate server binary layers).

Examples:
  # Local clean build and inspect image sizes
  python3 scripts/build-release-images.py --tag v0.1.4 --load

  # Push zstd-compressed release images to Docker Hub or a mirror registry
  python3 scripts/build-release-images.py --registry docker.io/solder110 --tag v0.1.4 --push --compression zstd
"""

import argparse
from datetime import datetime, timezone
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parent.parent

IMAGES = {
    "server": ("server/Dockerfile", "."),
    "frontend": ("frontend/Dockerfile", "frontend"),
    "bootstrap": ("docker/bootstrap/Dockerfile", "."),
    "nginx": ("docker/nginx/Dockerfile", "docker/nginx"),
    "firmware-worker": ("tools/firmware/Dockerfile", "."),
}


def git_revision():
    try:
        return subprocess.check_output(["git", "-C", str(ROOT), "rev-parse", "HEAD"], text=True).strip()
    except Exception:
        return "unknown"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--registry", default="docker.io/solder110")
    parser.add_argument("--tag", default="v" + (ROOT / "VERSION").read_text(encoding="utf-8").strip())
    parser.add_argument("--platform", default="linux/amd64")
    parser.add_argument("--only", choices=list(IMAGES.keys()), action="append", help="Build only selected component(s)")
    parser.add_argument("--compression", choices=("zstd", "gzip"), default="zstd",
                        help="OCI layer compression for --push (zstd cuts transfer 15-25%% and decompresses 3-5x faster on Docker 24+)")
    parser.add_argument("--compression-level", type=int, default=9)
    parser.add_argument("--bake-grype-db", action="store_true",
                        help="Bake ~3.5 GB offline Grype CVE DB inside firmware-worker (default: off, synced on demand)")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--push", action="store_true", help="Push built images to registry")
    mode.add_argument("--load", action="store_true", help="Load built images into local Docker daemon (default)")
    parser.add_argument("--dry-run", action="store_true", help="Print buildx commands without executing")
    args = parser.parse_args()

    if not args.push:
        args.load = True

    targets = args.only or list(IMAGES.keys())
    revision = git_revision()
    version = (ROOT / "VERSION").read_text(encoding="utf-8").strip()
    created = datetime.now(timezone.utc).isoformat()
    registry = args.registry.rstrip("/")
    sha_tag = f"sha-{revision[:12]}" if len(revision) >= 12 else None

    built_refs = []
    for name in targets:
        dockerfile, context = IMAGES[name]
        ref_primary = f"{registry}/skyshield-{name}:{args.tag}"
        refs = [ref_primary]
        if sha_tag and sha_tag != args.tag:
            refs.append(f"{registry}/skyshield-{name}:{sha_tag}")

        cmd = [
            "docker", "buildx", "build",
            "--platform", args.platform,
            "--file", str(ROOT / dockerfile),
            "--label", f"org.opencontainers.image.title=SkyShield {name}",
            "--label", f"org.opencontainers.image.version={version}",
            "--label", f"org.opencontainers.image.revision={revision}",
            "--label", f"org.opencontainers.image.created={created}",
            "--label", "org.opencontainers.image.source=https://github.com/Vme18000yuan/SkyShield",
        ]
        if name == "frontend":
            cmd += ["--build-arg", f"IMAGE_TAG={args.tag}"]
        if name == "firmware-worker":
            cmd += ["--build-arg", f"BAKE_GRYPE_DB={'1' if args.bake_grype_db else '0'}"]

        if args.push:
            output_spec = f"type=image,push=true,compression={args.compression},compression-level={args.compression_level},force-compression=true"
            for ref in refs:
                cmd += ["--tag", ref]
            cmd += ["--output", output_spec]
        else:
            for ref in refs:
                cmd += ["--tag", ref]
            cmd += ["--load"]

        cmd.append(str(ROOT / context))
        print(f"==> Building {name}: {ref_primary}", file=sys.stderr)
        if args.dry_run:
            print(" ".join(cmd))
        else:
            subprocess.run(cmd, check=True)
        built_refs.append(ref_primary)

    if args.load and not args.dry_run:
        print("\n=== Built Image Sizes ===", file=sys.stderr)
        for ref in built_refs:
            subprocess.run(
                ["docker", "images", "--format", "{{.Repository}}:{{.Tag}}\t{{.Size}}", ref],
                check=True,
            )


if __name__ == "__main__":
    raise SystemExit(main())
