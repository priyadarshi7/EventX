// The on-sale rush with no queue: all buyers arrive within a second or so, read the seat map,
// pick two free seats and try to hold them. A 409 means someone else was faster, so they look
// again (see buyer.js).
import { sleep } from "k6";

import { buyTwoSeats } from "./buyer.js";
import { summary, tokens, trendStats } from "./lib.js";

const buyers = Number(__ENV.BUYERS || 100);
// Nobody clicks in the same microsecond. 0 makes them, which mostly tests the operating system.
const arrive = Number(__ENV.ARRIVE || 1);

export const options = {
  summaryTrendStats: trendStats,
  scenarios: {
    rush: { executor: "per-vu-iterations", vus: buyers, iterations: 1, maxDuration: "3m" },
  },
};

export default function () {
  const token = tokens[(__VU - 1) % tokens.length];
  sleep(Math.random() * arrive);
  buyTwoSeats(token, Date.now(), null);
}

export const handleSummary = summary;
