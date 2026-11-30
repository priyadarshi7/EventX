#!/usr/bin/env python3
"""Build the backend's container images, and check what came out.

    python scripts/build_images.py                         # all services, for this machine
    python scripts/build_images.py catalog gateway         # some of them
    python scripts/build_images.py --platform linux/arm64  # for an ARM server
    python scripts/build_images.py --check-context         # what can a build see? (no secrets)
    python scripts/build_images.py --smoke                 # run catalog + gateway from the images

Images are named eventx/<service>:<tag>, with -<arch> added when --platform is given, so builds
for different machines sit side by side. --smoke needs the compose database and Redis running.
"""

import argparse
import json
import os
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
DOCKERFILE = ROOT / "deploy" / "docker" / "go.Dockerfile"
SERVICES = ["auth", "catalog", "booking", "payment", "notification", "gateway", "waitingroom"]
RUN_AS = "65532:65532"


def docker(*args: str, **kw) -> subprocess.CompletedProcess:
    return subprocess.run(["docker", *args], cwd=ROOT, check=True, **kw)


def output(*args: str) -> str:
    return docker(*args, capture_output=True, text=True, encoding="utf-8").stdout.strip()


# ---- the build context ------------------------------------------------------------------

def check_context() -> None:
    """Send the context to a throwaway build that only lists it. A secret here could end up in
    an image, or in a build cache that gets shared."""
    probe = "FROM alpine:3.21\nCOPY . /context\nRUN cd /context && find . -type f | sort > /files\n"
    tag = "eventx/context-probe"
    docker("build", "--quiet", "--no-cache", "-t", tag, "-f", "-", ".", input=probe.encode(), stdout=subprocess.DEVNULL)
    try:
        files = output("run", "--rm", tag, "cat", "/files").splitlines()
    finally:
        docker("image", "rm", tag, stdout=subprocess.DEVNULL)
    leaked = [f for f in files if Path(f).name.startswith(".env") or f.endswith((".pem", ".key", ".exe"))]
    outside = [f for f in files if not f.startswith(("./libs/", "./services/"))]
    print(f"build context: {len(files)} files")
    if leaked or outside:
        sys.exit("these must not be in the build context (see .dockerignore):\n  " + "\n  ".join(leaked + outside))
    print("only libs/ and services/, no .env or key files")


# ---- building ---------------------------------------------------------------------------

def image_name(service: str, tag: str, platform: str | None) -> str:
    suffix = f"-{platform.split('/')[1]}" if platform else ""
    return f"eventx/{service}:{tag}{suffix}"


def require_free_space(minimum_gb: float) -> None:
    # Docker Desktop keeps its disk on the system drive, and a full drive breaks far more than a build.
    free = shutil.disk_usage(Path.home()).free / 1024**3
    if free < minimum_gb:
        sys.exit(f"only {free:.1f} GB free on the drive holding your home folder (want {minimum_gb} GB): stopping")


def build(service: str, image: str, platform: str | None, jobs: int) -> None:
    args = ["build", "-f", str(DOCKERFILE), "--build-arg", f"SERVICE={service}",
            "--build-arg", f"JOBS={jobs}", "--provenance=false", "-t", image]
    if platform:
        args += ["--platform", platform]
    docker(*args, "--progress=plain" if os.environ.get("VERBOSE") else "--quiet", ".", stdout=subprocess.DEVNULL)


def check_image(image: str, platform: str | None) -> str:
    """What the image claims to be, and what is really inside it."""
    info = json.loads(output("image", "inspect", image))[0]
    problems = []
    arch = info["Architecture"]
    if platform and arch != platform.split("/")[1]:
        problems.append(f"built for {arch}, asked for {platform}")
    if info["Config"].get("User") != RUN_AS:
        problems.append(f"runs as {info['Config'].get('User') or 'root'}")
    if info["Config"].get("Entrypoint") != ["/server"]:
        problems.append(f"entrypoint is {info['Config'].get('Entrypoint')}")

    container = output("create", *(["--platform", platform] if platform else []), image)
    try:
        with tempfile.TemporaryDirectory() as tmp:
            archive = Path(tmp) / "fs.tar"
            docker("export", "-o", str(archive), container)
            with tarfile.open(archive) as tar:
                members = {m.name: m.size for m in tar.getmembers() if m.isfile()}
    finally:
        docker("rm", container, stdout=subprocess.DEVNULL)
    if "server" not in members:
        problems.append("no /server binary")
    unwanted = [n for n in members if Path(n).name.startswith(".env") or n.endswith((".go", "bin/sh", "bin/bash"))]
    if unwanted:
        problems.append("contains " + ", ".join(unwanted[:5]))
    if problems:
        sys.exit(f"{image}: " + "; ".join(problems))
    binary = members["server"] / 1024**2
    total = sum(members.values()) / 1024**2
    return f"{image:36} {arch:6} binary {binary:5.1f} MB, files in image {total:5.1f} MB, user {RUN_AS}"


