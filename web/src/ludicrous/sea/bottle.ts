// A message in a bottle on a playable sea strip, ported from the homepage's src/scripts/sea/bottle.ts: now and then a
// bottle surfaces in the near water with a ring of foam, rides the waves (behind their crests, so they wash over it)
// and drifts out of view with the water. Opened, it pops out of the water; whoever shows the strip unrolls its message
// (components/sea-strip.tsx). Once one is opened no more come that visit. It comes only while the strip moves.
//
// Its pictures are in the world, graded with the scene; what's pressed is `button`, a hit box kept over the bottle
// outside the strip's decorative layers, so a keyboard can open it too and a press on it never opens the game. The
// button is shown only while the bottle is afloat; if it goes with the focus on it, the focus goes to `home`. Each
// time one surfaces, `surfaced` is told (so its message can be made ready before it's opened).
import { scene } from "./scene";
import { bottleLayout, pct, seaSurface } from "./geometry";
import { bottleFrame, ease, type Travel } from "./motion";
import { readStored, writeStored } from "@/lib/stored";
import bottleURL from "./art/bottle.avif";
import foamURL from "./art/foam.avif";

export interface Bottle {
  /**
   * The strip's world as laid out: the part of it on screen (its left and right edges, world x), how many px a world
   * unit is, and where the world's origin is in the strip (px).
   */
  view(from: number, to: number, k: number, origin: { left: number; top: number }): void;
  /** One frame of a moving strip. */
  tick(dt: number, travel: Travel): void;
  /** Opens the bottle afloat: where it left the water (its middle, px across the strip). */
  open(): number | undefined;
  /** Out of the water at once (the strip stopped moving for good). */
  end(): void;
}

/** Whether a bottle was opened this visit: then no more come. */
const foundKey = "kingdom:bottle:found";
const between = ([lo, hi]: readonly [number, number]) => lo + Math.random() * (hi - lo);

/** The parts of a playable strip the bottle needs (see above). */
export interface BottleParts { button: HTMLButtonElement; home: HTMLElement; surfaced: () => void }

/** Floats bottles in `layer` (in the world, under the near waves) and keeps `button` over the one afloat. */
export function startBottle(layer: HTMLElement, { button, home, surfaced }: BottleParts): Bottle {
  const cfg = scene.bottle, { bottle: B, foam: F } = bottleLayout();
  const picture = (src: string, style: string) => {
    const img = document.createElement("img");
    Object.assign(img, { src, alt: "", className: "sea-bottle", decoding: "async" });
    img.setAttribute("style", `${style};opacity:0`);
    return img;
  };
  const foam = picture(foamURL, F.style), bottle = picture(bottleURL, B.style);
  layer.append(foam, bottle);
  button.hidden = true;

  // Waiting (s until the next is due), afloat (for `age` s, where it surfaced in water that had passed `from`), or
  // opened (`opened` s ago). `grow`: how much larger than its world size it's drawn (never under `smallest` px).
  let state: "waiting" | "afloat" | "opened" = "waiting", wait = between(cfg.first), age = 0, opened = 0, x0 = 0, from = 0;
  let span: [number, number] = [0, scene.world.w], k = 1, origin = { left: 0, top: 0 }, grow = 1;
  let found = readStored(() => sessionStorage, foundKey) === "1";

  const showButton = (shown: boolean) => {
    if (shown === !button.hidden) return;
    if (!shown && document.activeElement === button) home.focus();
    button.hidden = !shown;
  };
  const rest = () => {
    bottle.style.opacity = foam.style.opacity = "0";
    showButton(false);
    state = "waiting";
    wait = between(cfg.again);
  };

  return {
    view(left, right, px, at) {
      span = [left, right];
      k = px;
      origin = at;
      grow = Math.max(1, cfg.smallest / (B.w * px));
    },
    tick(dt, travel) {
      if (state === "waiting") {
        if (found || (wait -= dt) > 0) return;
        state = "afloat";
        age = 0;
        x0 = span[0] + between(cfg.at) * (span[1] - span[0]);
        from = travel.near;
        surfaced();
      }
      age += dt;
      if (state === "opened") opened += dt;
      const x = x0 + travel.near - from;
      if (x - B.w * grow > span[1] || (state === "opened" && opened > cfg.pop.time)) return rest();
      // Riding the felt water: its waterline on it, and it and its foam lying along the slope under it.
      const at = (u: number) => seaSurface(travel.near, u, "felt"), y = at(x), half = (B.w * grow) / 2;
      const slope = Math.atan2(at(x + half) - at(x - half), 2 * half) * (180 / Math.PI);
      const f = bottleFrame(age, state === "opened" ? opened : undefined);
      bottle.style.transform = `translate(${pct(x - B.anchor[0] * B.w, B.w)},${pct(y - B.anchor[1] * B.h - f.lift * B.h * grow, B.h)}) rotate(${(slope + f.rock).toFixed(2)}deg) scale(${(f.scale * grow).toFixed(3)})`;
      bottle.style.opacity = f.opacity.toFixed(3);
      foam.style.transform = `translate(${pct(x - F.w / 2, F.w)},${pct(y - F.h / 2, F.h)}) rotate(${slope.toFixed(2)}deg) scale(${(f.foam.scale * grow).toFixed(3)})`;
      foam.style.opacity = f.foam.opacity.toFixed(3);
      // The button over it once it's half out of the water, reaching a little round it.
      const afloat = state === "afloat" && ease(Math.min(1, age / cfg.rise)) >= 0.5;
      showButton(afloat);
      if (!afloat) return;
      const w = Math.max(B.w * grow * k * cfg.reach, cfg.least), h = Math.max(B.h * grow * k * cfg.reach, cfg.least);
      const cx = origin.left + x * k, cy = origin.top + (y - (B.anchor[1] - 0.5) * B.h * grow - f.lift * B.h * grow) * k;
      Object.assign(button.style, { width: `${w}px`, height: `${h}px`, transform: `translate(${cx - w / 2}px, ${cy - h / 2}px)` });
    },
    open() {
      if (state !== "afloat" || button.hidden) return undefined;
      state = "opened";
      opened = 0;
      found = true;
      writeStored(() => sessionStorage, foundKey, "1");
      showButton(false);
      const box = bottle.getBoundingClientRect(), strip = layer.closest(".sea-strip")!.getBoundingClientRect();
      return box.left + box.width / 2 - strip.left;
    },
    end() {
      if (state !== "waiting") rest();
    },
  };
}
