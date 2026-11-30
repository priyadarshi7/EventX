#!/usr/bin/env python3
"""The on-sale rush again, with and without the waiting room, and what the line itself costs.

    python scripts/loadtest_queue.py                         # both parts, 3 rounds each setup
    python scripts/loadtest_queue.py --only compare --repeat 1 --buyers 100 --rates 1200
    python scripts/loadtest_queue.py --only poll

Needs the compose database, Redis and k6, like scripts/loadtest.py (see docs/course).

Safety: the same private copy of booking as loadtest.py (port 18082, database eventx_loadtest,
dropped afterwards, throwaway keys, stand-in catalog), plus a private waiting room on port 18085
using Redis database 15 (of --redis). No Kafka, no payment, no email. It switches its own queues off before
it stops.
"""

import argparse
import base64
import datetime as dt
import json
import os
import shutil
import socket
import statistics
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor

from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

from loadtest import (BASE, GRPC_PORT, OUT, PORT, ROOT, ROWS, PER_ROW, STUB_PORT, TEST, bare_env, build, fresh_database,
                      k6, ms, new_show, psql, require_free, shut_down, start, start_booking, start_stub, table, value,
                      verify, wait_for)

QUEUE_PORT = 18085
QUEUE = f"http://127.0.0.1:{QUEUE_PORT}"
REDIS = {"host": "localhost", "port": 6379, "db": 15}  # database 15 is for throwaway runs; --redis changes the server
WINDOW_SECONDS = 240  # BookMyShow's four minutes to choose
# A buyer far back is told "30 seconds" and adds a random bit (web/src/lib/queue.ts): 33.5 s on average.
FAR_POLL_SECONDS = 33.5


def redis_command(*parts: str):
    """One command, spoken directly: this works whichever Redis answers on localhost."""
    host, port, db = REDIS["host"], REDIS["port"], REDIS["db"]
    # Generous: on a machine short of memory, Redis can stall for seconds.
    with socket.create_connection((host, port), timeout=30) as s:
        reader = s.makefile("rb")

        def send(args):
            s.sendall(b"".join([b"*%d\r\n" % len(args)] + [b"$%d\r\n%s\r\n" % (len(a.encode()), a.encode()) for a in args]))

        def reply():
            line = reader.readline().rstrip(b"\r\n")
            kind, rest = line[:1], line[1:]
            if kind == b"-":
                raise RuntimeError("redis: " + rest.decode())
            if kind in (b"+", b":"):
                return rest.decode()
            if kind == b"$":
                return None if int(rest) < 0 else reader.read(int(rest) + 2)[:-2].decode()
            return [reply() for _ in range(int(rest))]

        send(["SELECT", str(db)])
        reply()
        send(list(parts))
        return reply()


def clock_offset() -> float:
    """Redis's clock minus ours, in seconds. Redis decides when a sale starts and when a buyer is
    let in, and may run in a virtual machine whose clock has drifted."""
    samples = []
    for _ in range(5):
        before = time.time()
        seconds, micros = redis_command("TIME")
        after = time.time()
        samples.append((after - before, int(seconds) + int(micros) / 1e6 - (before + after) / 2))
    return min(samples)[1]  # the quickest round trip is the most accurate


def redis_cpu_seconds() -> float:
    fields = dict(line.split(":", 1) for line in redis_command("INFO", "cpu").splitlines() if ":" in line)
    return float(fields["used_cpu_user"]) + float(fields["used_cpu_sys"])


def scrape(base: str) -> dict[str, float]:
    """Totals from a service's /metrics: CPU seconds, requests handled, buyers refused at the gate."""
    with urllib.request.urlopen(base + "/metrics", timeout=10) as r:
        text = r.read().decode()
    totals = {"cpu": 0.0, "requests": 0.0, "refused": 0.0}
    for line in text.splitlines():
        if line.startswith("#"):
            continue
        name, _, number = line.rpartition(" ")
        if name == "process_cpu_seconds_total":
            totals["cpu"] = float(number)
        elif name.startswith("eventx_http_requests_total{") and 'route="/metrics"' not in name and 'route="/readyz"' not in name:
            totals["requests"] += float(number)
        elif name.startswith("eventx_booking_gate_refusals_total{"):
            totals["refused"] += float(number)
    return totals


