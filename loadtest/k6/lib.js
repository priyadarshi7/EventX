// Shared by the scenarios. Run them through scripts/loadtest.py, which sets the variables.
import { SharedArray } from "k6/data";

export const BASE = __ENV.BASE || "http://127.0.0.1:18082";
export const SHOW = __ENV.SHOW;

// One copy in memory for all virtual users, instead of one per user.
export const tokens = new SharedArray("tokens", () => JSON.parse(open("../.out/tokens.json")));

// The percentiles worth reading. An average hides the slow customers.
export const trendStats = ["min", "avg", "med", "p(95)", "p(99)", "max"];

export function summary(data) {
  return { [__ENV.SUMMARY]: JSON.stringify(data.metrics) };
}
