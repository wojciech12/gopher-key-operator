# Build the manager binary
# Override BASE_IMAGE to build from another registry, e.g. docker.io/library/golang:1.27.5
ARG BASE_IMAGE=toolchain
# Dependabot updates the Go release in a FROM line, not in an ARG, so the default has a stage of its own.
FROM --platform=$BUILDPLATFORM golang:1.27.5 AS toolchain
# The build runs on the machine's own platform and cross-compiles, so no platform is emulated.
FROM --platform=$BUILDPLATFORM ${BASE_IMAGE} AS builder
ARG TARGETOS
ARG TARGETARCH

WORKDIR /workspace
# Copy the Go Modules manifests
COPY go.mod go.mod
COPY go.sum go.sum
# cache deps before building and copying source so that we don't need to re-download as much
# and so that source changes don't invalidate our downloaded layer
RUN go mod download

# Copy the Go source (relies on .dockerignore to filter)
COPY . .

# The licence texts of the libraries compiled in, for the platform built: see hack/licenses.
RUN go build -o /tmp/licenses ./hack/licenses && \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} /tmp/licenses -out /licenses ./cmd

# Build
# the GOARCH has no default value to allow the binary to be built according to the host where the command
# was called. For example, if we call make docker-build in a local env which has the Apple Silicon M1 SO
# the docker BUILDPLATFORM arg will be linux/arm64 when for Apple x86 it will be linux/amd64. Therefore,
# by leaving it empty we can ensure that the container and binary shipped on it will have the same platform.
# -s -w leaves out the symbol table and debug data, which keeps the image under 30 MB compressed. Panics
# still name functions and lines.
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -a -trimpath -ldflags="-s -w" -o manager ./cmd

# Use distroless as minimal base image to package the manager binary
# Refer to https://github.com/GoogleContainerTools/distroless for more details
FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
# The source label links the published package to the repository.
LABEL org.opencontainers.image.source="https://github.com/wojciech12/gopher-key-operator" \
      org.opencontainers.image.licenses="Apache-2.0"
WORKDIR /
COPY --from=builder /workspace/manager .
COPY --from=builder /licenses /licenses
COPY LICENSE /licenses/gopher-key-operator/LICENSE
USER 65532:65532

ENTRYPOINT ["/manager"]
