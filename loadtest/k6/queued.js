// The same rush behind the waiting room. Everyone is in the room before the sale starts; each
// asks for their place as often as the server says (like the web page), and once let in does
// exactly what a buyer without a queue does (buyer.js), carrying the admission pass.
import { sleep } from "k6";
import http from "k6/http";
import { Counter, Trend } from "k6/metrics";

import { buyTwoSeats, countFailure } from "./buyer.js";
import { summary, tokens, trendStats } from "./lib.js";

const QUEUE = __ENV.QUEUE;
const EVENT = __ENV.EVENT;
const buyers = Number(__ENV.BUYERS || 100);
const arrive = Number(__ENV.ARRIVE || 1);
const saleAt = Number(__ENV.SALE_AT); // when the sale starts, on this machine's clock (ms)
const windowMs = Number(__ENV.WINDOW_MS);
const clockOffset = Number(__ENV.CLOCK_OFFSET_MS || 0); // the queue's clock minus this one

const asks = new Counter("queue_requests");
const admitted = new Counter("buyers_admitted");
const late = new Counter("joined_after_start");
const lostPlace = new Counter("lost_their_place");
const queueTime = new Trend("queue_ms", true);
const admittedAfter = new Trend("admitted_after_ms", true); // sale start to being let in
const noticed = new Trend("noticed_after_ms", true); // let in to finding out: the price of polling

export const options = {
  summaryTrendStats: trendStats,
  scenarios: {
    rush: { executor: "per-vu-iterations", vus: buyers, iterations: 1, maxDuration: "10m" },
  },
};

// The same rule as web/src/lib/queue.ts: the server says how long, plus a random bit.
function pollDelaySeconds(after) {
  const base = Math.max(1000, (after || 5) * 1000);
  const r = Math.random();
  return Math.min(40000, base * (1 + r * 0.2) + r * 1000) / 1000;
}

// Go writes "2026-11-27T10:00:00.12Z": any number of decimals.
function millis(text) {
  const [, whole, fraction] = text.match(/^(.*T\d\d:\d\d:\d\d)(\.\d+)?Z$/);
  return Date.parse(`${whole}Z`) + Math.floor(Number(fraction || 0) * 1000);
}

export default function () {
  const token = tokens[(__VU - 1) % tokens.length];
  const auth = { headers: { Authorization: `Bearer ${token}` }, timeout: "30s" };
  sleep(Math.random() * arrive);
  if (Date.now() > saleAt) late.add(1);

  let joined = false;
  for (;;) {
    const res = joined
      ? http.get(`${QUEUE}/queues/${EVENT}/me`, auth)
      : http.post(`${QUEUE}/queues/${EVENT}/join`, null, auth);
    asks.add(1);
    queueTime.add(res.timings.duration);
    if (res.status !== 200) {
      countFailure(res);
      sleep(2);
      continue;
    }
    joined = true;
    const place = res.json();
    if (place.state === "admitted") {
      const at = millis(place.admitted_until) - windowMs - clockOffset;
      admitted.add(1);
      admittedAfter.add(at - saleAt);
      noticed.add(Math.max(0, Date.now() - at));
      return buyTwoSeats(token, saleAt, place.pass);
    }
    if (place.state !== "lobby" && place.state !== "queued") return lostPlace.add(1);
    sleep(pollDelaySeconds(place.poll_after_seconds));
  }
}

export const handleSummary = summary;
