#!/usr/bin/env python3
"""The waiting room and booking working together: who gets in, who is refused, and what happens
when the queue breaks. About half a minute.

    python scripts/gate_demo.py

Needs the compose database and Redis. Safe to run: it starts its own copies of booking (port
18082) and the waiting room (18085) with throwaway keys, its own database (eventx_gatedemo,
dropped afterwards) and Redis database 15. No payment, no email. It exits non-zero if any step
does not behave as printed.
"""

import base64
import datetime as dt
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request
import uuid

from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

from loadtest import OUT, ROOT, build, psql, require_free, start, wait_for

DB = "eventx_gatedemo"  # the only database this script ever creates or drops
BOOKING, QUEUE = "http://127.0.0.1:18082", "http://127.0.0.1:18085"
failures = 0


def raw_public(key: Ed25519PrivateKey) -> str:
    return base64.b64encode(key.public_key().public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw)).decode()


login_key = Ed25519PrivateKey.generate()  # plays the auth service


def b64(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def login(role: str = "user") -> str:
    claims = {"sub": str(uuid.uuid4()), "role": role, "exp": int(time.time()) + 600}
    head = b64(json.dumps({"alg": "EdDSA", "typ": "JWT"}).encode()) + "." + b64(json.dumps(claims).encode())
    return head + "." + b64(login_key.sign(head.encode()))


def call(method: str, url: str, token: str = "", body: dict | None = None, admission: str = "") -> tuple[int, dict]:
    headers = {"Idempotency-Key": str(uuid.uuid4())}
    if token:
        headers["Authorization"] = "Bearer " + token
    if admission:
        headers["X-Admission-Pass"] = admission
    req = urllib.request.Request(url, method=method, headers=headers, data=json.dumps(body).encode() if body else None)
    try:
        with urllib.request.urlopen(req, timeout=5) as r:
            status, raw = r.status, r.read()
    except urllib.error.HTTPError as e:
        status, raw = e.code, e.read()
    except OSError:
        return 0, {}  # nobody answered
    return status, json.loads(raw) if raw else {}


def step(what: str, want: int, got: tuple[int, dict]) -> dict:
    global failures
    status, body = got
    code = body.get("error", {}).get("code", "")
    ok = status == want
    failures += not ok
    shown = "no answer" if status == 0 else f"{status} {code}".strip()
    print(f"  {'ok  ' if ok else 'FAIL'} {what:<58} {shown}" + ("" if ok else f"   (expected {want})"), flush=True)
    return body


def main() -> None:
    for port in (18082, 18085, 19082):
        require_free(port)
    OUT.mkdir(exist_ok=True)
    print("building booking and the waiting room...", flush=True)
    booking_bin = build(ROOT / "services" / "booking", "./cmd/server", "booking")
    queue_bin = build(ROOT / "services" / "waitingroom", "./cmd/server", "waitingroom")

    print(f"creating the {DB} database...", flush=True)
    psql(f"DROP DATABASE IF EXISTS {DB} WITH (FORCE);", "postgres")
    psql(f"CREATE DATABASE {DB};", "postgres")
    for migration in sorted((ROOT / "services" / "booking" / "migrations").glob("*.up.sql")):
        psql(migration.read_text(encoding="utf-8"), DB)
    show, event = str(uuid.uuid4()), str(uuid.uuid4())
    psql(f"""INSERT INTO shows (id, event_id, venue, starts_at) VALUES ('{show}', '{event}', 'Demo Hall', now() + interval '1 day');
             INSERT INTO seats (show_id, label, price_paise) SELECT '{show}', 'A' || g, 25000 FROM generate_series(1, 12) g;""", DB)
    seats = psql(f"SELECT id FROM seats WHERE show_id = '{show}' ORDER BY label;", DB).split()

    pass_key = Ed25519PrivateKey.generate()
    seed = base64.b64encode(pass_key.private_bytes(serialization.Encoding.Raw, serialization.PrivateFormat.Raw, serialization.NoEncryption())).decode()
    # Deliberately bare environments: nothing from your shell can point these copies at real systems.
    bare = {k: v for k, v in os.environ.items() if k.upper() in ("PATH", "SYSTEMROOT", "TEMP", "TMP", "HOME", "USERPROFILE")}
    booking_env = {**bare, "PORT": "18082", "GRPC_PORT": "19082", "INTERNAL_TOKEN": "demo-only",
                   "DATABASE_URL": f"postgres://eventx:eventx@localhost:5433/{DB}?sslmode=disable",
                   "JWT_PUBLIC_KEY": raw_public(login_key), "PASS_PUBLIC_KEY": raw_public(pass_key),
                   "CATALOG_GRPC_ADDR": "127.0.0.1:1",  # never called: the show is already there
                   "OUTBOX_PUBLISHER": "cdc", "CDC_SLOT": "gatedemo_has_no_slot"}
    queue_env = {**bare, "PORT": "18085", "REDIS_URL": "redis://localhost:6379/15",
                 "JWT_PUBLIC_KEY": raw_public(login_key), "PASS_SEED": seed, "BOOKING_URL": BOOKING}

    running: list[subprocess.Popen] = []

    def launch(binary, env, base, name) -> subprocess.Popen:
        process = start(binary, [], env, f"gatedemo-{name}.log")
        running.append(process)
        wait_for(lambda: urllib.request.urlopen(base + "/readyz", timeout=1).status == 200, name, process, f"gatedemo-{name}.log")
        return process

    def hold(buyer: str, admission: str, *which: int) -> tuple[int, dict]:
        return call("POST", f"{BOOKING}/orders", buyer, {"show_id": show, "seat_ids": [seats[i] for i in which]}, admission)

    seat_map = f"{BOOKING}/shows/{show}/seats"
    place = f"{QUEUE}/queues/{event}"
    admin, queued = login("admin"), False
    try:
        launch(booking_bin, booking_env, BOOKING, "booking")
        queue = launch(queue_bin, queue_env, QUEUE, "queue")

        print("\nBefore any queue")
        step("a stranger looks at the seat map", 200, call("GET", seat_map))

        print("\nAn admin switches the queue on (4 tickets each, 12 buyers a minute)")
        sale = dt.datetime.now(dt.timezone.utc) + dt.timedelta(seconds=2)
        step("PUT the queue; the waiting room tells booking", 200, call("PUT", f"{QUEUE}/admin/queues/{event}", admin,
             {"sale_starts_at": sale.isoformat(), "admit_per_minute": 12, "window_seconds": 120, "max_tickets": 4}))
        queued = True
        buyers = [login(), login()]
        step("a stranger looks at the seat map", 401, call("GET", seat_map))
        step("a signed-in buyer without a pass looks", 403, call("GET", seat_map, buyers[0]))
        step("...and tries to hold a seat", 403, hold(buyers[0], "", 0))

        print("\nTwo buyers join, and the first is let in")
        for b in buyers:
            step("join the queue", 200, call("POST", place + "/join", b))
        deadline, first = time.time() + 20, None
        while first is None and time.time() < deadline:
            time.sleep(0.5)
            for i, b in enumerate(buyers):
                _, answer = call("GET", place + "/me", b)
                if answer.get("state") == "admitted":
                    first, admission = i, answer["pass"]
                    break
        if first is None:
            sys.exit("nobody was admitted in 20 seconds")
        asha, ben = buyers[first], buyers[1 - first]
        print("  (call the admitted one Asha, the other Ben)")
        step("Asha looks at the seat map with her pass", 200, call("GET", seat_map, asha, admission=admission))
        step("Ben borrows Asha's pass", 403, call("GET", seat_map, ben, admission=admission))
        step("Asha holds 2 seats", 201, hold(asha, admission, 0, 1))
        step("Asha asks for 3 more (5 in total)", 409, hold(asha, admission, 2, 3, 4))

        print("\nThe queue breaks (the waiting room is killed)")
        queue.kill()
        queue.wait()
        step("Asha still sees the seats", 200, call("GET", seat_map, asha, admission=admission))
        step("Asha holds 2 more", 201, hold(asha, admission, 2, 3))
        step("Ben asks for his place", 0, call("GET", place + "/me", ben))
        step("Ben tries the seats anyway", 403, call("GET", seat_map, ben))
        step("Ben tries to hold a seat", 403, hold(ben, "", 5))

        print("\nThe waiting room returns, and the admin switches the queue off")
        launch(queue_bin, queue_env, QUEUE, "queue")
        step("DELETE the queue", 204, call("DELETE", f"{QUEUE}/admin/queues/{event}", admin))
        queued = False
        step("Ben holds a seat with no pass", 201, hold(ben, "", 5))
        step("a stranger looks at the seat map", 200, call("GET", seat_map))
    finally:
        if queued:  # tidy Redis even if a step failed half way
            if all(p.poll() is not None for p in running[1:]):
                launch(queue_bin, queue_env, QUEUE, "queue")
            call("DELETE", f"{QUEUE}/admin/queues/{event}", admin)
        for p in reversed(running):
            p.terminate()
            try:
                p.wait(10)
            except subprocess.TimeoutExpired:
                p.kill()
        psql(f"DROP DATABASE IF EXISTS {DB} WITH (FORCE);", "postgres")

    if failures:
        sys.exit(f"\n{failures} step(s) did not behave as expected; logs are in {OUT}")
    print("\nevery step behaved as expected")


if __name__ == "__main__":
    main()
