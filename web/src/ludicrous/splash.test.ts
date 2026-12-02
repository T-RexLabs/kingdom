import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { startSplashes } from "./splash";

let stop: () => void;
beforeEach(() => { stop = startSplashes(); });
afterEach(() => { stop(); document.body.replaceChildren(); vi.useRealTimers(); vi.restoreAllMocks(); });

/** A main action (or another kind) inside a scope at `level`, laid out 120 × 36 px with rounded ends. */
function action(level: string, html = `<button class="ui-button ui-button--default" style="border-top-left-radius:18px">New Mission</button>`) {
  const scope = document.createElement("div");
  scope.dataset.ornamentation = level;
  scope.innerHTML = html;
  document.body.append(scope);
  const el = scope.firstElementChild as HTMLElement;
  el.getBoundingClientRect = () => ({ left: 200, top: 100, width: 120, height: 36, right: 320, bottom: 136, x: 200, y: 100, toJSON() {} });
  return el;
}
const hover = (el: Element) => el.dispatchEvent(new MouseEvent("pointerover", { bubbles: true }));

it("splashes round a main action at Ludicrous, with a hole the action's own shape", () => {
  hover(action("ludicrous"));
  const layers = document.querySelectorAll<HTMLElement>(".ui-splash");
  expect(layers).toHaveLength(1);
  expect(layers[0]).toHaveAttribute("aria-hidden", "true");
  const mask = decodeURIComponent(layers[0].style.maskImage);
  expect(mask).toContain('width="120" height="36" rx="18"');
  expect(layers[0].querySelectorAll(".ui-splash-crown, .ui-splash-ring")).toHaveLength(2);
});

it("cuts round the buttons beside the action too, so the water never covers a control", () => {
  const main = action("ludicrous");
  const near = document.createElement("button"), far = document.createElement("button");
  for (const [el, left] of [[near, 100], [far, 900]] as const) {
    el.className = "ui-button ui-button--outline";
    el.style.borderTopLeftRadius = "18px";
    el.getBoundingClientRect = () => ({ left, top: 100, width: 88, height: 36, right: left + 88, bottom: 136, x: left, y: 100, toJSON() {} });
    main.parentElement!.append(el);
  }
  hover(main);
  const mask = decodeURIComponent(document.querySelector<HTMLElement>(".ui-splash")!.style.maskImage);
  expect(mask).toContain('width="88" height="36" rx="18"');
  expect(mask.match(/<rect x=/g)).toHaveLength(2);
});

it("holds the ring and crown whole at their largest, so the layer's edge never cuts them", () => {
  hover(action("ludicrous"));
  const layer = document.querySelector<HTMLElement>(".ui-splash")!;
  const px = (el: HTMLElement, key: "left" | "top" | "width" | "height") => parseFloat(el.style[key]);
  for (const [cls, grow] of [[".ui-splash-ring", 1.5], [".ui-splash-crown", 1.12]] as const) {
    const img = layer.querySelector<HTMLElement>(cls)!, mid = px(img, "left") + px(img, "width") / 2;
    expect(mid - (px(img, "width") * grow) / 2).toBeGreaterThanOrEqual(-0.01);
    expect(mid + (px(img, "width") * grow) / 2).toBeLessThanOrEqual(px(layer, "width") + 0.01);
    expect(px(img, "top")).toBeGreaterThanOrEqual(-0.01);
  }
});

it("splashes links styled as the main action too, once per entry", () => {
  const link = action("ludicrous", `<a class="ui-button ui-button--default" href="/new"><span>New Mission</span></a>`);
  hover(link.firstElementChild!);
  hover(link);
  expect(document.querySelectorAll(".ui-splash")).toHaveLength(1);
});

it("leaves other levels, other kinds of button and disabled actions still", () => {
  hover(action("high"));
  hover(action("ludicrous", `<button class="ui-button ui-button--outline">Plan Work</button>`));
  hover(action("ludicrous", `<button class="ui-button ui-button--default" disabled>New Mission</button>`));
  expect(document.querySelector(".ui-splash")).toBeNull();
});

it("splashes on keyboard focus, not on a click's focus", () => {
  const main = action("ludicrous");
  const visible = vi.spyOn(main, "matches");
  visible.mockImplementation((selector) => selector === ":focus-visible" ? false : Element.prototype.matches.call(main, selector));
  main.dispatchEvent(new FocusEvent("focusin", { bubbles: true }));
  expect(document.querySelectorAll(".ui-splash")).toHaveLength(0);
  visible.mockImplementation((selector) => selector === ":focus-visible" ? true : Element.prototype.matches.call(main, selector));
  main.dispatchEvent(new FocusEvent("focusin", { bubbles: true }));
  expect(document.querySelectorAll(".ui-splash")).toHaveLength(1);
});

it("clears its layer when the splash is over, or at once on scroll, and can splash again after", () => {
  vi.useFakeTimers();
  const main = action("ludicrous");
  hover(main);
  vi.advanceTimersByTime(1799);
  expect(document.querySelectorAll(".ui-splash")).toHaveLength(1);
  vi.advanceTimersByTime(1);
  expect(document.querySelectorAll(".ui-splash")).toHaveLength(0);
  hover(main);
  document.dispatchEvent(new Event("scroll"));
  expect(document.querySelectorAll(".ui-splash")).toHaveLength(0);
  hover(main);
  expect(document.querySelectorAll(".ui-splash")).toHaveLength(1);
});

it("clears its layer at once when its action goes (a card closing on its click)", async () => {
  const main = action("ludicrous");
  hover(main);
  expect(document.querySelectorAll(".ui-splash")).toHaveLength(1);
  main.remove();
  await Promise.resolve(); // mutation observers are told at the end of the task's microtasks
  expect(document.querySelectorAll(".ui-splash")).toHaveLength(0);
});

it("doesn't splash with reduced motion or in forced colours", () => {
  vi.spyOn(window, "matchMedia").mockImplementation((query) => ({ matches: query.includes("reduce"), media: query }) as MediaQueryList);
  hover(action("ludicrous"));
  expect(document.querySelectorAll(".ui-splash")).toHaveLength(0);
});
