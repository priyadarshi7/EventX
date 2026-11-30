#!/usr/bin/env python3
"""Load test booking, in isolation, and report what happens.

    python scripts/loadtest.py                 # browse steps, then on-sale rushes
    python scripts/loadtest.py --pool 40       # the same with a bigger database pool
    python scripts/loadtest.py --only onsale --buyers 500 --keep

Needs the compose database running and k6 (see docs/course, "Load testing").

Safety: it builds a SECOND copy of booking on port 18082, with its own database
(eventx_loadtest, dropped afterwards), its own signing key, and a stand-in for catalog.
No Kafka, no payment, no email: nothing it does reaches your real data or anyone's inbox.
It does share the Postgres server and this machine's CPU, so your dev services will be slow
while it runs, and the numbers are for comparing runs, not for predicting production.
"""

import argparse
import gzip
import json
import os
import shutil
import socket
import subprocess
import sys
import threading
import time
import urllib.request
import uuid
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TEST = ROOT / "loadtest"
OUT = TEST / ".out"
DB = "eventx_loadtest"  # the only database this script ever creates or drops
PORT, GRPC_PORT, STUB_PORT = 18082, 19082, 19080
BASE = f"http://127.0.0.1:{PORT}"
ROWS, PER_ROW = 20, 50
EXE = ".exe" if os.name == "nt" else ""


def psql(sql: str, database: str = DB) -> str:
    cmd = ["docker", "compose", "-f", str(ROOT / "deploy" / "docker-compose.yml"), "exec", "-T", "db",
           "psql", "-U", "eventx", "-d", database, "-v", "ON_ERROR_STOP=1", "-qtA", "-F", "|"]
    r = subprocess.run(cmd, input=sql, capture_output=True, text=True, encoding="utf-8")
    if r.returncode != 0:
        raise RuntimeError(f"psql failed: {r.stderr.strip()}")
    return r.stdout.strip()


def fresh_database() -> None:
    psql(f"DROP DATABASE IF EXISTS {DB} WITH (FORCE);", "postgres")
    psql(f"CREATE DATABASE {DB};", "postgres")
    for migration in sorted((ROOT / "services" / "booking" / "migrations").glob("*.up.sql")):
        psql(migration.read_text(encoding="utf-8"))


def require_free(port: int) -> None:
    with socket.socket() as s:
        if s.connect_ex(("127.0.0.1", port)) == 0:
            sys.exit(f"port {port} is in use: is another load test still running?")


def build(directory: Path, package: str, name: str) -> Path:
    target = OUT / (name + EXE)
    subprocess.run(["go", "build", "-o", str(target), package], cwd=directory, check=True)
    return target


def start(binary: Path, args: list[str], env: dict[str, str], log: str) -> subprocess.Popen:
    handle = open(OUT / log, "w", encoding="utf-8")
    return subprocess.Popen([str(binary), *args], env=env, stdout=handle, stderr=subprocess.STDOUT)


def wait_for(check, what: str, process: subprocess.Popen, log: str, seconds: int = 30) -> None:
    deadline = time.time() + seconds
    while time.time() < deadline:
        if process.poll() is not None:
            break
        try:
            if check():
                return
        except OSError:
            pass
        time.sleep(0.3)
    sys.exit(f"{what} did not start. Its log:\n{(OUT / log).read_text(encoding='utf-8')[-2000:]}")


def get(path: str) -> bytes:
    with urllib.request.urlopen(BASE + path, timeout=30) as r:
        return r.read()


def bare_env() -> dict[str, str]:
    """A deliberately bare environment: nothing from your shell can point a test copy at real systems."""
    return {k: v for k, v in os.environ.items() if k.upper() in ("PATH", "SYSTEMROOT", "TEMP", "TMP", "HOME", "USERPROFILE")}


def start_stub(binary: Path, users: int, processes: list[subprocess.Popen]) -> None:
    """The stand-in for catalog. It also makes the throwaway key and the pretend customers' tokens."""
    (OUT / "public.key").unlink(missing_ok=True)
    stub = start(binary, ["-addr", f"127.0.0.1:{STUB_PORT}", "-out", str(OUT), "-users", str(users),
                          "-rows", str(ROWS), "-seats", str(PER_ROW)], dict(os.environ), "stub.log")
    processes.append(stub)
    wait_for(lambda: "ready:" in (OUT / "stub.log").read_text(encoding="utf-8"), "the stand-in", stub, "stub.log")


def start_booking(binary: Path, processes: list[subprocess.Popen], pool: int | None = None, **extra: str) -> None:
    """Booking on its own port and database. Start the stand-in first: booking needs its public key."""
    pool_option = f"&pool_max_conns={pool}" if pool else ""
    env = {**bare_env(),
           "PORT": str(PORT), "GRPC_PORT": str(GRPC_PORT), "INTERNAL_TOKEN": "loadtest-only",
           "DATABASE_URL": f"postgres://eventx:eventx@localhost:5433/{DB}?sslmode=disable{pool_option}",
           "JWT_PUBLIC_KEY": (OUT / "public.key").read_text(encoding="utf-8"),
           "CATALOG_GRPC_ADDR": f"127.0.0.1:{STUB_PORT}",
           "OUTBOX_PUBLISHER": "cdc", "CDC_SLOT": "loadtest_has_no_slot",  # events stay in the table, unpublished
           **extra}
    booking = start(binary, [], env, "booking.log")
    processes.append(booking)
    wait_for(lambda: get("/readyz") is not None, "booking", booking, "booking.log")


