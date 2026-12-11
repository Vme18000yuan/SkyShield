# syntax=docker/dockerfile:1.7

# This Dockerfile is part of the public Runtime source closure. The resulting
# image is a lightweight bootstrap & deployment helper for portable releases.
FROM --platform=$BUILDPLATFORM golang:1.26.10 AS builder

ARG TARGETOS=linux
ARG TARGETARCH
ARG GO111MODULE=on
ARG GOPROXY=https://proxy.golang.org,direct
ENV GO111MODULE=$GO111MODULE \
    GOPROXY=$GOPROXY \
    CGO_ENABLED=0 \
    GOOS=$TARGETOS \
    GOARCH=$TARGETARCH

WORKDIR /src
COPY contracts/go.mod contracts/go.sum ./contracts/
COPY engine-go/go.mod engine-go/go.sum ./engine-go/
COPY third_party/artex/go.mod third_party/artex/go.sum ./third_party/artex/
COPY third_party/norma/go.mod third_party/norma/go.sum ./third_party/norma/
COPY third_party/go-mitmproxy/go.mod third_party/go-mitmproxy/go.sum ./third_party/go-mitmproxy/
COPY server/go.mod server/go.sum ./server/
RUN --mount=type=cache,target=/go/pkg/mod,sharing=locked \
    --mount=type=cache,target=/root/.cache/go-build,sharing=locked \
    cd server && go mod download

COPY contracts ./contracts
COPY engine-go ./engine-go
COPY third_party/artex ./third_party/artex
COPY third_party/norma ./third_party/norma
COPY third_party/go-mitmproxy ./third_party/go-mitmproxy
COPY server ./server
COPY extensions/workflows ./extensions/workflows
RUN --mount=type=cache,target=/go/pkg/mod,sharing=locked \
    --mount=type=cache,target=/root/.cache/go-build,sharing=locked \
    cd server && \
    go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/server ./cmd/server && \
    go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/skyshield-network-helper ./cmd/network-helper

FROM alpine:3.23.5

# Omit docker-cli-buildx (~74 MB) and legacy lunafox-upgrader (~13 MB across layers):
# portable deployment and updates never invoke buildx or the legacy upgrader daemon.
RUN apk add --no-cache \
    bash \
    ca-certificates \
    docker-cli=29.5.2-r0 \
    docker-cli-compose=2.40.3-r6 \
    python3 \
    git \
    openssl

WORKDIR /app
COPY --from=builder --chmod=0755 /out/server /usr/local/bin/server
COPY --from=builder --chmod=0755 /out/skyshield-network-helper /usr/local/bin/skyshield-network-helper
COPY --from=builder /src/extensions/workflows /usr/local/share/lunafox/workflows
COPY --chmod=0755 docker/bootstrap/bootstrap.sh /usr/local/bin/lunafox-bootstrap
COPY --chmod=0755 docker/bootstrap/cert-init.sh /usr/local/bin/lunafox-cert-init
COPY --chmod=0755 docker/bootstrap/config-init.sh /usr/local/bin/lunafox-config-init
COPY --chmod=0755 docker/bootstrap/release.sh /usr/local/bin/skyshield-release
COPY --chmod=0755 deploy.sh /usr/local/bin/skyshield-deploy
COPY --chmod=0755 docker/bootstrap/release-init.sh /usr/local/bin/skyshield-release-init
COPY --chmod=0755 scripts/tianqiong-volume-preflight.sh /usr/local/bin/tianqiong-volume-preflight
COPY --chmod=0755 scripts/deploy-pull.py /usr/local/lib/skyshield/scripts/deploy-pull.py
COPY scripts/afrog-manager.py /usr/local/lib/skyshield/scripts/afrog-manager.py
COPY scripts/system-update.py scripts/portable-update.py scripts/release_source.py /usr/local/lib/skyshield/scripts/
COPY tools/afrog /usr/local/lib/skyshield/tools/afrog
COPY compose.release.yaml engine-inventory.yaml /usr/local/share/skyshield/
COPY resources/wordlists /usr/local/share/skyshield/wordlists
COPY resources/fingerprints /usr/local/share/skyshield/fingerprints
COPY resources/loki/loki-config.yaml /usr/local/share/skyshield/loki-config.yaml

# Compose selects explicit entrypoints for the one-shot helpers.
# The default remains the business bootstrap command.
ENTRYPOINT ["/usr/local/bin/lunafox-bootstrap"]
