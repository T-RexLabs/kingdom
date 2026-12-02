// The main action's splash at Ludicrous: the homepage's crown of water rising behind the hovered or focused main action
// (a Button or a link styled as one) and its ring of foam spreading round the base, on the homepage's timings. One
// listener serves the whole document. A splash plays in a fixed layer whose mask has a hole the exact shape of the
// action, and of every other button (.ui-button) in its reach, rounded corners and all (black in a luminance mask), so the water
// never covers a control; nothing about the action itself changes.
import { sprite } from "./sea/art";
import crownURL from "./sea/art/crown.avif";
import ringURL from "./sea/art/ring.avif";

/**
 * The draft's geometry, in shares of the action's width (W) and height (H), and how far each picture grows at its
 * largest in ludicrous.css's keyframes (the crown widens to 1.12 and sinks 12% of its height; the ring spreads to 1.5),
 * so the layer always holds all of it.
 */
const ratio = (name: "crown" | "ring") => { const { w, h } = sprite("fx", name); return h / w; };
const crown = { width: 1.5, ratio: ratio("crown"), base: 0.3, grow: 1.12, sink: 0.12 }; // base 0.3 H up from the action's bottom
const ring = { width: 1.75, ratio: ratio("ring"), base: 1.04, grow: 1.5 }; // centred on the action's foot (1.04 H down)
/** How long a splash lasts (the ring's .3 s wait and 1.5 s spread), after which its layer goes. */
const life = 1800;

const playing = new WeakSet<Element>();

/** The main action under `target`, if it is one that splashes: enabled, in a Ludicrous scope, motion welcome. */
function mainAction(target: EventTarget | null): HTMLElement | undefined {
  if (!(target instanceof Element)) return undefined;
  const action = target.closest<HTMLElement>(".ui-button--default");
  if (!action || action.matches(":disabled, [aria-disabled='true']")) return undefined;
  if (action.closest("[data-ornamentation]")?.getAttribute("data-ornamentation") !== "ludicrous") return undefined;
  if (matchMedia("(prefers-reduced-motion: reduce), (forced-colors: active)").matches) return undefined;
  return action;
}

const picture = (src: string, cls: string, style: string) => {
  const img = document.createElement("img");
  Object.assign(img, { src, alt: "", className: cls, decoding: "async" });
  img.setAttribute("style", style);
  return img;
};

/** A control's shape, rounded corners and all, as a hole in a layer at `origin`; nothing if it is out of the layer's reach. */
function hole(control: HTMLElement, origin: { x: number; y: number }, box: { w: number; h: number }) {
  const { left, top, width, height } = control.getBoundingClientRect(), x = left - origin.x, y = top - origin.y;
  if (!width || !height || x > box.w || y > box.h || x + width < 0 || y + height < 0) return "";
  const radius = Math.min(parseFloat(getComputedStyle(control).borderTopLeftRadius) || 0, height / 2, width / 2);
  return `<rect x="${x}" y="${y}" width="${width}" height="${height}" rx="${radius}" fill="#000"/>`;
}

/** Plays one splash round `action`. */
function splash(action: HTMLElement) {
  const { left, top, width: W, height: H } = action.getBoundingClientRect();
  if (!W || !H) return;
  playing.add(action);
  // Both pictures, at rest, relative to the action's top left: the crown rising from behind it, the ring of foam round
  // its foot (the action's own hole hides the ring's top half). The ring grows from its centre, the crown from its base.
  const crownW = crown.width * W, crownH = crownW * crown.ratio, crownTop = H * (1 - crown.base) - crownH;
  const ringW = ring.width * W, ringH = ringW * ring.ratio, ringTop = H * ring.base - ringH / 2;
  // The layer reaches round either picture at its largest.
  const side = Math.max((crownW * crown.grow - W) / 2, (ringW * ring.grow - W) / 2);
  const above = Math.max(-crownTop, -(ringTop + ringH / 2 - (ringH * ring.grow) / 2));
  const below = Math.max(crownTop + crownH * (1 + crown.sink), ringTop + ringH / 2 + (ringH * ring.grow) / 2) - H;
  const box = { w: W + side * 2, h: above + H + below };
  const origin = { x: left - side, y: top - above };
  const holes = [...document.querySelectorAll<HTMLElement>(".ui-button")].map((control) => hole(control, origin, box)).join("");
  const mask = `<svg xmlns="http://www.w3.org/2000/svg" width="${box.w}" height="${box.h}"><rect width="100%" height="100%" fill="#fff"/>${holes}</svg>`;
  const layer = document.createElement("div");
  layer.className = "ui-splash";
  layer.setAttribute("aria-hidden", "true");
  layer.setAttribute("style", `left:${origin.x}px;top:${origin.y}px;width:${box.w}px;height:${box.h}px;mask-image:url("data:image/svg+xml,${encodeURIComponent(mask)}")`);
  layer.append(
    picture(crownURL, "ui-splash-crown", `left:${side + (W - crownW) / 2}px;width:${crownW}px;top:${above + crownTop}px`),
    picture(ringURL, "ui-splash-ring", `left:${side + (W - ringW) / 2}px;width:${ringW}px;top:${above + ringTop}px`),
  );
  document.body.append(layer);
  // Scrolling would leave a fixed splash behind the action it belongs to, and an action that goes (a card closing on
  // its click) would leave it splashing round nothing: either way it goes at once.
  const end = () => {
    layer.remove();
    playing.delete(action);
    removeEventListener("scroll", end, true);
    gone.disconnect();
    clearTimeout(timer);
  };
  const timer = setTimeout(end, life);
  addEventListener("scroll", end, { capture: true, passive: true });
  const gone = new MutationObserver(() => !action.isConnected && end());
  gone.observe(document.body, { childList: true, subtree: true });
}

/** Starts splashing main actions; returns how to stop. */
export function startSplashes(): () => void {
  const onEnter = (event: Event) => {
    const action = mainAction(event.target);
    // Both events bubble from the action's own children too: only coming to it from outside splashes.
    if (!action || playing.has(action)) return;
    const from = (event as MouseEvent | FocusEvent).relatedTarget;
    if (from instanceof Node && action.contains(from)) return;
    if (event.type === "focusin" && !action.matches(":focus-visible")) return;
    splash(action);
  };
  document.addEventListener("pointerover", onEnter);
  document.addEventListener("focusin", onEnter);
  return () => {
    document.removeEventListener("pointerover", onEnter);
    document.removeEventListener("focusin", onEnter);
  };
}
