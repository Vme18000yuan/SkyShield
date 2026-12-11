# syntax=docker/dockerfile:1.7
# Build from repository root:
#   docker build -f tools/firmware/Dockerfile -t skyshield-firmware-worker:1.0 .
# Optional air-gapped build with baked offline Grype CVE DB (~3.5 GB unpacked):
#   docker build --build-arg BAKE_GRYPE_DB=1 -f tools/firmware/Dockerfile -t skyshield-firmware-worker:1.0 .

FROM node:24.22.1-bookworm-slim AS node
RUN npm install -g rea-agents@6.10.1 --no-audit --no-fund \
    && npm cache clean --force \
    && rm -rf /usr/local/lib/node_modules/rea-agents/website \
    && find /usr/local/lib/node_modules/rea-agents -type f \( -name '*.map' -o -name '*.d.ts' -o -name '*.md' \) -delete

FROM rust:1.94-slim-bookworm AS binwalk
RUN apt-get update && apt-get install -y --no-install-recommends build-essential pkg-config libfontconfig1-dev liblzma-dev libssl-dev && rm -rf /var/lib/apt/lists/*
RUN cargo install binwalk --version 3.1.0 --locked && strip /usr/local/cargo/bin/binwalk

FROM anchore/syft:v1.57.2 AS syft
FROM anchore/grype:v0.122.1 AS grype

# Build Python virtualenv in an isolated builder stage so gcc/g++/dev headers
# (~350 MB unpacked) never enter the runtime image.
FROM ubuntu:noble AS python-builder
ENV DEBIAN_FRONTEND=noninteractive PIP_DISABLE_PIP_VERSION_CHECK=1 PYTHONDONTWRITEBYTECODE=1
RUN apt-get update && apt-get install -y --no-install-recommends \
    python3 python3-venv python3-dev build-essential pkg-config \
    libssl-dev liblzma-dev zlib1g-dev \
    && rm -rf /var/lib/apt/lists/*
RUN python3 -m venv /opt/venv \
    && /opt/venv/bin/pip install --no-cache-dir \
       unblob==26.6.4 ubi-reader==0.8.16 jefferson==0.4.8 yara-x==1.24.0 \
    && find /opt/venv -type d \( -name '__pycache__' -o -name 'tests' -o -name 'test' \) -prune -exec rm -rf {} + \
    && find /opt/venv -type f \( -name '*.pyc' -o -name '*.pyo' \) -delete

# Fetch, verify, and prune Ghidra to headless static-analysis components
# (drops ~380 MB of GUI docs, IDE extensions, Windows/macOS natives, and debuggers).
FROM debian:bookworm-slim AS ghidra-fetcher
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl unzip && rm -rf /var/lib/apt/lists/*
RUN curl -fL --retry 3 -o /tmp/ghidra.zip https://github.com/NationalSecurityAgency/ghidra/releases/download/Ghidra_12.2_build/ghidra_12.2_PUBLIC_20261016.zip \
    && echo '2c2cd776db3c1f6a097ba418922378ac3649cadd5e844a6f5f088ae628a7be67  /tmp/ghidra.zip' | sha256sum -c - \
    && unzip -q /tmp/ghidra.zip -d /opt \
    && rm -rf /tmp/ghidra.zip \
       /opt/ghidra_12.2_PUBLIC/docs \
       /opt/ghidra_12.2_PUBLIC/Extensions \
       /opt/ghidra_12.2_PUBLIC/Ghidra/Debug \
       /opt/ghidra_12.2_PUBLIC/Ghidra/Features/BSim \
       /opt/ghidra_12.2_PUBLIC/Ghidra/Features/GhidraServer \
       /opt/ghidra_12.2_PUBLIC/Ghidra/Features/PyGhidra \
    && find /opt/ghidra_12.2_PUBLIC -type d \( -name 'win_x86_64' -o -name 'win_x86_32' -o -name 'mac_x86_64' -o -name 'mac_arm_64' \) -prune -exec rm -rf {} +

FROM eclipse-temurin:25-jdk-noble
ENV DEBIAN_FRONTEND=noninteractive PIP_DISABLE_PIP_VERSION_CHECK=1 PYTHONDONTWRITEBYTECODE=1 \
    GHIDRA_INSTALL_DIR=/opt/ghidra_12.2_PUBLIC HOME=/tmp/home XDG_CACHE_HOME=/tmp/cache \
    GRYPE_DB_CACHE_DIR=/opt/grype-db GRYPE_DB_AUTO_UPDATE=false GRYPE_CHECK_FOR_APP_UPDATE=false \
    SYFT_CHECK_FOR_APP_UPDATE=false

# Install only runtime filesystem extractors and verified Sasquatch in one layer.
RUN set -eu; \
    apt-get update && apt-get install -y --no-install-recommends \
      python3 libmagic1 libfontconfig1 file binutils \
      squashfs-tools e2fsprogs p7zip-full lzip lz4 lzop zstd cabextract unar device-tree-compiler \
      erofs-utils lziprecover partclone android-sdk-libsparse-utils \
      openssl curl unzip ca-certificates; \
    arch="$(dpkg --print-architecture)"; \
    case "$arch" in \
      amd64) checksum=efbc92bd27594e01211e1b582f105a463a0017360a0746a93de3f283906ade95 ;; \
      arm64) checksum=28e57a4ff545da32a65c3e061ff8a51e5ebaa5d170985c49f0b3eef08923476e ;; \
      *) exit 1 ;; \
    esac; \
    curl -fL --retry 3 -o /tmp/sasquatch.deb "https://github.com/onekey-sec/sasquatch/releases/download/sasquatch-v4.5.1-6/sasquatch_1.0_${arch}.deb"; \
    echo "$checksum  /tmp/sasquatch.deb" | sha256sum -c -; \
    apt-get install -y --no-install-recommends /tmp/sasquatch.deb; \
    apt-get purge -y --auto-remove curl; \
    rm -rf /var/lib/apt/lists/* /tmp/sasquatch.deb /usr/share/doc/* /usr/share/man/* /usr/share/info/*

COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules/rea-agents /usr/local/lib/node_modules/rea-agents
RUN ln -s ../lib/node_modules/rea-agents/scripts/rea.mjs /usr/local/bin/rea \
    && ln -s ../lib/node_modules/rea-agents/scripts/rea.mjs /usr/local/bin/rea-agents
COPY --from=binwalk /usr/local/cargo/bin/binwalk /usr/local/bin/binwalk
COPY --from=syft /syft /usr/local/bin/syft
COPY --from=grype /grype /usr/local/bin/grype
COPY --from=python-builder /opt/venv /opt/venv
ENV PATH=/opt/venv/bin:$PATH
COPY --from=ghidra-fetcher /opt/ghidra_12.2_PUBLIC /opt/ghidra_12.2_PUBLIC

# By default, keep the 3.5 GB Grype CVE database out of the container image and
# sync it into persistent storage via `./deploy.sh sync-firmware-db` (reused
# across upgrades and stays fresh). Pass --build-arg BAKE_GRYPE_DB=1 for a
# self-contained offline image.
ARG BAKE_GRYPE_DB=0
RUN mkdir -p /opt/grype-db && \
    if [ "$BAKE_GRYPE_DB" = "1" ]; then \
      GRYPE_DB_AUTO_UPDATE=true grype db update && chmod -R a+rX /opt/grype-db; \
    fi

COPY tools/firmware/worker.py tools/firmware/triage.py tools/firmware/reverse_result.py tools/firmware/firmware_formats.py tools/firmware/program_image.py tools/firmware/ghidra_backend.py tools/firmware/ghidra_profiles.py tools/firmware/static.yar /opt/firmware/
COPY tools/firmware/ghidra/ /opt/firmware/ghidra/
WORKDIR /work
ENTRYPOINT ["python3", "/opt/firmware/worker.py"]
