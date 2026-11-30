// Waiting: buyers in the line asking where they stand. This is the one request the waiting room
// must answer for the whole crowd, so its cost decides how big a crowd one copy can hold.
//
// An open model, like browse.js: requests arrive at a fixed rate however slowly the answers come.
import { check } from "k6";
import http from "k6/http";

import { summary, tokens, trendStats } from "./lib.js";

const rate = Number(__ENV.RATE || 100);
const joined = Number(__ENV.JOINED); // the first this many tokens have a place in the line

export const options = {
  discardResponseBodies: true,
  summaryTrendStats: trendStats,
  scenarios: {
    poll: {
      executor: "constant-arrival-rate",
      rate,
      timeUnit: "1s",
      duration: __ENV.DURATION || "15s",
      preAllocatedVUs: Math.min(rate, 200),
      maxVUs: 400,
    },
  },
};

export default function () {
  const token = tokens[Math.floor(Math.random() * joined)];
  const res = http.get(`${__ENV.QUEUE}/queues/${__ENV.EVENT}/me`, { headers: { Authorization: `Bearer ${token}` }, timeout: "10s" });
  check(res, { "place 200": (r) => r.status === 200 });
}

export const handleSummary = summary;
