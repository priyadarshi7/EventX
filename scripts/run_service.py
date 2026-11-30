#!/usr/bin/env python3
"""Run one eventX service in development with the right environment.

    python scripts/run_service.py payment      # or: auth | catalog | booking | waitingroom

Why this exists: the Go services read REAL environment variables and never load a
.env file (that is deliberate: production gets its config from the platform's secret
store, not from a file in the image). This script is the dev-only bridge.

Layering, later wins:
  1. per-service dev defaults (port, database name, service URLs)
  2. the shared  <repo>/.env             (secrets used by several services)
  3. the service <repo>/services/<name>/.env   (only this service)
  4. variables already set in your shell

DATABASE_URL in the shared .env is treated as the dev Postgres SERVER: each service
gets the same server but its own database name. JWT_PUBLIC_KEY is derived from
JWT_SEED so you never copy it around.

Nothing here is used in production.
"""

import base64
import os
import re
import subprocess
import sys
from pathlib import Path
from urllib.parse import urlsplit, urlunsplit

ROOT = Path(__file__).resolve().parent.parent

SERVICES = {
    #            port   database
    "catalog": ("8080", "eventx"),
    "auth": ("8081", "auth"),
    "booking": ("8082", "booking"),
    "payment": ("8083", "payment"),
    "notification": ("8084", "notification"),
    "gateway": ("8000", ""),  # no database: it only forwards
    "waitingroom": ("8085", ""),  # no database: the queue lives in Redis
    "mailcheck": ("0", "notification"),  # one-off: sends a test email, see services/notification/cmd/mailcheck
    "storagecheck": ("0", ""),  # one-off: tries the picture storage settings, see services/catalog/cmd/storagecheck
}

# Least privilege: a secret is only handed to the service that needs it, so a bug or a leaked
# log line in catalog can never expose the payment gateway secret or the token-signing seed.
ONLY_FOR = {
    "RAZORPAY_": "payment",
    "PAYMENT_PROVIDER": "payment",
    "MOCK_SECRET": "payment",
    "SMTP_": ("notification", "mailcheck"),
    "GOOGLE_": "auth",
    "S3_": ("catalog", "storagecheck"),  # picture storage keys have full access to every bucket
    "FRONTEND_URL": "auth",
    "WEB_REFRESH_": "catalog",  # tells the website that an event changed
    "JWT_SEED": "auth",
    "PASS_SEED": "waitingroom",  # signs admission passes
    "PASS_PUBLIC_KEY": "booking",  # checks them
}

# The key pair for admission passes, for development only (like the dev INTERNAL_TOKEN below).
# Production sets its own PASS_SEED, and gives booking only the public half.
DEV_PASS_SEED = base64.b64encode(b"eventx-dev-admission-pass-seed!!").decode()

# The gateway faces the internet, so it gets a WHITELIST instead of everything: it must never
# hold the internal service token, a database URL or any other service secret. If it is ever
# compromised, those are not in its memory.
GATEWAY_ENV = {
    "PORT", "AUTH_URL", "CATALOG_URL", "BOOKING_URL", "PAYMENT_URL", "QUEUE_URL", "REDIS_URL",
    "TRUSTED_PROXIES", "MAX_BODY_BYTES", "RATE_GLOBAL_PER_MIN", "RATE_WRITE_PER_MIN", "RATE_WEBHOOK_PER_MIN",
    "RATE_QUEUE_PER_MIN",
}

# The waiting room also faces the crowd: Redis, the PUBLIC login key, its own pass-signing key
# and where booking is. No database, no service token.
WAITINGROOM_ENV = {"PORT", "REDIS_URL", "JWT_PUBLIC_KEY", "PASS_SEED", "BOOKING_URL"}

LINE = re.compile(r"^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*?)\s*$")


def load_env_file(path: Path) -> dict[str, str]:
    """Tolerant dotenv parser: spaces around '=', optional quotes, # comments."""
    out: dict[str, str] = {}
    if not path.exists():
        return out
    for raw in path.read_text(encoding="utf-8-sig").splitlines():
        if not raw.strip() or raw.lstrip().startswith("#"):
            continue
        m = LINE.match(raw)
        if not m:
            sys.exit(f"{path}: cannot parse line (expected KEY=value): {raw[:40]!r}")
        key, val = m.groups()
        if len(val) >= 2 and val[0] == val[-1] and val[0] in "\"'":
            val = val[1:-1]
        elif " #" in val:  # inline comment on an unquoted value
            val = val.split(" #", 1)[0].rstrip()
        out[key] = val
    return out


def with_database(url: str, name: str) -> str:
    p = urlsplit(url)
    return urlunsplit((p.scheme, p.netloc, "/" + name, p.query, p.fragment))


def public_key_from_seed(seed_b64: str, what: str = "JWT_SEED") -> str:
    from cryptography.hazmat.primitives import serialization
    from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

    seed = base64.b64decode(seed_b64)
    if len(seed) != 32:
        sys.exit(f"{what} must be base64 of 32 bytes")
    pub = Ed25519PrivateKey.from_private_bytes(seed).public_key().public_bytes(
        serialization.Encoding.Raw, serialization.PublicFormat.Raw
    )
    return base64.b64encode(pub).decode()


