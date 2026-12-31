# Build the manager binary natively on the build host and cross-compile for the
# target platform via GOOS/GOARCH, avoiding QEMU emulation of the Go toolchain.
FROM --platform=$BUILDPLATFORM golang:1.27.5 AS builder

WORKDIR /workspace

# cache deps before building and copying source so that we don't need to re-download as much
# and so that source changes don't invalidate our downloaded layer
COPY go.mod go.mod
COPY go.sum go.sum
RUN go mod download

# Copy the go source
COPY version version
COPY api/ api/
COPY cmd/ cmd/
COPY internal/ internal/
COPY pkg/ pkg/
COPY Makefile Makefile

ARG TARGETOS
ARG TARGETARCH

# Build
# the GOARCH has not a default value to allow the binary be built according to the host where the command
# was called. For example, if we call make docker-build in a local env which has the Apple Silicon M1 SO
# the docker BUILDPLATFORM arg will be linux/arm64 when for Apple x86 it will be linux/amd64. Therefore,
# by leaving it empty we can ensure that the container and binary shipped on it will have the same platform.
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -ldflags '-w -s' -o manager cmd/main.go
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -ldflags '-w -s' -o valkey-helper cmd/helper/main.go

FROM alpine:latest

RUN apk upgrade --no-cache

LABEL org.opencontainers.image.source=https://github.com/chideat/valkey-operator

WORKDIR /
COPY --link --from=builder --chmod=555 /workspace/manager .
COPY --link --from=builder --chmod=555 /workspace/valkey-helper /opt/valkey-helper
COPY --link --from=builder --chmod=555 /workspace/cmd/*.sh /opt/

ENV PATH="/opt:$PATH"

USER nobody:nobody

ENTRYPOINT ["/manager"]