# ---- running them -----------------------------------------------------------------------

def get(url: str) -> int:
    try:
        with urllib.request.urlopen(url, timeout=5) as res:
            return res.status
    except urllib.error.HTTPError as e:
        return e.code
    except OSError:
        return 0


def wait_for(url: str, seconds: float = 40) -> int:
    end = time.monotonic() + seconds
    while (code := get(url)) != 200 and time.monotonic() < end:
        time.sleep(0.5)
    return code


def smoke(tag: str, platform: str | None) -> None:
    """Catalog and gateway, started from their images on a private network. Both only read, so this
    is safe beside a running development setup."""
    sys.path.insert(0, str(ROOT / "scripts"))
    from run_service import build_env

    dev = build_env("catalog")
    network, catalog, gateway = "eventx-smoke", "eventx-smoke-catalog", "eventx-smoke-gateway"
    for name in (catalog, gateway):
        subprocess.run(["docker", "rm", "-f", name], capture_output=True)
    subprocess.run(["docker", "network", "rm", network], capture_output=True)
    # Inside a container "localhost" is the container itself; the host has another name.
    inside = {k: dev[k].replace("localhost", "host.docker.internal") for k in ("DATABASE_URL", "REDIS_URL") if dev.get(k)}
    inside["JWT_PUBLIC_KEY"] = dev["JWT_PUBLIC_KEY"]
    inside["PORT"] = "8080"
    run = ["run", "-d", "--network", network, "--add-host", "host.docker.internal:host-gateway",
           "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges"]
    if platform:
        run += ["--platform", platform]
    try:
        docker("network", "create", network, stdout=subprocess.DEVNULL)
        # Values travel through the environment, not the command line, so they are not listed there.
        docker(*run, "--name", catalog, "-p", "127.0.0.1:18080:8080", *[a for k in inside for a in ("-e", k)],
               image_name("catalog", tag, platform), env={**os.environ, **inside}, stdout=subprocess.DEVNULL)
        docker(*run, "--name", gateway, "-p", "127.0.0.1:18000:8000", "-e", f"CATALOG_URL=http://{catalog}:8080",
               image_name("gateway", tag, platform), stdout=subprocess.DEVNULL)
        checks = [
            ("catalog is alive", "http://127.0.0.1:18080/healthz"),
            ("catalog reaches its database", "http://127.0.0.1:18080/readyz"),
            ("gateway is alive", "http://127.0.0.1:18000/healthz"),
            ("gateway -> catalog -> database", "http://127.0.0.1:18000/catalog/cities"),
        ]
        failed = False
        for label, url in checks:
            code = wait_for(url)
            failed |= code != 200
            print(f"  {'ok  ' if code == 200 else 'FAIL'} {label}: {code}")
        started = time.monotonic()
        docker("stop", gateway, catalog, stdout=subprocess.DEVNULL)
        took = time.monotonic() - started
        codes = output("inspect", "-f", "{{.State.ExitCode}}", gateway, catalog).split()
        clean = codes == ["0", "0"]
        failed |= not clean
        print(f"  {'ok  ' if clean else 'FAIL'} both stopped on SIGTERM in {took:.1f} s, exit codes {', '.join(codes)}")
        if failed:
            for name in (catalog, gateway):
                print(f"--- {name}")
                subprocess.run(["docker", "logs", "--tail", "20", name])
            sys.exit(1)
    finally:
        for name in (catalog, gateway):
            subprocess.run(["docker", "rm", "-f", name], capture_output=True)
        subprocess.run(["docker", "network", "rm", network], capture_output=True)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("services", nargs="*", help=f"default: {' '.join(SERVICES)}")
    parser.add_argument("--platform", help="for example linux/arm64; default is this machine's")
    parser.add_argument("--tag", default="dev")
    parser.add_argument("--jobs", type=int, default=4, help="packages compiled at once (fewer uses less memory)")
    parser.add_argument("--min-free-gb", type=float, default=2.0)
    only = parser.add_mutually_exclusive_group()
    only.add_argument("--check-context", action="store_true")
    only.add_argument("--smoke", action="store_true", help="run images already built")
    args = parser.parse_args()
    unknown = set(args.services) - set(SERVICES)
    if unknown:
        parser.error(f"unknown service: {', '.join(sorted(unknown))}")

    if args.check_context:
        check_context()
    elif args.smoke:
        smoke(args.tag, args.platform)
    else:
        for service in args.services or SERVICES:
            require_free_space(args.min_free_gb)
            image = image_name(service, args.tag, args.platform)
            started = time.monotonic()
            build(service, image, args.platform, args.jobs)
            took = time.monotonic() - started
            print(f"{check_image(image, args.platform)}  (built in {took:.0f} s)", flush=True)


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as e:
        sys.exit(f"docker failed: {' '.join(map(str, e.cmd[:3]))} (exit {e.returncode}); set VERBOSE=1 to see the build")
