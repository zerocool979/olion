# syntax=docker/dockerfile:1.7
# Build context: repository root
#   docker build -f services/auth/Dockerfile -t olion-auth:dev .
FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine AS builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-mod=readonly GOTOOLCHAIN=local

# Deterministic module caching: resolve modules before copying source.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY pkg ./pkg
COPY services/auth ./services/auth
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" \
      -o /out/auth ./services/auth

# Tiny stdlib-only probe. The runtime image gets no curl/wget/shell.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    printf '%s\n' \
      'package main' \
      '' \
      'import (' \
      '    "net/http"' \
      '    "os"' \
      '    "time"' \
      ')' \
      '' \
      'func main() {' \
      '    url := os.Getenv("HEALTHCHECK_URL")' \
      '    if url == "" { os.Exit(1) }' \
      '    client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}' \
      '    resp, err := client.Get(url)' \
      '    if err != nil { os.Exit(1) }' \
      '    defer resp.Body.Close()' \
      '    if resp.StatusCode < 200 || resp.StatusCode >= 300 { os.Exit(1) }' \
      '}' \
      > healthcheck.go && \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" \
      -o /out/healthcheck healthcheck.go

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/auth /usr/local/bin/auth
COPY --from=builder /out/healthcheck /usr/local/bin/healthcheck
# The file mailer writes to MAIL_DIR during local development; /tmp is writable
# by the non-root user in distroless. Production uses SMTP instead.
WORKDIR /tmp
ENV MAIL_DIR=/tmp/.mail \
    HEALTHCHECK_URL=http://127.0.0.1:8081/healthz
EXPOSE 8081
USER 65532:65532
HEALTHCHECK --interval=10s --timeout=5s --retries=12 --start-period=20s CMD ["/usr/local/bin/healthcheck"]
ENTRYPOINT ["/usr/local/bin/auth"]
