import { beforeEach, expect, it } from "vitest";
import type { DashboardSnapshot } from "@/api/hooks";
import { bottleLines, nextBottleLine } from "./bottle-lines";

const always = ["Rexie wrote this. He can't read. Please don't tell him.", "Rexie has borrowed a rowing boat. Press the sea to go after him."];

function snapshot(overrides: { all?: number; succeeded?: number; rework?: number; recent?: { status: string; work_order_title: string }[]; window?: number } = {}) {
  return {
    all_time_run_count: overrides.all ?? 0,
    window_minutes: overrides.window ?? 1440,
    overview: { succeeded_runs: overrides.succeeded ?? 0, review_rework_rate: overrides.rework ?? 0 },
    recent_runs: overrides.recent ?? [],
  } as unknown as DashboardSnapshot;
}

beforeEach(() => localStorage.clear());

it("holds only Rexie's own lines when there's nothing to tell, or the workspace couldn't be read", () => {
  expect(bottleLines("Quartermaster")).toEqual(always);
  expect(bottleLines("Quartermaster", snapshot())).toEqual(always);
});

it("tells of the workspace's own Missions, each only when its facts are there", () => {
  expect(bottleLines("Quartermaster", snapshot({
    all: 3, succeeded: 1, rework: 33.3,
    recent: [{ status: "failed", work_order_title: "Fix the Sails" }, { status: "succeeded", work_order_title: "Add a Sandbox Readme" }],
  }))).toEqual([
    always[0],
    "This crew has set out on 3 Missions so far.",
    "1 Mission made port in the last day.",
    "Lately the Quartermaster sends about 33% of the work back for another look.",
    "The latest to come home: Add a Sandbox Readme.",
    always[1],
  ]);
  expect(bottleLines("Quartermaster", snapshot({ all: 1, succeeded: 2, window: 4320 }))).toContain("2 Missions made port in the last 3 days.");
  expect(bottleLines("Quartermaster", snapshot({ all: 1, succeeded: 2, window: 360 }))).toContain("2 Missions made port in the last 6 hours.");
});

it("calls the reviewer what the theme calls them", () => {
  expect(bottleLines("Reviewer", snapshot({ rework: 20 }))).toContain("Lately the Reviewer sends about 20% of the work back for another look.");
});

it("gives each bottle the next line, round again after the last", () => {
  const seen = Array.from({ length: 3 }, () => nextBottleLine("Quartermaster"));
  expect(seen).toEqual([always[0], always[1], always[0]]);
});
