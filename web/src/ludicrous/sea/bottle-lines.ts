// The lines a message in a bottle can hold (bottle.ts): a few about this workspace's own Missions, from the
// dashboard's snapshot, each only when its facts are there, and a few that always are. Each bottle opened shows the
// next, round again after the last (remembered in this browser).
import type { DashboardSnapshot } from "@/api/hooks";
import { readStored, writeStored } from "@/lib/stored";

const nextKey = "kingdom:bottle:next";

const missions = (n: number) => `${n} ${n === 1 ? "Mission" : "Missions"}`;
/** The snapshot's window in words: "day", "3 days", "12 hours". */
function windowWords(minutes: number) {
  const days = minutes / 1440, hours = Math.round(minutes / 60);
  if (Number.isInteger(days)) return days === 1 ? "day" : `${days} days`;
  return hours === 1 ? "hour" : `${hours} hours`;
}

/**
 * Every line a bottle can hold now, given the workspace's snapshot (if it could be read) and what the theme calls the
 * crew's `reviewer`.
 */
export function bottleLines(reviewer: string, snapshot?: DashboardSnapshot): string[] {
  const lines = ["Rexie wrote this. He can't read. Please don't tell him."];
  if (snapshot) {
    const { all_time_run_count: all, overview, recent_runs: recent, window_minutes: window } = snapshot;
    if (all > 0) lines.push(`This crew has set out on ${missions(all)} so far.`);
    if (overview.succeeded_runs > 0) lines.push(`${missions(overview.succeeded_runs)} made port in the last ${windowWords(window)}.`);
    if (overview.review_rework_rate > 0) {
      lines.push(`Lately the ${reviewer} sends about ${Math.round(overview.review_rework_rate)}% of the work back for another look.`);
    }
    const home = recent.find((run) => run.status === "succeeded");
    if (home) lines.push(`The latest to come home: ${home.work_order_title}.`);
  }
  lines.push("Rexie has borrowed a rowing boat. Press the sea to go after him.");
  return lines;
}

/** The next line for a bottle opened now: the one after the last shown. */
export function nextBottleLine(reviewer: string, snapshot?: DashboardSnapshot): string {
  const lines = bottleLines(reviewer, snapshot), n = Math.max(0, Math.floor(Number(readStored(() => localStorage, nextKey))) || 0);
  writeStored(() => localStorage, nextKey, String((n + 1) % lines.length));
  return lines[n % lines.length];
}