def shut_down(processes: list[subprocess.Popen], keep_database: bool = False) -> None:
    for p in reversed(processes):
        p.terminate()
        try:
            p.wait(10)
        except subprocess.TimeoutExpired:
            p.kill()
    for secret in ("tokens.json", "admin.token"):
        (OUT / secret).unlink(missing_ok=True)
    if not keep_database:
        psql(f"DROP DATABASE IF EXISTS {DB} WITH (FORCE);", "postgres")


def process_metrics() -> dict[str, float]:
    wanted = ("process_cpu_seconds_total", "process_resident_memory_bytes")
    values = {}
    for line in get("/metrics").decode().splitlines():
        name, _, value = line.partition(" ")
        if name in wanted:
            values[name] = float(value)
    return values


class DatabaseWatch(threading.Thread):
    """About ten times a second: how many of booking's connections are busy, and how many wait on a lock."""

    SQL = (f"SELECT count(*) FILTER (WHERE state <> 'idle'), count(*) FILTER (WHERE wait_event_type = 'Lock'), count(*) "
           f"FROM pg_stat_activity WHERE datname = '{DB}' AND pid <> pg_backend_pid();")

    # Ten looks, a tenth of a second apart, in one session: starting psql costs more than looking.
    BURST = f"{SQL} SELECT pg_sleep(0.1); " * 10

    def __init__(self):
        super().__init__(daemon=True)
        self.busy = self.locked = self.connections = self.samples = 0
        self.done = threading.Event()

    def run(self):
        while not self.done.is_set():
            try:
                for line in psql(self.BURST, "postgres").splitlines():
                    if line.count("|") != 2:
                        continue  # pg_sleep's empty answer
                    busy, locked, total = (int(x) for x in line.split("|"))
                    self.busy, self.locked, self.connections = max(self.busy, busy), max(self.locked, locked), max(self.connections, total)
                    self.samples += 1
            except (RuntimeError, ValueError):
                self.done.wait(1)


def k6(binary: str, script: str, show: str, extra: dict[str, str], name: str) -> dict:
    summary = OUT / f"{name}.json"
    env = {"BASE": BASE, "SHOW": show, "SUMMARY": str(summary), **extra}
    cmd = [binary, "run", "--quiet", "--no-usage-report", "--log-output", f"file={OUT / (name + '.log')}"]
    for key, value in env.items():
        cmd += ["-e", f"{key}={value}"]
    before, watch, started = process_metrics(), DatabaseWatch(), time.time()
    watch.start()
    subprocess.run([*cmd, str(TEST / "k6" / script)], check=True)
    seconds = time.time() - started
    watch.done.set()
    watch.join()
    after = process_metrics()
    return {
        "metrics": json.loads(summary.read_text(encoding="utf-8")),
        "seconds": seconds,
        "cpu_cores": (after.get("process_cpu_seconds_total", 0) - before.get("process_cpu_seconds_total", 0)) / seconds,
        "memory_mb": after.get("process_resident_memory_bytes", 0) / 1e6,
        "db_busy": watch.busy, "db_locked": watch.locked, "db_connections": watch.connections,
    }


def new_show() -> tuple[str, bytes]:
    """A fresh show with every seat free. The first read creates its seats and returns the map."""
    show = str(uuid.uuid4())
    return show, get(f"/shows/{show}/seats")


def value(metrics: dict, name: str, key: str) -> float:
    m = metrics.get(name, {})
    return m.get("values", m).get(key, 0)


def verify(show: str) -> tuple[bool, str]:
    """The invariant that matters more than any latency: no seat was given to two people."""
    double, held, items, orders = (int(x) for x in psql(f"""
        SELECT
          (SELECT count(*) FROM (SELECT i.seat_id FROM order_items i JOIN orders o ON o.id = i.order_id
             WHERE o.show_id = '{show}' AND o.status IN ('pending','confirmed') GROUP BY i.seat_id HAVING count(*) > 1) d),
          (SELECT count(*) FROM seats WHERE show_id = '{show}' AND status = 'held'),
          (SELECT count(*) FROM order_items i JOIN orders o ON o.id = i.order_id WHERE o.show_id = '{show}' AND o.status = 'pending'),
          (SELECT count(*) FROM orders WHERE show_id = '{show}');""").split("|"))
    ok = double == 0 and held == items and held <= ROWS * PER_ROW
    return ok, f"{orders} orders, {held} seats held, {double} seats sold twice"


def table(headers: list[str], rows: list[list[str]]) -> str:
    lines = ["| " + " | ".join(headers) + " |", "|" + "---|" * len(headers)]
    lines += ["| " + " | ".join(r) + " |" for r in rows]
    return "\n".join(lines)


