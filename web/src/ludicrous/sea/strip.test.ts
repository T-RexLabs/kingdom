import { afterEach, beforeEach, expect, it, vi, type MockInstance } from "vitest";
import { intersectAllObservers } from "@/test/setup";
import { startSeaStrip, type SeaStrip } from "./strip";

/** The browser's switches the loop listens to: the tab's visibility and reduced motion. */
let visibility: DocumentVisibilityState, reduce: { matches: boolean; change?: () => void };
let frame: MockInstance<typeof requestAnimationFrame>, cancel: MockInstance<typeof cancelAnimationFrame>;
let root: HTMLDivElement, sea: SeaStrip;

beforeEach(() => {
  visibility = "visible";
  reduce = { matches: false };
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);
  vi.spyOn(window, "matchMedia").mockImplementation(() => ({
    get matches() { return reduce.matches; },
    addEventListener: (_: string, listener: () => void) => { reduce.change = listener; },
    removeEventListener: () => { reduce.change = undefined; },
  }) as unknown as MediaQueryList);
  frame = vi.spyOn(window, "requestAnimationFrame").mockImplementation(() => 7);
  cancel = vi.spyOn(window, "cancelAnimationFrame").mockImplementation(() => {});
  root = document.createElement("div");
  document.body.append(root);
});
afterEach(() => { sea.stop(); root.remove(); vi.restoreAllMocks(); });

it("builds the sea, follows the time of day, and lets go when stopped", () => {
  sea = startSeaStrip(root);
  expect(root.querySelector(".sea-ship")).not.toBeNull();
  expect(root.querySelectorAll(".sea-ship .sea-layer")).toHaveLength(2);
  expect(root.querySelectorAll(".sea-gull")).toHaveLength(4);
  expect(root.querySelectorAll(".sea-splash").length).toBeGreaterThan(0);
  sea.setTime("day");
  expect(root).toHaveAttribute("data-time", "day");
  // Rexie keeps watch with his spyglass by day and dozes at night.
  const day = root.querySelector(".sea-rexie")!.innerHTML;
  sea.setTime("night");
  expect(root).toHaveAttribute("data-time", "night");
  expect(root.querySelector(".sea-rexie")!.innerHTML).not.toBe(day);
  sea.stop();
  expect(root.childElementCount).toBe(0);
});

it("moves only while it is on screen and the tab is visible", () => {
  sea = startSeaStrip(root);
  // jsdom has no layout, so nothing is on screen until the observer says so.
  expect(frame).not.toHaveBeenCalled();
  intersectAllObservers();
  expect(frame).toHaveBeenCalledTimes(1);
  expect(root).toHaveAttribute("data-moving");
  visibility = "hidden";
  document.dispatchEvent(new Event("visibilitychange"));
  expect(cancel).toHaveBeenCalledWith(7);
  expect(root).not.toHaveAttribute("data-moving");
  visibility = "visible";
  document.dispatchEvent(new Event("visibilitychange"));
  expect(frame).toHaveBeenCalledTimes(2);
});

it("stops its loop and lets go of its listeners when stopped", () => {
  sea = startSeaStrip(root);
  intersectAllObservers();
  const listening = reduce.change;
  sea.stop();
  expect(cancel).toHaveBeenCalledWith(7);
  expect(listening).toBeDefined();
  expect(reduce.change).toBeUndefined();
  // A later visibility change starts nothing.
  document.dispatchEvent(new Event("visibilitychange"));
  expect(frame).toHaveBeenCalledTimes(1);
});

it("settles at its still frame when motion is reduced, even while paused", () => {
  sea = startSeaStrip(root);
  intersectAllObservers();
  // A frame moves the sea along.
  frame.mock.calls[0][0](1000);
  frame.mock.calls[1][0](1040);
  const moving = root.querySelector<HTMLElement>(".sea-row")!.style.transform;
  // Paused (the tab hidden) mid-motion, then reduced: it still settles.
  visibility = "hidden";
  document.dispatchEvent(new Event("visibilitychange"));
  expect(root.querySelector<HTMLElement>(".sea-row")!.style.transform).toBe(moving);
  visibility = "visible";
  reduce.matches = true;
  reduce.change!();
  expect(root).not.toHaveAttribute("data-moving");
  expect(root.querySelector<HTMLElement>(".sea-row")!.style.transform).not.toBe(moving);
  const calls = frame.mock.calls.length;
  intersectAllObservers();
  expect(frame).toHaveBeenCalledTimes(calls);
});

it("holds still while held, and moves again when let go", () => {
  sea = startSeaStrip(root);
  sea.setHeld(true);
  sea.setTime("dusk");
  intersectAllObservers();
  expect(frame).not.toHaveBeenCalled();
  expect(root).not.toHaveAttribute("data-moving");
  sea.setHeld(false);
  expect(frame).toHaveBeenCalledTimes(1);
  expect(root).toHaveAttribute("data-moving");
  sea.setHeld(true);
  expect(cancel).toHaveBeenCalledWith(7);
  expect(root).not.toHaveAttribute("data-moving");
});
