import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fadeAway, rowOut } from "./passage";

// jsdom has no Web Animations: each animation is recorded and finishes at once.
const animated: { el: Element; frames: Keyframe[] }[] = [];
const hear = { cue: vi.fn(), weather: vi.fn(), underwater: vi.fn() };
beforeEach(() => {
  animated.length = 0;
  Element.prototype.animate = function (frames: Keyframe[]) {
    animated.push({ el: this, frames });
    return { finished: Promise.resolve(), cancel: vi.fn() } as unknown as Animation;
  };
  vi.spyOn(window, "requestAnimationFrame").mockImplementation((cb) => window.setTimeout(() => cb(performance.now()), 16));
  vi.spyOn(window, "cancelAnimationFrame").mockImplementation((id) => window.clearTimeout(id));
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  document.body.replaceChildren();
});

/** A sea strip with Rexie on the bowsprit (placed in it by percentages, as the strip places him), and the game's
 *  stage in its dialog. */
function scene() {
  const strip = document.createElement("div"), ship = document.createElement("div"), rexie = document.createElement("div");
  ship.className = "sea-ship";
  rexie.className = "sea-rexie";
  rexie.style.cssText = "left:12%;top:30%;width:4%;--rx-weight:1.4";
  rexie.innerHTML = '<svg viewBox="-8 -8 656 501.5"></svg>';
  rexie.getBoundingClientRect = () => new DOMRect(300, 60, 40, 40);
  strip.getBoundingClientRect = () => new DOMRect(200, 50, 1000, 150);
  ship.append(rexie);
  strip.append(ship);
  const panel = document.createElement("div"), stage = document.createElement("div");
  panel.append(stage);
  document.body.append(strip, panel);
  return { strip, stage };
}
const signal = () => new AbortController().signal;

describe("the way in", () => {
  it("has Rexie leap from where he stands into his boat, row out through the strip, and the game fade in", async () => {
    const { strip, stage } = scene(), opening = vi.fn();
    const going = rowOut({ strip, stage, ready: Promise.resolve(), opening, hear, signal: signal() });
    // The leap starts from where he stands on the screen, whatever placed him in the strip.
    await vi.waitFor(() => expect(document.querySelector(".ahoy-boat")).not.toBeNull());
    const flier = animated.find((a) => a.el.classList.contains("ahoy-flier"))!;
    const { style } = flier.el as HTMLElement;
    expect([style.getPropertyValue("--rx-weight"), style.width, style.left]).toEqual(["1.4", "40px", ""]);
    expect(flier.frames[0]).toMatchObject({ transform: "translate(300px, 60px) rotate(0deg)" });
    expect(strip).toHaveAttribute("data-rexie-away");
    // The boat rows in the strip's own box, cut to it.
    const sea = document.querySelector<HTMLElement>(".ahoy-passage-sea")!;
    expect([sea.style.left, sea.style.top, sea.style.width, sea.style.height]).toEqual(["200px", "50px", "1000px", "150px"]);
    await going;
    expect(hear.cue).toHaveBeenCalledWith("surface");
    expect(opening).toHaveBeenCalledOnce();
    expect(animated.find((a) => a.el === stage)!.frames).toEqual([{ opacity: 0 }, { opacity: 1 }]);
    expect(document.querySelector(".ahoy-passage")).toBeNull();
  });

  it("rows on out of sight until the game is ready", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
    const { strip, stage } = scene(), opening = vi.fn();
    let ready: () => void = () => {};
    const going = rowOut({ strip, stage, ready: new Promise<void>((r) => { ready = r; }), opening, hear, signal: signal() });
    await vi.advanceTimersByTimeAsync(5000);
    expect(opening).not.toHaveBeenCalled();
    ready();
    await vi.advanceTimersByTimeAsync(100);
    await going;
    expect(opening).toHaveBeenCalledOnce();
  });

  it("clears what it put on the page when the game closes on the way", async () => {
    const { strip, stage } = scene(), way = new AbortController();
    const going = rowOut({ strip, stage, ready: new Promise(() => {}), opening: vi.fn(), hear, signal: way.signal });
    await new Promise((r) => setTimeout(r, 100));
    way.abort();
    await expect(going).rejects.toBeDefined();
    expect(document.querySelector(".ahoy-passage")).toBeNull();
  });
});

it("gives him a boat his own size, whichever pose he stood in", async () => {
  const boatWidth = async (viewHeight: number) => {
    const { strip, stage } = scene(), rexie = strip.querySelector<HTMLElement>(".sea-rexie")!;
    // A taller pose (the proud one's sparkles) is drawn in a taller box, at the same scale.
    rexie.innerHTML = `<svg viewBox="-8 -8 656 ${viewHeight}"></svg>`;
    rexie.getBoundingClientRect = () => new DOMRect(300, 60, 40, (40 * viewHeight) / 501.5);
    const going = rowOut({ strip, stage, ready: Promise.resolve(), opening: vi.fn(), hear, signal: signal() });
    const boat = await vi.waitFor(() => document.querySelector<HTMLElement>(".ahoy-boat")!);
    const width = parseFloat(boat.style.width);
    await going;
    document.body.replaceChildren();
    return width;
  };
  const standing = await boatWidth(501.5);
  expect(standing).toBeGreaterThan(0);
  expect(await boatWidth(521.5)).toBeCloseTo(standing, 6);
});

it("fades the game away on the way out", async () => {
  const overlay = document.createElement("div");
  await fadeAway(overlay);
  expect(animated).toEqual([{ el: overlay, frames: [{ opacity: 1 }, { opacity: 0 }] }]);
});
