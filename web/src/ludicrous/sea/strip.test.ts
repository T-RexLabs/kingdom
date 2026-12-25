import { afterEach, beforeEach, expect, it, vi, type MockInstance } from "vitest";
import { intersectAllObservers } from "@/test/setup";
import { startSeaStrip, type SeaStrip } from "./strip";

/** The browser's switches the loop listens to: the tab's visibility and reduced motion. */
let visibility: DocumentVisibilityState, reduce: { matches: boolean; change?: () => void };
let frame: MockInstance<typeof requestAnimationFrame>, cancel: MockInstance<typeof cancelAnimationFrame>;
let root: HTMLDivElement, sea: SeaStrip;
/** jsdom has no Web Animations: each one is recorded and finishes at once. */
let animated: Keyframe[][];
const animate = Element.prototype.animate;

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
  animated = [];
  Element.prototype.animate = function (frames: Keyframe[]) {
    animated.push(frames);
    return { finished: Promise.resolve(), cancel: vi.fn() } as unknown as Animation;
  };
  root = document.createElement("div");
  document.body.append(root);
});
afterEach(() => {
  sea.stop();
  root.remove();
  vi.restoreAllMocks();
  Element.prototype.animate = animate;
});

it("builds the sea, follows the time of day, and lets go when stopped", () => {
  sea = startSeaStrip(root);
  expect(root.querySelector(".sea-ship")).not.toBeNull();
  expect(root.querySelectorAll(".sea-ship .sea-layer")).toHaveLength(2);
  expect(root.querySelectorAll(".sea-gull")).toHaveLength(4);
  expect(root.querySelectorAll(".sea-splash").length).toBeGreaterThan(0);
  sea.setTime("day");
  expect(root).toHaveAttribute("data-time", "day");
  sea.setTime("night");
  expect(root).toHaveAttribute("data-time", "night");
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

it("poses Rexie for the crew's work, fading him from one pose to the next", async () => {
  sea = startSeaStrip(root);
  const rexie = () => root.querySelector(".sea-rexie")!;
  // At rest he fishes by day; his first pose simply shows.
  sea.setTime("day");
  const fishing = rexie().innerHTML;
  expect(animated).toHaveLength(0);
  // A Mission at work: he fades out and back in with his spyglass.
  sea.setWork("working");
  expect(root).toHaveAttribute("data-work", "working");
  await vi.waitFor(() => expect(rexie().innerHTML).not.toBe(fishing));
  expect(animated).toEqual([[{ opacity: 1 }, { opacity: 0 }], [{ opacity: 0 }, { opacity: 1 }]]);
  // The same pose again changes nothing; the night only changes how he rests.
  const working = rexie().innerHTML;
  sea.setTime("night");
  expect(rexie().innerHTML).toBe(working);
  // Resting at night, he dozes rather than fishes.
  sea.setWork("resting");
  await vi.waitFor(() => expect(rexie().innerHTML).not.toBe(working));
  expect(rexie().innerHTML).not.toBe(fishing);
});

it("changes pose at once when motion is reduced", () => {
  reduce.matches = true;
  sea = startSeaStrip(root);
  sea.setTime("day");
  const resting = root.querySelector(".sea-rexie")!.innerHTML;
  sea.setWork("waiting");
  expect(root.querySelector(".sea-rexie")!.innerHTML).not.toBe(resting);
  expect(animated).toHaveLength(0);
});

it("weights Rexie's lines to the ship's pen and places the gulls, all through the CSS object model", () => {
  const written = vi.spyOn(Element.prototype, "setAttribute");
  sea = startSeaStrip(root);
  sea.setTime("day");
  const lines = [...root.querySelectorAll<SVGElement>(".sea-rexie [stroke-width]")];
  expect(lines.length).toBeGreaterThan(0);
  for (const line of lines) expect(line.style.strokeWidth).toBe(`calc(${line.getAttribute("stroke-width")}px * var(--rx-weight))`);
  const gulls = [...root.querySelectorAll<SVGElement>(".sea-gull")];
  expect(gulls.map((gull) => [gull.style.left, gull.style.getPropertyValue("--beat")])).toEqual([["12%", "0.9s"], ["42%", "1.02s"], ["70%", "1.14s"], ["90%", "0.9s"]]);
  // Kingdom's content policy refuses style attributes written as text.
  expect(written.mock.calls.filter(([name]) => name === "style")).toEqual([]);
});
