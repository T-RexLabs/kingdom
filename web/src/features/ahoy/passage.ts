// The way to Rexie Ahoy and back, between the sea strip and the game's dialog (rexie-ahoy.tsx plays it).
//
// In: Rexie leaps from the strip's bowsprit into his rowing boat on the water by the bow, and rows off to the right,
// out through the strip's edge; as he goes, the game fades in and he rows into it from its left edge (game.ts's
// arrive): exit right, enter left. Out: the game fades away.
//
// Neither plays with reduced motion: the dialog simply opens and closes.
import { rowing } from "./rowing";
import type { Hearing } from "./sound";

/** The way in, in s: the leap (and how high it arcs, a share of the strip's height); rowing out across the strip,
 *  gathering speed, over `row` s; the game fading in, `fade` s, from when he's `fadeFrom` of the way out (or as soon as
 *  the game is ready after that). A stroke of the oar takes `stroke` s, as in the game. */
const inward = { leap: 0.55, arc: 0.55, row: 1.5, fade: 0.45, fadeFrom: 0.8, stroke: 0.55 };
/** The way out: the game fades away over `fade` s. */
const outward = { fade: 0.3 };

/** Rexie's rowing doodle is drawn at twice his size, so he's this many of its units tall. His pose on the strip is
 *  drawn in its own units (its viewBox, as tall as that pose needs); he's the same size in both. */
const rowingFrame = rowing.height / 2;

type Box = { x: number; y: number; width: number };
const at = ({ x, y }: Box) => `translate(${x}px, ${y}px)`;

/**
 * The way in. `strip` is the sea strip pressed; `stage` the game's (hidden until it fades in); `ready` settles once the
 * game can be shown; `opening` is called as it starts to fade in (the game then rows him in). Rexie is away from the
 * strip's bowsprit from the leap on (the strip's `data-rexie-away`, cleared by whoever closes the game). Resolves once
 * the game is in; rejects if `signal` aborts (the game closed on the way), having cleared what it put on the page.
 */
export async function rowOut({ strip, stage, ready, opening, hear, signal }: {
  strip: HTMLElement; stage: HTMLElement; ready: Promise<unknown>; opening: () => void; hear: Hearing; signal: AbortSignal;
}) {
  const standing = strip.querySelector<HTMLElement>(".sea-rexie")!, ship = strip.querySelector<HTMLElement>(".sea-ship")!;
  const from = standing.getBoundingClientRect(), water = strip.getBoundingClientRect();
  // Over the page, graded as the strip's ship is for the time of day: Rexie in mid-leap, and his boat, which rows out
  // through the strip's edge (it's cut to the strip).
  const layer = document.createElement("div"), sea = document.createElement("div");
  layer.className = "ahoy-passage";
  layer.setAttribute("aria-hidden", "true");
  layer.style.filter = getComputedStyle(ship).filter;
  sea.className = "ahoy-passage-sea";
  Object.assign(sea.style, { left: `${water.left}px`, top: `${water.top}px`, width: `${water.width}px`, height: `${water.height}px` });
  layer.append(sea);
  stage.parentElement!.append(layer);
  const animations: Animation[] = [];
  let stroking = 0;
  signal.addEventListener("abort", () => {
    cancelAnimationFrame(stroking);
    for (const a of animations) a.cancel();
    layer.remove();
  }, { once: true });

  // His boat, waiting on the water just ahead of the bow, drawn at his size on the strip (in the strip's own box),
  // whichever pose he stood in there.
  const unit = from.height / standing.querySelector("svg")!.viewBox.baseVal.height;
  const height = rowingFrame * unit, width = (height * rowing.width) / rowing.height;
  const seat: Box = { x: from.left - water.left - width * 0.55, y: water.height * 0.86 - height * 0.78, width };
  const boat = document.createElement("img");
  Object.assign(boat, { src: rowing.frames[0], alt: "", className: "ahoy-boat" });
  boat.style.width = `${width}px`;
  boat.style.transform = at(seat);
  boat.style.visibility = "hidden";
  sea.append(boat);

  // The leap: a copy of him as he stands (his lines' weight with him), from the bowsprit to the boat's seat along an
  // arc, turning a little.
  strip.toggleAttribute("data-rexie-away", true);
  const flier = standing.cloneNode(true) as HTMLElement;
  flier.classList.add("ahoy-flier");
  flier.setAttribute("style", `--rx-weight:${getComputedStyle(standing).getPropertyValue("--rx-weight")};width:${from.width}px`);
  layer.append(flier);
  const lands = { x: water.left + seat.x + width * 0.28, y: water.top + seat.y - height * 0.12, width: from.width * 0.9 };
  const arc = Math.min(water.height * inward.arc, 90);
  const leap = flier.animate(Array.from({ length: 13 }, (_, i) => {
    const u = i / 12, k = u < 0.5 ? 2 * u * u : 1 - (-2 * u + 2) ** 2 / 2, lift = Math.sin(Math.PI * u);
    const x = from.left + (lands.x - from.left) * k, y = from.top + (lands.y - from.top) * k - lift * arc;
    return { transform: `translate(${x}px, ${y}px) rotate(${-lift * 14}deg)`, width: `${from.width + (lands.width - from.width) * k}px` };
  }), { duration: inward.leap * 1000, fill: "forwards" });
  animations.push(leap);
  await leap.finished;
  flier.remove();
  boat.style.removeProperty("visibility");
  hear.cue("surface");

  // Rowing out, stroke by stroke, gathering speed, through the strip's right edge; the game fades in as he goes (once
  // it's ready: he rows on out of sight till then).
  let gameReady = false, fading = false;
  void ready.finally(() => { gameReady = true; });
  const distance = water.width - seat.x, start = performance.now();
  await new Promise<void>((resolve, reject) => {
    signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    const row = (now: number) => {
      const s = (now - start) / 1000, u = Math.min(1, s / inward.row);
      boat.src = rowing.frames[Math.floor(((s / inward.stroke) % 1) * rowing.frames.length)];
      boat.style.transform = at({ ...seat, x: seat.x + distance * u * u, y: seat.y + Math.sin(s * 5) * height * 0.02 });
      if (!fading && gameReady && u >= inward.fadeFrom) {
        fading = true;
        resolve();
      }
      stroking = requestAnimationFrame(row);
    };
    stroking = requestAnimationFrame(row);
  });

  opening();
  const fade = stage.animate([{ opacity: 0 }, { opacity: 1 }], { duration: inward.fade * 1000, easing: "ease-out" });
  animations.push(fade);
  await fade.finished;
  cancelAnimationFrame(stroking);
  layer.remove();
}

/** The way out: the game (its whole dialog, `overlay`) fades away. */
export async function fadeAway(overlay: HTMLElement) {
  await overlay.animate([{ opacity: 1 }, { opacity: 0 }], { duration: outward.fade * 1000, easing: "ease", fill: "forwards" }).finished;
}