# Service-to-service gRPC ports (only these four serve gRPC).
GRPC_PORTS = {"catalog": "9080", "auth": "9081", "booking": "9082", "payment": "9083"}


def build_env(name: str) -> dict[str, str]:
    port, db = SERVICES[name]
    shared = load_env_file(ROOT / ".env")
    own = load_env_file(ROOT / "services" / name / ".env")

    env: dict[str, str] = {
        "PORT": port,
        "BOOKING_URL": "http://localhost:8082",
        "CATALOG_URL": "http://localhost:8080",
        "KAFKA_BROKERS": "localhost:9092",
        "AUTH_URL": "http://localhost:8081",
        "PAYMENT_URL": "http://localhost:8083",
        "QUEUE_URL": "http://localhost:8085",
        "CATALOG_GRPC_ADDR": "localhost:9080",
        "AUTH_GRPC_ADDR": "localhost:9081",
        "BOOKING_GRPC_ADDR": "localhost:9082",
        "PAYMENT_GRPC_ADDR": "localhost:9083",
        # Who sends booking's events to Kafka: "cdc" (Debezium, see scripts/cdc.py) or "poll".
        "OUTBOX_PUBLISHER": "cdc",
        # In development the proxies in front of a service are on this machine: the gateway
        # (for the backends) and the Next.js server (for the gateway).
        "TRUSTED_PROXIES": "127.0.0.1/32,::1/128",
        "INTERNAL_TOKEN": "dev-internal-token-change-me",
        "COOKIE_SECURE": "false",
        "COOKIE_PATH": "/api/auth",
        # Development values; the website knows the same ones (web/src/app/hooks).
        "WEB_REFRESH_URL": "http://localhost:3000/hooks/catalog-changed",
        "WEB_REFRESH_SECRET": "dev-web-refresh-secret",
    }
    # PORT in the shared file would be ambiguous (four services, one port), so it is ignored there.
    shared.pop("PORT", None)
    shared.pop("GRPC_PORT", None)
    if name in GRPC_PORTS:
        env["GRPC_PORT"] = GRPC_PORTS[name]
    env.update(shared)
    if db and "DATABASE_URL" in shared:
        env["DATABASE_URL"] = with_database(shared["DATABASE_URL"], db)
    env.update(own)
    pass_seed = os.environ.get("PASS_SEED") or env.get("PASS_SEED") or DEV_PASS_SEED
    if name == "waitingroom":
        env["PASS_SEED"] = pass_seed
    if name == "booking" and not env.get("PASS_PUBLIC_KEY"):
        env["PASS_PUBLIC_KEY"] = public_key_from_seed(pass_seed, "PASS_SEED")
    if name == "gateway":
        return {k: v for k, v in env.items() if k in GATEWAY_ENV}
    if name == "waitingroom":
        if not env.get("JWT_PUBLIC_KEY") and env.get("JWT_SEED"):
            env["JWT_PUBLIC_KEY"] = public_key_from_seed(env["JWT_SEED"])
        env.setdefault("REDIS_URL", "redis://localhost:6379/0")
        env.update({k: os.environ[k] for k in ("REDIS_URL", "JWT_PUBLIC_KEY", "BOOKING_URL") if k in os.environ})
        return {k: v for k, v in env.items() if k in WAITINGROOM_ENV}
    if not env.get("JWT_PUBLIC_KEY") and env.get("JWT_SEED"):
        env["JWT_PUBLIC_KEY"] = public_key_from_seed(env["JWT_SEED"])  # derived here, then the seed is dropped
    env = {k: v for k, v in env.items() if all(not k.startswith(pre) or name in ((svc,) if isinstance(svc, str) else svc) for pre, svc in ONLY_FOR.items())}
    env.update({k: v for k, v in os.environ.items() if k in env or k in own or k in shared})

    if not env.get("JWT_PUBLIC_KEY") and env.get("JWT_SEED"):
        env["JWT_PUBLIC_KEY"] = public_key_from_seed(env["JWT_SEED"])
    return env


def main() -> None:
    if len(sys.argv) != 2 or sys.argv[1] not in SERVICES:
        sys.exit(f"usage: run_service.py {{{'|'.join(SERVICES)}}}")
    name = sys.argv[1]
    env = build_env(name)

    required = ("DATABASE_URL", "JWT_SEED" if name == "auth" else "JWT_PUBLIC_KEY")
    if name in ("gateway", "storagecheck"):
        required = ()
    elif name == "waitingroom":
        required = ("JWT_PUBLIC_KEY",)
    missing = [k for k in required if not env.get(k)]
    if missing:
        sys.exit(f"missing {', '.join(missing)}: set it in .env or services/{name}/.env")

    provider = env.get("PAYMENT_PROVIDER", "mock") if name == "payment" else None
    shown = f" (provider={provider})" if provider else ""
    print(f"eventX {name} on :{env['PORT']}{shown}  [config keys: {', '.join(sorted(k for k in env if k.isupper()))}]")

    full = {**os.environ, **env}
    one_off = {"mailcheck": "notification", "storagecheck": "catalog"}
    command = f"./cmd/{name}" if name in one_off else "./cmd/server"
    sys.exit(subprocess.call(["go", "run", command], cwd=ROOT / "services" / one_off.get(name, name), env=full))


if __name__ == "__main__":
    main()
