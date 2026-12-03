# syntax=docker/dockerfile:1

# ---- build (runs natively on the build host, cross-compiles for the target) ----
# Base image pinned by digest; Dependabot proposes updates.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/mail-archiver-watchdog ./cmd/mail-archiver-watchdog

# ---- runtime: empty image + CA bundle + static binary (tzdata is embedded in the binary) ----
FROM scratch
LABEL org.opencontainers.image.source="https://github.com/virtualben89/mail-archiver-watchdog" \
      org.opencontainers.image.description="Stateless watchdog for Mail-Archiver: checks the read-only API and alerts via Gotify" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/mail-archiver-watchdog /mail-archiver-watchdog
USER 65532:65532
# No HEALTHCHECK here: /healthz is optional (LISTEN_ADDR). Configure it in compose, see README.
ENTRYPOINT ["/mail-archiver-watchdog"]