class Sampler(threading.Thread):
    """Reads booking's counters twice a second, to find its busiest second. An average over a run
    that includes waiting would hide the very peak the queue is meant to remove."""

    def __init__(self):
        super().__init__(daemon=True)
        self.samples: list[tuple[float, dict[str, float]]] = []
        self.done = threading.Event()

    def look(self):
        try:
            self.samples.append((time.time(), scrape(BASE)))
        except OSError:
            pass  # a busy moment: the next look covers it

    def run(self):
        while not self.done.is_set():
            self.look()
            self.done.wait(0.5)

    def __enter__(self):
        self.look()
        self.start()
        return self

    def __exit__(self, *_):
        self.done.set()
        self.join()
        self.look()

    def peak(self, key: str) -> float:
        """The fastest growth over any stretch of at least one second."""
        best, j = 0.0, 0
        for t, totals in self.samples:
            while j < len(self.samples) and self.samples[j][0] - t < 1:
                j += 1
            if j == len(self.samples):
                break
            later, after = self.samples[j]
            best = max(best, (after[key] - totals[key]) / (later - t))
        return best

    def total(self, key: str) -> float:
        return self.samples[-1][1][key] - self.samples[0][1][key]


class Queues:
    """The waiting room's admin API, remembering what it switched on so all of it gets switched off."""

    def __init__(self, token: str):
        self.token, self.on = token, set()

    def call(self, method: str, event: str, body: dict | None = None) -> None:
        req = urllib.request.Request(f"{QUEUE}/admin/queues/{event}", method=method,
                                     headers={"Authorization": "Bearer " + self.token},
                                     data=json.dumps(body).encode() if body else None)
        try:
            with urllib.request.urlopen(req, timeout=10):
                pass
        except urllib.error.HTTPError as e:
            raise RuntimeError(f"{method} queue: {e.code} {e.read().decode()}") from None

    def switch_on(self, event: str, sale_at: float, per_minute: int) -> None:
        self.on.add(event)
        starts = dt.datetime.fromtimestamp(sale_at, dt.timezone.utc).isoformat()
        self.call("PUT", event, {"sale_starts_at": starts, "admit_per_minute": per_minute,
                                 "window_seconds": WINDOW_SECONDS, "max_tickets": 4})

    def switch_off(self, event: str) -> None:
        self.call("DELETE", event)
        self.on.discard(event)


def event_of(show: str) -> str:
    return psql(f"SELECT event_id FROM shows WHERE id = '{show}';")


def seat_map_status(show: str) -> int:
    try:
        with urllib.request.urlopen(f"{BASE}/shows/{show}/seats", timeout=10) as r:
            return r.status
    except urllib.error.HTTPError as e:
        return e.code


