#!/usr/bin/env python3
"""Seed the DEVELOPMENT stack with sample cities' venues, screens, movies, events and shows.

It goes through the real HTTP APIs (so it also exercises auth, roles and
validation) and is safe to run again: existing things are reused.

Needs: auth on :8081 and catalog on :8080 running, and the dev Postgres
container (deploy-db-1) for promoting the seed admin.

    python scripts/seed_dev.py
"""

import datetime as dt
import json
import subprocess
import sys
import urllib.error
import urllib.request

AUTH = "http://localhost:8081/auth"
CATALOG = "http://localhost:8080"
ADMIN_EMAIL = "admin@eventx.dev"
ADMIN_PASSWORD = "correct-horse-battery"
PG = ["docker", "exec", "deploy-db-1", "psql", "-U", "eventx"]


def http(method, url, body=None, token=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method)
    if body is not None:
        req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            raw = r.read()
            return r.status, (json.loads(raw) if raw else None)
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except ValueError:
            return e.code, {"raw": raw.decode(errors="replace")}


def psql(db, sql):
    out = subprocess.run(PG + ["-d", db, "-At", "-c", sql], capture_output=True, text=True, check=True)
    return out.stdout.strip()


def must(status, body, what, ok=(200, 201, 204)):
    if status not in ok:
        sys.exit(f"{what} failed: {status} {body}")
    return body


def admin_token():
    status, _ = http("POST", AUTH + "/register", {"email": ADMIN_EMAIL, "name": "Seed Admin", "password": ADMIN_PASSWORD})
    if status not in (201, 409):
        sys.exit(f"register failed: {status}")
    psql("auth", f"update users set role='admin' where email='{ADMIN_EMAIL}'")
    status, body = http("POST", AUTH + "/login", {"email": ADMIN_EMAIL, "password": ADMIN_PASSWORD})
    return must(status, body, "admin login")["access_token"]


def main():
    token = admin_token()
    print("admin ready:", ADMIN_EMAIL, "/", ADMIN_PASSWORD)

    cities = {c["name"]: c["id"] for c in must(*http("GET", CATALOG + "/cities"), "list cities")["items"]}

    # ---- titles (movies are admin content; the rest are live events) ----
    existing = {e["title"]: e for e in must(*http("GET", CATALOG + "/events?limit=100"), "list events")["items"]}
    titles = [
        ("Midnight in Mumbai", "movie", "Hindi", 138, "A detective, a monsoon, and one very long night."),
        ("Orbit", "movie", "English", 124, "A repair crew drifts past the point of no return."),
        ("Chai & Chaos", "movie", "Hindi", 110, "Three friends, one failing cafe."),
        ("Sunburn Arena Tour", "concert", "English", 180, "Open-air electronic night."),
        ("Laugh Riot Live", "comedy", "Hindi", 90, "Stand-up from five of the funniest voices in the country."),
    ]
    events = []
    for title, cat, lang, mins, desc in titles:
        if title in existing:
            events.append(existing[title])
            continue
        body = must(*http("POST", CATALOG + "/events", {
            "title": title, "category": cat, "language": lang, "duration_minutes": mins, "description": desc,
        }, token), "create " + title)
        events.append(body)
    print("titles:", len(events))

    # ---- venues and screens ----
    layouts = {
        "Audi 1": [
            {"row": "A", "seats": 8, "tier": "recliner"}, {"row": "B", "seats": 8, "tier": "recliner"},
            *[{"row": r, "seats": 12, "tier": "prime"} for r in "CDEF"],
            {"row": "G", "seats": 14, "tier": "classic"}, {"row": "H", "seats": 14, "tier": "classic"},
        ],
        "Audi 2": [
            *[{"row": r, "seats": 10, "tier": "prime"} for r in "ABC"],
            *[{"row": r, "seats": 12, "tier": "classic"} for r in "DE"],
        ],
    }
    prices = {"recliner": 90000, "prime": 45000, "classic": 25000}
    venues = [("PVR Phoenix", "Mumbai", "Lower Parel"), ("INOX Nariman", "Mumbai", "Nariman Point"),
              ("PVR Orion", "Bengaluru", "Rajajinagar")]

    screens = []  # (venue_name, city_id, screen_id)
    for vname, city, addr in venues:
        if city not in cities:
            continue
        status, body = http("POST", CATALOG + "/venues", {"name": vname, "city_id": cities[city], "address": addr}, token)
        if status == 409:
            vid = psql("eventx", f"select id from venues where name='{vname}' and city_id='{cities[city]}'")
        else:
            vid = must(status, body, "create venue " + vname)["id"]
        for sname, layout in layouts.items():
            status, body = http("POST", f"{CATALOG}/venues/{vid}/screens", {"name": sname, "layout": layout}, token)
            if status == 409:
                sid = psql("eventx", f"select id from screens where venue_id='{vid}' and name='{sname}'")
            else:
                sid = must(status, body, "create screen")["id"]
            screens.append((vname, cities[city], sid, sname))
    print("screens:", len(screens))

    # ---- shows: next 3 days. Movies get their own pair of screens each and three
    # daytime slots; live events share the evening slot on different screens, so
    # nothing overlaps (the database would refuse it with 409 anyway). ----
    today = dt.datetime.now(dt.timezone.utc).replace(hour=0, minute=0, second=0, microsecond=0)
    movie_slots = [(4, 30), (8, 30), (12, 0)]  # 10:00, 14:00, 17:30 IST
    live_slots = [(15, 0)]  # 20:30 IST
    plan = {  # title index -> screen indexes (screens are listed Mumbai first, then Bengaluru)
        0: [0, 1], 1: [2, 3], 2: [4, 5],  # the three movies
        3: [0, 2], 4: [1, 3],  # concert and comedy, Mumbai evenings
    }
    made = skipped = 0
    for i, ev in enumerate(events):
        slots = movie_slots if ev["category"] == "movie" else live_slots
        for idx in plan.get(i, []):
            if idx >= len(screens):
                continue
            _, _, sid, sname = screens[idx]
            tiers = {row["tier"] for row in layouts[sname]}  # a show must price exactly its screen tiers
            for day in range(1, 4):
                for h, m in slots:
                    at = (today + dt.timedelta(days=day, hours=h, minutes=m)).strftime("%Y-%m-%dT%H:%M:%SZ")
                    status, body = http("POST", f"{CATALOG}/events/{ev['id']}/shows", {
                        "screen_id": sid, "starts_at": at, "language": ev["language"],
                        "format": "2d" if ev["category"] == "movie" else "standard",
                        "prices": {t: prices[t] for t in tiers},
                    }, token)
                    if status == 201:
                        made += 1
                    elif status == 409:
                        skipped += 1  # screen already busy then: fine on a re-run
                    else:
                        sys.exit(f"create show failed: {status} {body}")
    print(f"shows: {made} created, {skipped} skipped (already scheduled or screen busy)")
    print("\nOpen http://localhost:3000/mumbai")


if __name__ == "__main__":
    main()
