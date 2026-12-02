import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { scene } from "./scene";
import { startBottle, type Bottle } from "./bottle";
import { advance, still, type Travel } from "./motion";

let layer: HTMLElement, button: HTMLButtonElement, home: HTMLButtonElement, bottle: Bottle, travel: Travel;
const surfaced = vi.fn();

beforeEach(() => {
  sessionStorage.clear();
  // Every wait and place at the start of its range.
  vi.spyOn(Math, "random").mockReturnValue(0);
  const strip = document.createElement("div");
  strip.className = "sea-strip";
  layer = document.createElement("div");
  button = document.createElement("button");
  home = document.createElement("button");
  strip.append(layer);
  document.body.append(strip, button, home);
  travel = still;
  surfaced.mockClear();
});
afterEach(() => {
  vi.restoreAllMocks();
  document.body.replaceChildren();
});

const start = () => {
  bottle = startBottle(layer, { button, home, surfaced });
  bottle.view(0, 8000, 0.125, { left: 0, top: -70 });
};
/** The strip moving for `s` seconds, a frame at a time. */
function sail(s: number) {
  for (let t = 0; t < s; t += scene.maxStep) {
    travel = advance(travel, scene.maxStep);
    bottle.tick(scene.maxStep, travel);
  }
}
/** The foam and the bottle. */
const pictures = () => [...layer.querySelectorAll<HTMLImageElement>(".sea-bottle")];

it("surfaces after a while, and is pressable once it's half out of the water", () => {
  start();
  expect(pictures()).toHaveLength(2);
  expect(button.hidden).toBe(true);
  sail(scene.bottle.first[0] - 1);
  expect(pictures().every((p) => p.style.opacity === "0")).toBe(true);
  expect(surfaced).not.toHaveBeenCalled();
  sail(1 + scene.bottle.rise * 0.2);
  expect(surfaced).toHaveBeenCalledOnce();
  expect(Number(pictures()[1].style.opacity)).toBeGreaterThan(0);
  expect(button.hidden).toBe(true);
  sail(scene.bottle.rise);
  expect(button.hidden).toBe(false);
  // The button reaches round the bottle, never smaller than a finger's press.
  expect(parseFloat(button.style.width)).toBeGreaterThanOrEqual(scene.bottle.least);
});

it("opens once, pops out of the water, and brings no more that visit", () => {
  start();
  expect(bottle.open()).toBeUndefined();
  sail(scene.bottle.first[0] + scene.bottle.rise * 2);
  button.focus();
  expect(bottle.open()).toEqual(expect.any(Number));
  // Opened, its button goes, and the focus with it to the strip's own.
  expect(button.hidden).toBe(true);
  expect(document.activeElement).toBe(home);
  expect(bottle.open()).toBeUndefined();
  sail(scene.bottle.pop.time + scene.bottle.again[1] + scene.bottle.rise * 2);
  expect(pictures().every((p) => p.style.opacity === "0")).toBe(true);
  expect(button.hidden).toBe(true);
  // Nor in another strip on another page, that visit.
  layer.replaceChildren();
  start();
  sail(scene.bottle.first[1] + scene.bottle.rise * 2);
  expect(button.hidden).toBe(true);
});

it("drifts out of view with the water, unopened, and another comes later", () => {
  start();
  sail(scene.bottle.first[0] + scene.bottle.rise * 2);
  expect(button.hidden).toBe(false);
  button.focus();
  // Across the rest of the strip at the near water's pace (and a little more).
  sail((8000 * (1 - scene.bottle.at[0])) / scene.fair.near + 5);
  expect(button.hidden).toBe(true);
  expect(document.activeElement).toBe(home);
  sail(scene.bottle.again[0] + scene.bottle.rise * 2);
  expect(button.hidden).toBe(false);
});

it("goes at once when the strip stops moving for good", () => {
  start();
  sail(scene.bottle.first[0] + scene.bottle.rise * 2);
  bottle.end();
  expect(button.hidden).toBe(true);
  expect(pictures().every((p) => p.style.opacity === "0")).toBe(true);
});