def rush(k6_path: str, queues: Queues, buyers: int, per_minute: int | None, look: float, lead: float, name: str) -> dict:
    """One on-sale rush for a fresh 1000-seat show. per_minute None means no queue."""
    show, body = new_show()
    env = {"BUYERS": str(buyers), "ARRIVE": "1", "LOOK": str(look)}
    event, script = None, "onsale.js"
    if per_minute:
        event, script = event_of(show), "queued.js"
        offset = clock_offset()
        sale_at = time.time() + lead  # everyone is in the waiting room before this
        queues.switch_on(event, sale_at + offset, per_minute)
        time.sleep(2.5)  # booking remembers "no gate" for up to two seconds
        if (status := seat_map_status(show)) != 401:
            raise RuntimeError(f"the queue is not being enforced: a stranger's seat map answered {status}")
        env.update({"QUEUE": QUEUE, "EVENT": event, "SALE_AT": str(int(sale_at * 1000)),
                    "WINDOW_MS": str(WINDOW_SECONDS * 1000), "CLOCK_OFFSET_MS": str(int(offset * 1000))})

    room_before = scrape(QUEUE)
    with Sampler() as booking:
        r = k6(k6_path, script, show, env, name)
    room_after = scrape(QUEUE)
    if event:
        queues.switch_off(event)

    m = r["metrics"]
    count = lambda key: value(m, key, "count")
    ok, summary = verify(show)
    held, conflicts = count("buyers_held_seats"), count("hold_conflicts")
    accounted = held + count("buyers_found_sold_out") + count("buyers_gave_up") + count("lost_their_place")
    result = {
        "held": held, "sold_out": count("buyers_found_sold_out"), "gave_up": count("buyers_gave_up"),
        "conflicts": conflicts, "wasted": 100 * conflicts / max(1, conflicts + held),
        "server_errors": count("requests_failed"), "not_connected": count("requests_not_connected"),
        "map_reads": count("map_reads"), "map_mb": count("map_reads") * len(body) / 1e6,
        "peak_rps": booking.peak("requests"), "peak_cores": booking.peak("cpu"), "cpu_seconds": booking.total("cpu"),
        "refused": booking.total("refused"), "db_busy": r["db_busy"], "db_locked": r["db_locked"],
        "hold_p95": value(m, "hold_ms", "p(95)"), "choosing": value(m, "choosing_ms", "avg"),
        "seats_med": value(m, "journey_ms", "med"), "seats_p95": value(m, "journey_ms", "p(95)"),
        "sold_out_med": value(m, "sold_out_after_ms", "med"),
        "ok": ok and accounted == buyers, "check": summary + f", {accounted:.0f} of {buyers} buyers accounted for",
    }
    if per_minute:
        first, last = value(m, "admitted_after_ms", "min"), value(m, "admitted_after_ms", "max")
        admitted = count("buyers_admitted")
        result.update({
            "admitted": admitted, "lost": count("lost_their_place"), "late": count("joined_after_start"),
            "measured_rate": 60_000 * (admitted - 1) / max(1, last - first),
            "last_admitted": last, "noticed_med": value(m, "noticed_after_ms", "med"),
            "noticed_p95": value(m, "noticed_after_ms", "p(95)"), "asks": count("queue_requests"),
            "ask_p95": value(m, "queue_ms", "p(95)"), "room_cpu_seconds": room_after["cpu"] - room_before["cpu"],
        })
    return result


def spread(runs: list[dict], key: str, show=lambda v: f"{v:.0f}") -> str:
    """The middle value, and the range when the rounds disagree."""
    values = [r[key] for r in runs]
    middle = show(statistics.median(values))
    low, high = show(min(values)), show(max(values))
    return middle if low == high else f"{middle} ({low} to {high})"


def compare(k6_path: str, queues: Queues, args) -> tuple[list[str], dict, bool]:
    rates = [int(x) for x in args.rates.split(",")]
    setups = [("No queue, instant click", None, 0.0), (f"No queue, up to {args.look:g} s to click", None, args.look)]
    setups += [(f"Queue, {rate}/min", rate, args.look) for rate in rates]
    results: dict[str, list[dict]] = {label: [] for label, _, _ in setups}
    # Round by round rather than setup by setup, so a slow spell on this machine is shared out.
    for round_ in range(1, args.repeat + 1):
        for i, (label, rate, look) in enumerate(setups):
            print(f"round {round_}/{args.repeat}: {label}", flush=True)
            got = rush(k6_path, queues, args.buyers, rate, look, args.lead, f"{args.name}-{i}-run{round_}")
            results[label].append(got)
            print(f"    seats {got['held']:.0f}, sold out {got['sold_out']:.0f}, conflicts {got['conflicts']:.0f}, "
                  f"errors {got['server_errors']:.0f}+{got['not_connected']:.0f}; {got['check']}", flush=True)

    failed = any(not r["ok"] for runs in results.values() for r in runs)
    percent = lambda v: f"{v:.0f}%"
    one = lambda v: f"{v:.1f}"
    report = ["", f"## {args.buyers} buyers, {ROWS * PER_ROW} seats, two seats each ({args.repeat} rounds: middle value, then range)",
              "", "### What buyers got", ""]
    report.append(table(
        ["Setup", "Got seats", "Sold out", "Gave up", "Refused holds (409)", "Holds that sold nothing",
         "Sale start to seats, middle buyer", "Sale start to seats, p95", "No double selling"],
        [[label, spread(runs, "held"), spread(runs, "sold_out"), spread(runs, "gave_up"), spread(runs, "conflicts"),
          spread(runs, "wasted", percent), spread(runs, "seats_med", ms), spread(runs, "seats_p95", ms),
          "ok" if all(r["ok"] for r in runs) else "BROKEN"] for label, runs in results.items()]))
    report += ["", "### What it cost booking", ""]
    report.append(table(
        ["Setup", "Seat map reads", "Seat map data (MB)", "Busiest second (requests)", "Busiest second (CPU cores)",
         "CPU seconds, whole rush", "DB busy peak", "DB waiting on a lock peak", "Hold p95", "Server errors", "Not connected"],
        [[label, spread(runs, "map_reads"), spread(runs, "map_mb"), spread(runs, "peak_rps"), spread(runs, "peak_cores", one),
          spread(runs, "cpu_seconds", one), spread(runs, "db_busy"), spread(runs, "db_locked"), spread(runs, "hold_p95", ms),
          spread(runs, "server_errors"), spread(runs, "not_connected")] for label, runs in results.items()]))
    report += ["", "### The queue itself", ""]
    report.append(table(
        ["Setup", "Let in", "Rate measured (per minute)", "Last buyer let in after", "Found out, middle", "Found out, p95",
         "Average time choosing", "Told sold out after, middle", "Asks to the waiting room", "Ask p95",
         "Waiting room CPU seconds", "Refused at the gate", "Lost places", "Joined late"],
        [[label, spread(runs, "admitted"), spread(runs, "measured_rate"), spread(runs, "last_admitted", ms),
          spread(runs, "noticed_med", ms), spread(runs, "noticed_p95", ms), spread(runs, "choosing", ms),
          spread(runs, "sold_out_med", lambda v: ms(v) if v else "nobody"), spread(runs, "asks"), spread(runs, "ask_p95", ms),
          spread(runs, "room_cpu_seconds", one), spread(runs, "refused"), spread(runs, "lost"), spread(runs, "late")]
         for label, runs in results.items() if "admitted" in runs[0]]))
    return report, results, failed


