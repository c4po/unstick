# syntax=docker/dockerfile:1
#
# The hub image: one static Go binary on a distroless base, running as a non-root user.
# Build context is this directory (hub/):   docker build --tag unstick-hub hub
#
# Both base images are pinned by digest (the tag is only a comment for humans); Dependabot proposes new digests.
# Multi-arch: the builder always runs natively and cross-compiles, so `--platform linux/amd64,linux/arm64` needs no emulation.

FROM --platform=$BUILDPLATFORM golang:1.26@sha256:32e4116251cf38ec753a68834050bf4c973d3fd6678ffc02a0d932d1bcd4b0f3 AS build
# Never let the Go command fetch another toolchain behind our back: the one in this image is the one that builds.
ENV GOTOOLCHAIN=local CGO_ENABLED=0
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
# Only the hub binary. cmd/unstick-testdb (a test tool that creates and drops schemas) is not built and not copied.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/unstick-hub ./cmd/unstick-hub

# gcr.io/distroless/static-debian13:nonroot — CA certificates (for Apple's push servers), tzdata, /etc/passwd with uid 65532, no shell.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG REVISION=unknown
LABEL org.opencontainers.image.title="unstick-hub" \
      org.opencontainers.image.description="Unstick hub: lets AI agents ask a human for a decision on iPhone, Apple Watch and AirPods" \
      org.opencontainers.image.source="https://github.com/c4po/unstick" \
      org.opencontainers.image.revision="$REVISION"
COPY --from=build /out/unstick-hub /unstick-hub
USER 65532:65532
# 8080: the API (PORT). 9090: Prometheus metrics, only when HUB_METRICS_ADDR=:9090 is set; never route it through a public load balancer.
EXPOSE 8080 9090
# The command is `serve`; `migrate` and `admin …` are the other commands:  docker run … unstick-hub migrate
ENTRYPOINT ["/unstick-hub"]
CMD ["serve"]
