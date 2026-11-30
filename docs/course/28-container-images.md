Title: Container images: small, safe and built for ARM
Part: Deploy
Time: 2 hours
Summary: One Dockerfile for all seven Go services: a two-stage build, an allow-listed build context, a non-root image with no shell, and ARM builds from an Intel laptop.

## Goal

Turn each service into one file that runs the same everywhere. Kubernetes (the next chapters) runs **images**, not source code. The web app is hosted on Vercel, so it needs none.

## Run it

```bash
python scripts/build_images.py --check-context            # what can a build see?
python scripts/build_images.py                            # all seven, for this machine
docker compose -f deploy/docker-compose.yml up -d db redis
python scripts/build_images.py --smoke                    # catalog + gateway, from the images
python scripts/build_images.py gateway catalog --platform linux/arm64
python scripts/build_images.py --smoke --platform linux/arm64
```

The first build downloads the Go image and every module. On a machine short of memory add `--jobs 1`.

## The ideas

### 1. Two stages

An image is a stack of files plus "run this". `deploy/docker/go.Dockerfile` uses two:

| Stage | Starts from | Holds | Kept? |
|---|---|---|---|
| build | `golang:1.27.4-alpine` (382 MB) | compiler, source, module cache | no |
| run | `distroless/static` | your binary, CA certificates, time zones | **yes** |

Only what the last stage copies is shipped. The source code and compiler never reach the server.

One file serves every service because they are laid out alike: `--build-arg SERVICE=catalog`.

### 2. The build context, and your secrets

`docker build ... .` sends the folder `.` to the builder. Ours must be the **repository root**, because each `go.mod` points at `../../libs`. The root also holds `.env`.

So `.dockerignore` is an **allow list**: `*` first, then `!libs` and `!services`, then the unwanted files inside them. A deny list fails open: the day someone adds `prod.env` or a key file, it is sent unless they remembered to list it.

!!! warning "A secret in an image stays there"
    Deleting a file in a later step does not remove it from the earlier layer. Anyone who can pull the image can read it. Secrets are given to a container when it **runs**, never when it is built.

`--check-context` runs a throwaway build that lists what arrived, and fails on anything outside `libs/` and `services/`, or any `.env` or key file.

### 3. Building for another processor

A free Oracle server has an **ARM** processor; your laptop is most likely Intel or AMD. A binary built for one will not run on the other.

```dockerfile
FROM --platform=$BUILDPLATFORM golang:... AS build
...
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build ...
```

`$BUILDPLATFORM` keeps the **compiler** native, and Go produces code for the target. Without it Docker would emulate an ARM machine to run the compiler, which is far slower. This works because `CGO_ENABLED=0`: no C code, so no C cross-compiler and no C library needed at run time.

### 4. Nothing to attack with

- **No shell, no package manager** (distroless). Someone who finds a bug in a service has few tools to use next. The price: you cannot `docker exec ... sh` to look around. Use logs and metrics.
- **Not root**, written as a number: `USER 65532:65532`. Kubernetes can only verify a number.
- The smoke test also runs with a **read-only filesystem** and every Linux capability dropped. The services write nothing to disk, so nothing breaks.

### 5. Stopping politely

Kubernetes stops a container by sending **SIGTERM**, waiting, then killing it. `ENTRYPOINT ["/server"]` (exec form) makes your program process 1, so it receives the signal itself; the services already finish open requests on it. Written as a plain string, a shell would sit in between and not pass it on.

### 6. Caches

`RUN --mount=type=cache` keeps modules and compiled packages between builds, shared by all services, outside any image. The second and later services build much faster. A fresh CI machine starts with an empty cache (a later chapter deals with that).

## What came out

| Service | Binary | All files in the image |
|---|---|---|
| gateway | 11.4 MB | 13.4 MB |
| waitingroom | 12.3 MB | 14.3 MB |
| payment | 18.5 MB | 20.5 MB |
| booking | 22.8 MB | 24.8 MB |
| notification | 23.4 MB | 25.4 MB |
| catalog | 25.9 MB | 27.9 MB |
| auth | 26.6 MB | 28.6 MB |

These are the amd64 builds. `docker image ls` reports somewhat larger sizes, which depend on how Docker stores images.

## What the script checks

After every build: the architecture asked for, the non-root user, the entry point, a `/server` binary, and no `.env`, source file or shell inside. The smoke test starts two images, sends a request through gateway to catalog to the database, then stops both and checks they exited cleanly.

A check is worth writing when a mistake would be silent. An image that runs as root works perfectly until the day it matters.

## Limits

- Base images are named by tag, which can move. Pinning by digest, and scanning for known vulnerabilities, belong in CI.
- The ARM images were run under emulation, not yet on an ARM server.
- Database migrations are not in these images. They get their own step with the data layer.

## Try it

!!! try "Break the allow list"
    Replace `*` and the `!` lines in `.dockerignore` with a single `.env`. Run `--check-context`. What else was about to be sent?

!!! try "Run it as root"
    Delete the `USER` line and use `gcr.io/distroless/static-debian12` (without `:nonroot`). Build one service. What does the script say?

!!! try "Look for a shell"
    Run `docker run --rm --entrypoint sh eventx/gateway:dev`. Explain the error.

## Check yourself

1. Why must the build context be the repository root, and what risk does that bring?
2. What does `$BUILDPLATFORM` change, and why does it need CGO off?
3. You deleted a key file in the last line of a Dockerfile. Is it gone?
4. Why does the exec form of `ENTRYPOINT` matter during a rolling update?