def ms(v: float) -> str:
    return f"{v / 1000:.1f} s" if v >= 1000 else f"{v:.0f} ms"


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--only", choices=["browse", "onsale"])
    parser.add_argument("--rates", default="50,200,500,1000,2000", help="browse: seat map requests per second")
    parser.add_argument("--buyers", default="100,300,600", help="on-sale: people arriving at once (k6 needs memory for each)")
    parser.add_argument("--arrive", type=float, default=1, help="on-sale: seconds over which the buyers arrive")
    parser.add_argument("--duration", default="15s", help="length of each browse step")
    parser.add_argument("--pool", type=int, help="booking's database pool size (default: the driver's, one per CPU)")
    parser.add_argument("--keep", action="store_true", help=f"keep the {DB} database to look around in")
    parser.add_argument("--name", default="report", help="report file name inside loadtest/.out")
    args = parser.parse_args()

    k6_path = os.environ.get("K6") or shutil.which("k6")
    if not k6_path:
        sys.exit("k6 not found. Install it (go install go.k6.io/k6/v2@v2.4.0) and put it on PATH, or set K6 to its full path.")
    buyers = [int(x) for x in args.buyers.split(",")]
    for port in (PORT, GRPC_PORT, STUB_PORT):
        require_free(port)

    OUT.mkdir(exist_ok=True)
    print("building booking and the stand-in...", flush=True)
    booking_bin = build(ROOT / "services" / "booking", "./cmd/server", "booking")
    stub_bin = build(TEST, "./stub", "stub")
    print(f"creating the {DB} database...", flush=True)
    fresh_database()

    processes = []
    report = ["# Load test report", ""]
    failed = False
    try:
        start_stub(stub_bin, max(buyers), processes)
        start_booking(booking_bin, processes, args.pool)

        pool_label = str(args.pool) if args.pool else f"default ({max(4, os.cpu_count() or 4)})"
        report.append(f"Hall of {ROWS * PER_ROW} seats. Database pool: {pool_label}. CPUs on this machine: {os.cpu_count()}.")

        if args.only != "onsale":
            show, body = new_show()
            report += ["", f"## Browsing the seat map ({len(body) / 1000:.0f} KB per response, "
                           f"{len(gzip.compress(body)) / 1000:.0f} KB if it were compressed)", ""]
            rows = []
            for rate in (int(x) for x in args.rates.split(",")):
                print(f"browse: {rate} requests/second for {args.duration}", flush=True)
                r = k6(k6_path, "browse.js", show, {"RATE": str(rate), "DURATION": args.duration}, f"{args.name}-browse-{rate}")
                m = r["metrics"]
                rows.append([f"{rate}/s", f"{value(m, 'http_reqs', 'rate'):.0f}/s", ms(value(m, "http_req_duration", "med")),
                             ms(value(m, "http_req_duration", "p(95)")), ms(value(m, "http_req_duration", "p(99)")),
                             f"{value(m, 'http_req_failed', 'rate') * 100:.1f}%", f"{value(m, 'dropped_iterations', 'count'):.0f}",
                             f"{r['cpu_cores']:.1f}", str(r["db_busy"])])
            report.append(table(["Asked", "Served", "Median", "p95", "p99", "Failed", "Never sent", "Booking CPU cores", "Busy DB conns (peak)"], rows))

        if args.only != "browse":
            report += ["", f"## On-sale rush: everyone arrives within {args.arrive:g} s, wanting two seats", ""]
            rows = []
            for n in buyers:
                show, _ = new_show()
                print(f"on-sale: {n} buyers", flush=True)
                r = k6(k6_path, "onsale.js", show, {"BUYERS": str(n), "ARRIVE": str(args.arrive)}, f"{args.name}-onsale-{n}")
                m = r["metrics"]
                ok, summary = verify(show)
                failed |= not ok
                count = lambda key: f"{value(m, key, 'count'):.0f}"
                rows.append([str(n), count("buyers_held_seats"), count("buyers_found_sold_out"), count("buyers_gave_up"),
                             count("hold_conflicts"), count("requests_not_connected"), count("requests_failed"), ms(value(m, "map_ms", "p(95)")), ms(value(m, "hold_ms", "p(95)")),
                             ms(value(m, "journey_ms", "p(95)")), f"{r['db_busy']} / {r['db_locked']}", ("ok: " if ok else "BROKEN: ") + summary])
            report.append(table(["Buyers", "Got seats", "Sold out", "Gave up", "Conflicts", "Not connected", "Server errors", "Map p95", "Hold p95",
                                 "Time to seats p95", "DB busy / on a lock (peak)", "No double selling"], rows))
    finally:
        shut_down(processes, args.keep)

    text = "\n".join(report) + "\n"
    (OUT / f"{args.name}.md").write_text(text, encoding="utf-8")
    print("\n" + text)
    print(f"saved to {OUT / (args.name + '.md')}")
    if failed:
        sys.exit("a seat was sold twice or the books do not add up: see the report")


if __name__ == "__main__":
    main()
