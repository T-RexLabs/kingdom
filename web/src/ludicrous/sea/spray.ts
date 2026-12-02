// The bow's spray, ported from the homepage's src/scripts/sea/spray.ts (silent here): whenever the water climbs the bow
// hard (it plunges, or a crest runs into it), a sheet of spray and drops are thrown from where the bow meets the water
// and a wash streams back along the hull; sized by how far the water climbed, then falling back into the sea as it
// drifts aft. The water on the bow is followed a moment ahead, so the spray stands tallest just as the water does.
import { scene } from "./scene";
import { advance, dropsFrame, sheetFrame, shipFrame, washFrame, type Travel } from "./motion";
import { hull, pct, sprayLayout, type Pose } from "./geometry";
import type { FxName } from "./art";

export interface Spray {
  /** The loop (re)starts: what it saw of the bow before is stale. */
  start(): void;
  /** One frame at this travel: see the water on the bow peak ahead, throw spray as hard as it climbed, move what's in the air. */
  tick(dt: number, travel: Travel): void;
  /** Take all spray out of the air at once. */
  end(): void;
}

/**
 * Finds the peaks of the water on the bow, ahead of time: fed how high it stands (world units) `rise` + `window` s
 * ahead each frame, it returns how far the water climbed on the frame it sees it peak, else undefined. Every point that
 * has come `window` old since the last frame is checked, so a slow frame can't skip a peak.
 */
function peaks() {
  const { window, look, gap, sheets } = scene.spray, seen: { at: number; y: number }[] = [];
  const dip = Math.min(...sheets.map((s) => s.from)); // the smallest climb any sheet is thrown for
  let clock = 0, since = Infinity, checked = 0;
  return {
    reset() {
      seen.length = 0;
    },
    next(dt: number, y: number): number | undefined {
      clock += dt;
      since += dt;
      seen.push({ at: clock, y });
      while (seen[0].at < clock - window - look) seen.shift();
      const from = checked, ripe = (checked = clock - window);
      if (since < gap) return undefined; // too soon after the last throw: what ripens now is let go
      // The points that came `window` old this frame, oldest first. A peak: nothing within `window` either side of it
      // is higher, and it stands `dip` (the smallest sheet's `from`) above the lowest of the `look` s before.
      for (const peak of seen) {
        if (peak.at <= from) continue;
        if (peak.at > ripe) break;
        let low = Infinity, higher = false;
        for (const p of seen) {
          if (p.at < peak.at) low = Math.min(low, p.y);
          if (Math.abs(p.at - peak.at) <= window && p.y > peak.y) higher = true;
        }
        if (higher || peak.y - low < dip) continue;
        since = 0;
        return peak.y - low;
      }
      return undefined;
    },
  };
}

/**
 * One throw in the air: its picture and that picture's world size and anchor (see sprayLayout), where it was thrown
 * (world units, and how far the near water had travelled then), its picture's `scale`, `reach` (how far it moves: the
 * throw's size) and its age (s; below 0 while it waits to be thrown).
 */
type Throw = {
  el: HTMLElement; kind: "sheet" | "drops" | "wash"; w: number; h: number; anchor: readonly [number, number];
  x: number; y: number; near: number; scale: number; reach: number; age: number;
};

