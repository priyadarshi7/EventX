// Browsing: people looking at the seat map. This is what every open seat page does, again and
// again, while it polls.
//
// An OPEN model: requests arrive at a fixed rate however slowly the server answers, the way real
// visitors do. (With a fixed number of users in a loop, a slow server would receive fewer
// requests and look healthier than it is.)
import { check } from "k6";
import http from "k6/http";

import { BASE, SHOW, summary, trendStats } from "./lib.js";

const rate = Number(__ENV.RATE || 100);

export const options = {
  discardResponseBodies: true, // we measure the server, not k6's JSON parser
  summaryTrendStats: trendStats,
  scenarios: {
    browse: {
      executor: "constant-arrival-rate",
      rate,
      timeUnit: "1s",
      duration: __ENV.DURATION || "15s",
      preAllocatedVUs: Math.min(rate, 200),
      maxVUs: 400, // each costs memory; "Never sent" counts what these could not keep up with
    },
  },
};

export default function () {
  const res = http.get(`${BASE}/shows/${SHOW}/seats`, { timeout: "10s" });
  check(res, { "seat map 200": (r) => r.status === 200 });
}

export const handleSummary = summary;