def poll(k6_path: str, queues: Queues, args) -> list[str]:
    """How many "where am I?" questions one copy of the waiting room answers."""
    show, _ = new_show()
    event = event_of(show)
    queues.switch_on(event, time.time() + clock_offset() - 1, 1)  # the sale has started; next to nobody gets in
    tokens = json.loads((OUT / "tokens.json").read_text(encoding="utf-8"))[:args.poll_users]
    print(f"poll: {len(tokens)} buyers join the line", flush=True)

    def join(token: str) -> None:
        req = urllib.request.Request(f"{QUEUE}/queues/{event}/join", method="POST", headers={"Authorization": "Bearer " + token})
        with urllib.request.urlopen(req, timeout=30):
            pass

    with ThreadPoolExecutor(8) as pool:
        list(pool.map(join, tokens))

    rows = []
    for rate in (int(x) for x in args.poll_rates.split(",")):
        print(f"poll: {rate} questions/second for {args.duration}", flush=True)
        room, redis, started = scrape(QUEUE), redis_cpu_seconds(), time.time()
        r = k6(k6_path, "poll.js", show, {"QUEUE": QUEUE, "EVENT": event, "JOINED": str(len(tokens)), "RATE": str(rate),
                                          "DURATION": args.duration}, f"{args.name}-poll-{rate}")
        seconds = time.time() - started
        m = r["metrics"]
        served = value(m, "http_reqs", "rate")
        rows.append([f"{rate}/s", f"{served:.0f}/s", ms(value(m, "http_req_duration", "med")), ms(value(m, "http_req_duration", "p(95)")),
                     ms(value(m, "http_req_duration", "p(99)")), f"{value(m, 'http_req_failed', 'rate') * 100:.1f}%",
                     f"{value(m, 'dropped_iterations', 'count'):.0f}", f"{(scrape(QUEUE)['cpu'] - room['cpu']) / seconds:.1f}",
                     f"{(redis_cpu_seconds() - redis) / seconds:.2f}", f"{served * FAR_POLL_SECONDS:,.0f}"])
    queues.switch_off(event)
    return ["", f"## Asking for your place ({len(tokens)} buyers in the line)", "",
            table(["Asked", "Served", "Median", "p95", "p99", "Failed", "Never sent", "Waiting room CPU cores", "Redis CPU cores",
                   f"Waiting buyers that is, at one ask per {FAR_POLL_SECONDS:g} s"], rows)]


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--only", choices=["compare", "poll"])
    parser.add_argument("--buyers", type=int, default=600, help="people in the rush (k6 needs memory for each)")
    parser.add_argument("--rates", default="600,1200,3000", help="admissions per minute to try")
    parser.add_argument("--look", type=float, default=5, help="seconds a buyer may take between seeing the map and clicking")
    parser.add_argument("--repeat", type=int, default=3, help="rounds of every setup")
    parser.add_argument("--lead", type=float, default=20, help="seconds the waiting room fills before the sale starts")
    parser.add_argument("--poll-rates", default="500,1000,2000,4000", help="place questions per second")
    parser.add_argument("--poll-users", type=int, default=2000, help="buyers standing in the line for the poll test")
    parser.add_argument("--duration", default="15s", help="length of each poll step")
    parser.add_argument("--redis", default="localhost:6379", help="Redis server as host:port; database 15 is used")
    parser.add_argument("--name", default="queue", help="report file name inside loadtest/.out")
    args = parser.parse_args()

    k6_path = os.environ.get("K6") or shutil.which("k6")
    if not k6_path:
        sys.exit("k6 not found. Install it (go install go.k6.io/k6/v2@v2.4.0) and put it on PATH, or set K6 to its full path.")
    for port in (PORT, GRPC_PORT, STUB_PORT, QUEUE_PORT):
        require_free(port)
    host, _, number = args.redis.rpartition(":")
    REDIS["host"], REDIS["port"] = host, int(number)
    try:
        redis_command("PING")
    except OSError as e:
        sys.exit(f"Redis is not answering on {args.redis} ({e}). Start it: docker compose -f deploy/docker-compose.yml up -d redis")

    OUT.mkdir(exist_ok=True)
    print("building booking, the waiting room and the stand-in...", flush=True)
    booking_bin = build(ROOT / "services" / "booking", "./cmd/server", "booking")
    queue_bin = build(ROOT / "services" / "waitingroom", "./cmd/server", "waitingroom")
    stub_bin = build(TEST, "./stub", "stub")
    print("creating the load test database...", flush=True)
    fresh_database()

    key = Ed25519PrivateKey.generate()  # signs admission passes for this run only
    seed = base64.b64encode(key.private_bytes(serialization.Encoding.Raw, serialization.PrivateFormat.Raw,
                                              serialization.NoEncryption())).decode()
    public = base64.b64encode(key.public_key().public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw)).decode()

    processes: list[subprocess.Popen] = []
    queues = None
    report = ["# Load test with the waiting room", "",
              f"Hall of {ROWS * PER_ROW} seats. One booking and one waiting room process. CPUs on this machine: {os.cpu_count()}."]
    raw, failed = {}, False
    try:
        start_stub(stub_bin, max(args.buyers, args.poll_users), processes)
        start_booking(booking_bin, processes, PASS_PUBLIC_KEY=public)
        env = {**bare_env(), "PORT": str(QUEUE_PORT), "REDIS_URL": f"redis://{REDIS['host']}:{REDIS['port']}/{REDIS['db']}",
               "JWT_PUBLIC_KEY": (OUT / "public.key").read_text(encoding="utf-8"), "PASS_SEED": seed, "BOOKING_URL": BASE}
        room = start(queue_bin, [], env, "queue.log")
        processes.append(room)
        wait_for(lambda: urllib.request.urlopen(QUEUE + "/readyz", timeout=2).status == 200, "the waiting room", room, "queue.log")
        queues = Queues((OUT / "admin.token").read_text(encoding="utf-8"))

        if args.only != "poll":
            part, raw, failed = compare(k6_path, queues, args)
            report += part
        if args.only != "compare":
            report += poll(k6_path, queues, args)
    finally:
        for event in list(queues.on if queues else ()):  # tidy Redis while the services are still up
            try:
                queues.switch_off(event)
            except (OSError, RuntimeError) as e:
                print(f"could not switch off the queue for {event}: {e} (Redis forgets it within a day)", file=sys.stderr)
        shut_down(processes)

    text = "\n".join(report) + "\n"
    (OUT / f"{args.name}.md").write_text(text, encoding="utf-8")
    if raw:
        (OUT / f"{args.name}-runs.json").write_text(json.dumps(raw, indent=1), encoding="utf-8")
    print("\n" + text)
    print(f"saved to {OUT / (args.name + '.md')}")
    if failed:
        sys.exit("a seat was sold twice, or buyers are unaccounted for: see the report")


if __name__ == "__main__":
    main()
