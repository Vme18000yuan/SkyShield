# syntax=docker/dockerfile:1.7
FROM golang:1.26.10 AS gateway
WORKDIR /build
COPY gateway.go ./gateway.go
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 go build -trimpath -o /gateway gateway.go

FROM debian:bookworm-20260112-slim
COPY --from=gateway /gateway /usr/local/bin/afrog-observe
COPY afrog /usr/local/lib/afrog/afrog
COPY LICENSE.afrog /usr/share/licenses/afrog/LICENSE
COPY readonly-policy.yaml /etc/afrog/readonly-policy.yaml
WORKDIR /root
EXPOSE 16870
ENTRYPOINT ["/usr/local/bin/afrog-observe"]
