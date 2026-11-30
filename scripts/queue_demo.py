#!/usr/bin/env python3
"""Watch the waiting room work: twelve pretend buyers, one sale, about 25 seconds.

    python scripts/queue_demo.py

Needs the compose Redis. Safe to run: it starts its own copy of the service on port 18085 with a
throwaway signing key, keeps its data in Redis database 15, and removes it afterwards. A
stand-in answers for booking, so nothing else needs to run (gate_demo.py uses the real one).
"""

import base64
import datetime as dt
import http.server
import json
import os
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request
import uuid
from pathlib import Path

from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

ROOT = Path(__file__).resolve().parent.parent
BASE = "http://127.0.0.1:18085"
EARLY, LATE = 8, 4
SALE_IN, PER_MINUTE = 6, 60  # seconds until the sale; one buyer a second after it

key = Ed25519PrivateKey.generate()


def b64(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def token(role: str) -> str:
    claims = {"sub": str(uuid.uuid4()), "role": role, "exp": int(time.time()) + 600}
    head = b64(json.dumps({"alg": "EdDSA", "typ": "JWT"}).encode()) + "." + b64(json.dumps(claims).encode())
    return head + "." + b64(key.sign(head.encode()))


def call(method: str, path: str, bearer: str, body: dict | None = None) -> dict:
    req = urllib.request.Request(BASE + path, method=method, data=json.dumps(body).encode() if body else None,
                                 headers={"Authorization": "Bearer " + bearer})
    with urllib.request.urlopen(req, timeout=5) as r:
        raw = r.read()
    return json.loads(raw) if raw else {}


def cell(place: dict | None) -> str:
    if place is None:
        return "-"  # not here yet (plain ASCII: Windows consoles differ)
    return {"lobby": "wait", "queued": f"#{place.get('position')}", "admitted": "IN"}.get(place["state"], place["state"])


class StandInBooking(http.server.BaseHTTPRequestHandler):
    """Accepts "this event is now gated" and "open again", as booking would."""

    def do_PUT(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        self.send_response(204)
        self.end_headers()

    do_DELETE = do_PUT

    def log_message(self, *_):
        pass


def main() -> None:
    booking = http.server.ThreadingHTTPServer(("127.0.0.1", 0), StandInBooking)
    threading.Thread(target=booking.serve_forever, daemon=True).start()
    public = key.public_key().public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw)
    with tempfile.TemporaryDirectory() as tmp:
        binary = Path(tmp) / ("waitingroom.exe" if os.name == "nt" else "waitingroom")
        print("building the service...", flush=True)
        subprocess.run(["go", "build", "-o", str(binary), "./cmd/server"], cwd=ROOT / "services" / "waitingroom", check=True)
        env = {**os.environ, "PORT": "18085", "REDIS_URL": "redis://localhost:6379/15", "JWT_PUBLIC_KEY": base64.b64encode(public).decode(),
               "PASS_SEED": base64.b64encode(os.urandom(32)).decode(), "BOOKING_URL": f"http://127.0.0.1:{booking.server_port}"}
        service = subprocess.Popen([str(binary)], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        event, admin = str(uuid.uuid4()), token("admin")
        try:
            for _ in range(50):
                try:
                    urllib.request.urlopen(BASE + "/readyz", timeout=1)
                    break
                except OSError:
                    if service.poll() is not None:
                        sys.exit("the service stopped: is Redis running, and port 18085 free?")
                    time.sleep(0.2)
            else:
                sys.exit("the service did not become ready: is Redis running?")

            sale = dt.datetime.now(dt.timezone.utc) + dt.timedelta(seconds=SALE_IN)
            call("PUT", f"/admin/queues/{event}", admin, {"sale_starts_at": sale.isoformat(), "admit_per_minute": PER_MINUTE})
            buyers = [token("user") for _ in range(EARLY + LATE)]
            joined = set()
            for i in range(EARLY):  # B1 arrives first, B8 last
                call("POST", f"/queues/{event}/join", buyers[i])
                joined.add(i)

            print(f"\nB1-B{EARLY} enter the waiting room in that order. B{EARLY + 1}-B{EARLY + LATE} arrive after the sale starts.")
            print(f"The sale starts at T+0 and lets in {PER_MINUTE} buyers a minute.\n")
            print("time  " + "".join(f"{'B' + str(i + 1):>6}" for i in range(len(buyers))))
            start = sale.timestamp()
            while time.time() < start + 30:
                if time.time() > start + 0.5 and len(joined) < len(buyers):
                    for i in range(EARLY, len(buyers)):
                        call("POST", f"/queues/{event}/join", buyers[i])
                        joined.add(i)
                places = [call("GET", f"/queues/{event}/me", b) if i in joined else None for i, b in enumerate(buyers)]
                print(f"{time.time() - start:>+4.0f}s " + "".join(f"{cell(p):>6}" for p in places), flush=True)
                if len(joined) == len(buyers) and all(p["state"] == "admitted" for p in places):
                    break
                time.sleep(1)
            summary = call("GET", f"/admin/queues/{event}", admin)
            print(f"\nwaiting: {summary['waiting']}, choosing seats: {summary['admitted']}")
        finally:
            try:
                call("DELETE", f"/admin/queues/{event}", admin)
            except OSError:
                pass
            service.terminate()
            try:
                service.wait(10)
            except subprocess.TimeoutExpired:
                service.kill()
                service.wait()


if __name__ == "__main__":
    main()
