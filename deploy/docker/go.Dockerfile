# One Dockerfile for every Go service. Build from the REPOSITORY ROOT, because each service's
# go.mod points at ../../libs:
#
#   docker build -f deploy/docker/go.Dockerfile --build-arg SERVICE=catalog -t eventx/catalog:dev .
#
# or all of them:  python scripts/build_images.py

ARG GO_VERSION=1.27.4

# ---- build ---------------------------------------------------------------------------------
# --platform=$BUILDPLATFORM: the compiler runs natively on whatever machine is building, and Go
# cross-compiles for the target. Building for an ARM server on an Intel laptop therefore needs
# no emulation.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS build
ARG SERVICE
ARG TARGETOS
ARG TARGETARCH
# How many packages compile at once. Lower it on a machine that is short of memory.
ARG JOBS=4
RUN test -n "$SERVICE" || { echo "pass --build-arg SERVICE=<name of a folder in services/>"; exit 1; }

WORKDIR /src
COPY libs ./libs
COPY services/${SERVICE} ./services/${SERVICE}
WORKDIR /src/services/${SERVICE}

# CGO off: a static binary that needs no C library at run time.
# GOTOOLCHAIN=local: fail rather than silently download a different Go.
ENV CGO_ENABLED=0 GOTOOLCHAIN=local

# The cache mounts keep downloaded modules and compiled packages between builds, and share them
# between services. They are not part of any image.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -p $JOBS -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# ---- run -----------------------------------------------------------------------------------
# Distroless "static": CA certificates, time zones and a user. No shell, no package manager, so
# there is very little for an attacker to use and very little to patch.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/server /server
# A number, not a name: Kubernetes can only verify "not root" from a number.
USER 65532:65532
# Exec form: the service is process 1 and receives SIGTERM itself, so it can shut down cleanly.
ENTRYPOINT ["/server"]