/** Throws spray with the pictures in `pictures` (each `[data-splash]` copy, from sprayLayout). */
export function startSpray(pictures: Iterable<HTMLElement>): Spray {
  const { sheets, drops, wash, least, vary, rise, window, drift } = scene.spray, climbs = peaks();
  const layout = sprayLayout(), boxes = new Map(layout.map(({ name, w, h, anchor }) => [name, { w, h, anchor }]));
  const bases = new Map<FxName, number>(); // how much of each wash's base shows
  for (const { name, base } of layout) if (base !== undefined) bases.set(name, base);
  /** The first of a list of sizes (largest first) whose `from` the water's climb (world units) reaches. */
  const pick = <T extends { from: number }>(sizes: readonly T[], climbed: number) => sizes.find((s) => climbed >= s.from);
  const free = new Map<FxName, HTMLElement[]>(), flying: Throw[] = []; // each picture's copies not in the air
  for (const el of pictures) {
    const name = el.dataset.splash as FxName;
    free.set(name, [...(free.get(name) ?? []), el]);
  }

  const land = (one: Throw) => {
    one.el.style.opacity = "0";
    free.get(one.el.dataset.splash as FxName)!.push(one.el);
  };
  const fling = (kind: Throw["kind"], name: FxName, [x, y]: [number, number], near: number, scale: number, reach: number, age = 0) => {
    const el = free.get(name)?.pop();
    if (!el) return; // every copy already in the air
    const { w, h, anchor } = boxes.get(name)!;
    flying.push({ el, kind, w, h, anchor, x, y, near, scale, reach, age });
  };
  const jitter = () => 1 + vary * (2 * Math.random() - 1);

  /**
   * Where a throw is now against where it was thrown (world units) and its scale and opacity: a sheet falls back into
   * the water, the drops fly on their arc, a wash sinks in; a smaller throw moves less. Undefined once it's over.
   */
  const frame = ({ kind, age, scale, reach }: Throw) => {
    if (kind === "sheet") {
      const f = sheetFrame(age);
      return f && { x: 0, y: f.fall * reach, scale: scale * f.scale, opacity: f.opacity };
    }
    if (kind === "wash") {
      const f = washFrame(age);
      return f && { x: 0, y: f.sink * reach, scale: scale * f.scale, opacity: f.opacity };
    }
    const f = dropsFrame(age);
    return f && { x: f.x * reach, y: f.y * reach, scale, opacity: f.opacity };
  };

  /** Throws where the stem meets the water (as drawn): a sheet and the drops, and a wash a beat later, picked and sized by how far the water climbed. */
  const thrown = (sheet: (typeof sheets)[number], pose: Pose, near: number, climbed: number) => {
    const size = (least + (1 - least) * Math.min((climbed - sheet.from) / sheet.from, 1)) * jitter();
    const at = hull.stemAtWater(pose, near, "drawn");
    fling("sheet", sheet.sprite, at, near, size, size);
    fling("drops", drops.sprite, at, near, size * drops.size * jitter(), size);
    const washSize = pick(wash.sizes, climbed);
    if (washSize) {
      // Set on the lowest water under the base it shows, from the stem back along the hull.
      const long = bases.get(washSize.sprite)! * size, water = hull.troughUnder(at[0], at[0] + long, near);
      fling("wash", washSize.sprite, [at[0], water], near, size, size, -wash.delay);
    }
  };

  return {
    start() {
      climbs.reset();
    },
    tick(dt, travel) {
      const { near } = travel, later = advance(travel, rise + window);
      const climbed = climbs.next(dt, hull.waterOnBow(shipFrame(later), later.near));
      if (climbed !== undefined) thrown(pick(sheets, climbed)!, shipFrame(travel), near, climbed); // peaks() only sees climbs a sheet takes
      for (let i = flying.length - 1; i >= 0; i--) {
        const one = flying[i];
        one.age += dt;
        if (one.age < 0) continue;
        const f = frame(one);
        if (!f) {
          land(one);
          flying.splice(i, 1);
          continue;
        }
        // Drifting back from where it was thrown: a wash with the water it hit, the sheet and the drops slower.
        const { w, h, anchor: [ax, ay] } = one, carried = (near - one.near) * (one.kind === "wash" ? 1 : drift);
        const x = one.x + carried + f.x, y = one.y + f.y;
        one.el.style.transform = `translate(${pct(x - ax * w, w)},${pct(y - ay * h, h)}) scale(${f.scale.toFixed(3)})`;
        one.el.style.opacity = String(f.opacity);
      }
    },
    end() {
      flying.splice(0).forEach(land);
    },
  };
}
