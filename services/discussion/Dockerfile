# syntax=docker/dockerfile:1.7
# Build context: repository root
#   docker build -f services/discussion/Dockerfile -t olion-discussion:dev .
FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine AS builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-mod=readonly GOTOOLCHAIN=local

# Deterministic module caching: resolve modules before copying source.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY pkg ./pkg
COPY services/discussion ./services/discussion
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" \
      -o /out/discussion ./services/discussion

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
COPY --from=builder /out/discussion /usr/local/bin/discussion
COPY --from=builder /out/healthcheck /usr/local/bin/healthcheck
# 8082 is the public listener; 8092 is the internal-only listener used by
# Moderation. Never publish 8092 to the host or route it through the gateway.
ENV HEALTHCHECK_URL=http://127.0.0.1:8082/healthz
EXPOSE 8082 8092
USER 65532:65532
HEALTHCHECK --interval=10s --timeout=5s --retries=12 --start-period=20s CMD ["/usr/local/bin/healthcheck"]
ENTRYPOINT ["/usr/local/bin/discussion"]
