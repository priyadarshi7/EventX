#!/usr/bin/env python3
"""Switch a waiting room on or off in development, until the admin screen exists.

    python scripts/queue_admin.py on     <show page address> [--starts-in 60] [--per-minute 6]
    python scripts/queue_admin.py status <show page address>
    python scripts/queue_admin.py off    <show page address>

The queue belongs to the show's EVENT, so it covers every show of it. Needs auth, catalog,
booking and the waiting room running. It asks for your admin email and password and sends them
only to the local auth service; nothing is saved.
"""

import argparse
import datetime as dt
import getpass
import json
import os
import re
import sys
import urllib.error
import urllib.request

AUTH = os.environ.get("AUTH_URL", "http://localhost:8081")
CATALOG = os.environ.get("CATALOG_URL", "http://localhost:8080")
QUEUE = os.environ.get("QUEUE_URL", "http://localhost:8085")
UUID = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}", re.I)


def call(method: str, url: str, token: str = "", body: dict | None = None) -> dict:
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(url, method=method, headers=headers, data=json.dumps(body).encode() if body else None)
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            raw = r.read()
    except urllib.error.HTTPError as e:
        sys.exit(f"{method} {url} answered {e.code}: {e.read().decode(errors='replace').strip()}")
    except OSError as e:
        sys.exit(f"cannot reach {url}: is that service running? ({e})")
    return json.loads(raw) if raw else {}


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("action", choices=["on", "off", "status"])
    parser.add_argument("show", help="the address of a show's seat page, or just the show id")
    parser.add_argument("--starts-in", type=int, default=60, help="seconds until the sale starts (default 60)")
    parser.add_argument("--per-minute", type=int, default=6, help="buyers let in each minute (default 6)")
    parser.add_argument("--minutes", type=int, default=4, help="time each buyer has to choose seats (default 4)")
    parser.add_argument("--tickets", type=int, default=4, help="tickets per account (default 4)")
    args = parser.parse_args()

    ids = UUID.findall(args.show)
    if not ids:
        sys.exit("that does not contain a show id")
    show = call("GET", f"{CATALOG}/shows/{ids[-1]}")
    url = f"{QUEUE}/admin/queues/{show['event_id']}"

    login = call("POST", f"{AUTH}/auth/login", body={"email": input("admin email: ").strip(), "password": getpass.getpass("password: ")})
    token = login["access_token"]

    if args.action == "on":
        sale = dt.datetime.now(dt.timezone.utc) + dt.timedelta(seconds=args.starts_in)
        call("PUT", url, token, {"sale_starts_at": sale.isoformat(), "admit_per_minute": args.per_minute,
                                 "window_seconds": args.minutes * 60, "max_tickets": args.tickets})
        print(f"queue ON: the sale starts in {args.starts_in} s; {args.per_minute} a minute, {args.minutes} min each, {args.tickets} tickets")
        print("open the show page as a signed-in buyer. Switch it off again when you are done.")
    elif args.action == "off":
        call("DELETE", url, token)
        print("queue OFF: anyone may choose seats")
    else:
        print(json.dumps(call("GET", url, token), indent=2))


if __name__ == "__main__":
    main()
