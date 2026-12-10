# syntax=docker/dockerfile:1.7

# This Dockerfile is part of the public Runtime source closure. The resulting
# image is a one-shot bootstrap runtime that prepares the Compose-managed Agent identity.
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
    go build -trimpath -buildvcs=false -o /out/server ./cmd/server && \
    go build -trimpath -buildvcs=false -o /out/skyshield-network-helper ./cmd/network-helper && \
    go build -trimpath -buildvcs=false -o /out/lunafox-upgrader ./cmd/lunafox-upgrader

FROM alpine:3.23.5

RUN apk add --no-cache \
    bash \
    ca-certificates \
    docker-cli=29.5.2-r0 \
    docker-cli-compose=2.40.3-r6 \
    docker-cli-buildx \
    python3 \
    git \
    openssl

WORKDIR /app
COPY --from=builder /out/server /usr/local/bin/server
COPY --from=builder /out/skyshield-network-helper /usr/local/bin/skyshield-network-helper
COPY --from=builder /out/lunafox-upgrader /usr/local/bin/lunafox-upgrader
COPY --from=builder /src/extensions/workflows /usr/local/share/lunafox/workflows
COPY docker/bootstrap/bootstrap.sh /usr/local/bin/lunafox-bootstrap
COPY docker/bootstrap/cert-init.sh /usr/local/bin/lunafox-cert-init
COPY docker/bootstrap/config-init.sh /usr/local/bin/lunafox-config-init
COPY docker/bootstrap/release.sh /usr/local/bin/skyshield-release
COPY deploy.sh /usr/local/bin/skyshield-deploy
COPY scripts/afrog-manager.py /usr/local/lib/skyshield/scripts/afrog-manager.py
COPY scripts/system-update.py scripts/portable-update.py scripts/release_source.py /usr/local/lib/skyshield/scripts/
COPY tools/afrog /usr/local/lib/skyshield/tools/afrog
COPY docker/bootstrap/release-init.sh /usr/local/bin/skyshield-release-init
COPY scripts/tianqiong-volume-preflight.sh /usr/local/bin/tianqiong-volume-preflight
COPY compose.release.yaml engine-inventory.yaml /usr/local/share/skyshield/
COPY resources/wordlists /usr/local/share/skyshield/wordlists
COPY resources/fingerprints /usr/local/share/skyshield/fingerprints
COPY resources/loki/loki-config.yaml /usr/local/share/skyshield/loki-config.yaml
RUN chmod 0755 /usr/local/bin/skyshield-release /usr/local/bin/skyshield-deploy /usr/local/bin/skyshield-release-init /usr/local/bin/tianqiong-volume-preflight
RUN chmod 0755 /usr/local/bin/lunafox-bootstrap /usr/local/bin/lunafox-cert-init /usr/local/bin/lunafox-config-init /usr/local/bin/lunafox-upgrader

# Compose selects explicit entrypoints for the long-running upgrader and the
# one-shot helpers. The default remains the business bootstrap command.
ENTRYPOINT ["/usr/local/bin/lunafox-bootstrap"]
