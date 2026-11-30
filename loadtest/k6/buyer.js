// What one buyer does once they may see the seats. onsale.js (no queue) and queued.js (behind
// the waiting room) both use it, so a comparison between them changes only the queue.
import { sleep } from "k6";
import http from "k6/http";
import { Counter, Trend } from "k6/metrics";

import { BASE, SHOW } from "./lib.js";

const ATTEMPTS = 5;
// Seconds a buyer may take between seeing the map and clicking "hold". Each time it is a random
// share of this. The web page re-reads the map every 5 s, so 5 is the oldest picture its user
// can click on. 0 means clicking the instant the map arrives, which no person does.
const look = Number(__ENV.LOOK || 0);

const held = new Counter("buyers_held_seats");
const soldOut = new Counter("buyers_found_sold_out");
const gaveUp = new Counter("buyers_gave_up");
const conflicts = new Counter("hold_conflicts"); // an honest "someone got there first"
// Two different failures, which need different fixes.
const refused = new Counter("requests_not_connected"); // never reached the service (status 0)
const failed = new Counter("requests_failed"); // the service answered, badly
const mapReads = new Counter("map_reads");
const mapTime = new Trend("map_ms", true);
const holdTime = new Trend("hold_ms", true);
const journey = new Trend("journey_ms", true);
const soldOutAfter = new Trend("sold_out_after_ms", true);
const choosingTime = new Trend("choosing_ms", true); // first look to leaving, however it ends

export function countFailure(res) {
  (res.status === 0 ? refused : failed).add(1);
}

/** `started` is when this buyer's wait began; `pass` is the admission pass, if the show needs one. */
export function buyTwoSeats(token, started, pass) {
  const arrived = Date.now();
  shop(token, started, pass);
  choosingTime.add(Date.now() - arrived);
}

function shop(token, started, pass) {
  const auth = pass ? { Authorization: `Bearer ${token}`, "X-Admission-Pass": pass } : {};

  for (let attempt = 1; attempt <= ATTEMPTS; attempt++) {
    const map = http.get(`${BASE}/shows/${SHOW}/seats`, { headers: auth, timeout: "30s" });
    mapReads.add(1);
    mapTime.add(map.timings.duration);
    if (map.status !== 200) {
      countFailure(map);
      sleep(1);
      continue;
    }
    const chosen = choose(map);
    if (!chosen) {
      soldOutAfter.add(Date.now() - started);
      return soldOut.add(1);
    }
    if (look > 0) sleep(Math.random() * look);

    const res = http.post(`${BASE}/orders`, JSON.stringify({ show_id: SHOW, seat_ids: chosen }), {
      headers: { ...auth, "Content-Type": "application/json", Authorization: `Bearer ${token}`, "Idempotency-Key": `${SHOW}-${__VU}-${attempt}` },
      timeout: "30s",
      // 409 is a correct answer here, so k6 must not count it as a failed request.
      responseCallback: http.expectedStatuses(201, 409),
    });
    holdTime.add(res.timings.duration);

    if (res.status === 201) {
      journey.add(Date.now() - started);
      return held.add(1);
    }
    if (res.status === 409) conflicts.add(1);
    else countFailure(res);
    sleep(0.5 + Math.random()); // a person reading "that seat has gone" before choosing again
  }
  gaveUp.add(1);
}

// Two free seats, usually neighbours (people sit together), or null if there are not two left.
// A separate function so the parsed map can be freed while the buyer is still deciding.
function choose(map) {
  const free = map.json("seats").filter((s) => s.status === "available");
  if (free.length < 2) return null;
  const first = Math.floor(Math.random() * free.length);
  return [free[first].id, free[(first + 1) % free.length].id];
}
