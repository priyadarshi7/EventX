#!/usr/bin/env python3
"""Operate the Debezium connector that publishes booking's outbox to Kafka (development).

    python scripts/cdc.py setup           # create the database login and (re)configure the connector
    python scripts/cdc.py status          # connector, task and replication slot
    python scripts/cdc.py restart         # restart a failed connector and its task
    python scripts/cdc.py rebuild --yes   # start again from nothing: RE-SENDS every stored event
    python scripts/cdc.py remove --yes    # delete the connector, its position and its replication slot

The connector's configuration is deploy/debezium/booking-outbox.json. Run the booking migrations
first. In production the same steps are done by your deployment tooling, with the password from a
secret store.

The connector's snapshot mode is "when_needed": on its first start, and whenever its saved position
can no longer be read (the slot was dropped or lost), it sends every row still in the outbox table
before streaming. Consumers see some events again and de-duplicate them on event_id.
"""

import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
CONNECT = os.environ.get("CONNECT_URL", "http://localhost:8093")
NAME = "eventx-booking-outbox"
DB_CONTAINER = os.environ.get("DB_CONTAINER", "deploy-db-1")
PASSWORD = os.environ.get("DEBEZIUM_DB_PASSWORD", "debezium-dev-password")  # must match docker-compose.yml


def config(**overrides) -> dict:
    c = json.loads((ROOT / "deploy" / "debezium" / "booking-outbox.json").read_text(encoding="utf-8"))
    c.update(overrides)
    return c


def api(method: str, path: str, body=None, missing_ok=False):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(CONNECT + path, data=data, method=method, headers={"Content-Type": "application/json"})
    for attempt in range(30):
        try:
            with urllib.request.urlopen(req, timeout=30) as r:
                raw = r.read()
                return json.loads(raw) if raw else None
        except urllib.error.HTTPError as e:
            if e.code == 404 and missing_ok:
                return None
            if e.code == 409 and attempt < 29:  # the worker is rebalancing: ask again shortly
                time.sleep(1)
                continue
            sys.exit(f"Connect {method} {path}: {e.code} {e.read().decode(errors='replace')[:2000]}")
        except OSError as e:
            sys.exit(f"cannot reach Kafka Connect at {CONNECT}: {e}\nIs it up?  docker compose -f deploy/docker-compose.yml up -d connect")


def psql(sql: str, *args: str) -> str:
    r = subprocess.run(
        ["docker", "exec", "-i", DB_CONTAINER, "psql", "-U", "eventx", "-d", "booking", "-v", "ON_ERROR_STOP=1", "-qAt", "-F", " | ", *args],
        input=sql, capture_output=True, text=True, encoding="utf-8")
    if r.returncode != 0:
        sys.exit(f"database: {r.stderr.strip()}")
    return r.stdout.strip()


def slot() -> str:
    return psql(f"""SELECT 'active=' || active, 'wal_status=' || coalesce(wal_status, '?'),
        'lag=' || pg_size_pretty(pg_wal_lsn_diff(pg_current_wal_lsn(), confirmed_flush_lsn)),
        'retained=' || pg_size_pretty(pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn))
        FROM pg_replication_slots WHERE slot_name = '{config()["slot.name"]}';""")


def state() -> tuple[str, list[str], str]:
    s = api("GET", f"/connectors/{NAME}/status", missing_ok=True)
    if not s:
        return "ABSENT", [], ""
    trace = next((t.get("trace", "") for t in s["tasks"] if t.get("trace")), s["connector"].get("trace", ""))
    return s["connector"]["state"], [t["state"] for t in s["tasks"]], trace


def wait_running(seconds=90) -> None:
    deadline = time.time() + seconds
    while True:
        connector, tasks, trace = state()
        if connector == "RUNNING" and tasks == ["RUNNING"] and "active=t" in slot():
            return
        if "FAILED" in [connector, *tasks]:
            sys.exit(f"the connector failed:\n{trace[:3000]}")
        if time.time() > deadline:
            sys.exit(f"not running after {seconds}s: connector={connector} tasks={tasks} slot={slot() or 'absent'}")
        time.sleep(1)


def status() -> None:
    connector, tasks, trace = state()
    print(f"connector {NAME}: {connector}, tasks: {tasks or '-'}")
    print(f"slot: {slot() or 'ABSENT'}")
    if trace:
        print(trace[:3000])


def setup() -> None:
    if not psql("SELECT 1 FROM pg_publication WHERE pubname = 'eventx_outbox';"):
        sys.exit("publication eventx_outbox is missing: apply the booking migrations first (000008)")
    if psql("SHOW wal_level;") != "logical":
        sys.exit("Postgres wal_level is not 'logical': recreate the db container (docker compose up -d db)")
    psql((ROOT / "deploy" / "debezium" / "role.sql").read_text(encoding="utf-8"), "-v", f"password={PASSWORD}")
    print("database login ready")

    first_time = state()[0] == "ABSENT" and not slot()
    stored = psql("SELECT count(*) FROM outbox_events;")
    api("PUT", f"/connectors/{NAME}/config", config())
    api("PUT", f"/connectors/{NAME}/resume")  # a stopped connector (an interrupted rebuild) stays stopped otherwise
    wait_running()
    print("connector running")
    if first_time:
        print(f"first start: the {stored} stored event(s) are sent before new ones")
    status()


def delete_connector() -> None:
    """Delete the connector AND its saved position (deleting a connector alone keeps the position)."""
    if state()[0] != "ABSENT":
        api("PUT", f"/connectors/{NAME}/stop")
        for _ in range(60):
            if state()[0] == "STOPPED":
                break
            time.sleep(1)
        api("DELETE", f"/connectors/{NAME}/offsets")
        api("DELETE", f"/connectors/{NAME}")
    name = config()["slot.name"]
    for _ in range(60):
        if "active=t" not in slot():
            break
        time.sleep(1)
    psql(f"SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE slot_name = '{name}';")


def rebuild() -> None:
    """Forget the saved position and slot, then set up again: everything stored is re-sent."""
    delete_connector()
    print("old connector, position and slot removed")
    setup()


def restart() -> None:
    api("PUT", f"/connectors/{NAME}/resume")
    api("POST", f"/connectors/{NAME}/restart?includeTasks=true&onlyFailed=false")
    wait_running()
    status()


def main() -> None:
    args = sys.argv[1:]
    commands = {"setup": setup, "status": status, "rebuild": rebuild, "remove": delete_connector,
                "restart": restart}
    if not args or args[0] not in commands:
        sys.exit(__doc__)
    if args[0] in ("rebuild", "remove") and "--yes" not in args:
        sys.exit(f"{args[0]} discards the connector's position. Add --yes if that is what you want.")
    commands[args[0]]()


if __name__ == "__main__":
    main()
