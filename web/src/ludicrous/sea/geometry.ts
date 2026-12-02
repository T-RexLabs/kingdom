// Pure layout maths for the sea strip, ported from the homepage's src/scripts/sea/geometry.ts (the part the strip
// uses, in calm fair weather). No DOM access.
import { rexieDoodle, sprite, type FxName } from "./art";
import { scene } from "./scene";

const { world } = scene;

const round = (n: number) => Math.round(n * 1000) / 1000;

/** `v` as a percentage of `of`, for CSS. */
export const pct = (v: number, of: number) => `${round((v / of) * 100)}%`;

type Frame = { w: number; h: number };

/** A box as CSS, in percentages of the frame it is placed in (the world, or the ship's picture). */
const box = (x: number, y: number, w: number, h: number, frame: Frame = world) =>
  `left:${pct(x, frame.w)};top:${pct(y, frame.h)};width:${pct(w, frame.w)};height:${pct(h, frame.h)}`;

/**
 * A wave strip: copies of its tile side by side, from world x `from` to `to` (the strip's view), starting a tile to the
 * left so moving it right by up to a tile never uncovers the left edge; the tile is periodic, so that is the same
 * picture. `top` is where the strip's highest crest sits.
 */
export function seaStrip({ strip, scale, top }: { strip: "swells" | "waves-calm"; scale: number; top: number }, from = 0, to = world.w) {
  const s = sprite("sea", strip), tileW = s.tile.width * scale, h = s.h * scale;
  const y = top - Math.min(...s.profile.ys) * scale;
  const start = Math.floor(from / tileW) * tileW - tileW;
  const count = Math.ceil((to - start) / tileW) + 1;
  return { strip, scale, tileW, count, y, bottom: y + h, style: box(start, y, tileW * count, h) };
}

export type Strip = ReturnType<typeof seaStrip>;

/**
 * The wave strips over the whole world: the far swells and the calm near waves. The swells' bottom edge must sit behind
 * the near strip's fully opaque part, or it shows as a line.
 */
const layers = (() => {
  const swells = seaStrip(scene.sea.swells), near = seaStrip(scene.sea.near);
  const solid = near.y + sprite("sea", near.strip).solid * near.scale;
  if (solid + scene.sea.overlap > swells.bottom) throw new Error(`scene.sea: the swells end at y ${Math.round(swells.bottom)}, but the near waves are only fully opaque from y ${Math.round(solid)}`);
  return { swells, near };
})();
export const seaLayers = () => layers;

/**
 * The near strip's top edge as the hull feels it: the measured profile includes foam and spray, so it is averaged over
 * `scene.ship.feel` world units (wrapping round the tile). A hull floats on the water's mass, not on the foam tips.
 */
const felt = (() => {
  const { near } = layers, { profile: { step, ys } } = sprite("sea", near.strip), n = ys.length;
  const half = Math.max(1, Math.round(scene.ship.feel / 2 / near.scale / step));
  return ys.map((_, i) => {
    let sum = 0;
    for (let d = -half; d <= half; d++) sum += ys[(((i + d) % n) + n) % n];
    return sum / (2 * half + 1);
  });
})();

/** Which top edge to read: as `felt` by the hull, or as `drawn` (foam and all: where spray is thrown from). */
type Surface = "felt" | "drawn";

/**
 * The near sea's surface (world y) at world x, once its water has passed `passed` world units to the right (the ship
 * sails left). The profile is periodic over the tile, so any distance works.
 */
export function seaSurface(passed: number, x: number, surface: Surface): number {
  const { near } = layers, { tile, profile } = sprite("sea", near.strip), { step } = profile;
  const ys = surface === "felt" ? felt : profile.ys;
  const u = ((((x - passed) / near.scale) % tile.width) + tile.width) % tile.width;
  const i = Math.floor(u / step), next = i + 1 < ys.length ? ys[i + 1] : ys[0];
  const t = (u - i * step) / (Math.min((i + 1) * step, tile.width) - i * step);
  return near.y + (ys[i] + (next - ys[i]) * t) * near.scale;
}

const ship = sprite("ship", "ship-front");

export type Pose = { y: number; tilt: number };

/** A point in the ship's picture (its pixels) in the world, with the ship at a pose. */
function shipPoint([px, py]: readonly [number, number], { y, tilt }: Pose): [number, number] {
  const { x, scale } = scene.ship, keelX = (ship.keel.from + ship.keel.to) / 2;
  const dx = (px - keelX) * scale, dy = (py - ship.keel.y) * scale, cos = Math.cos(tilt), sin = Math.sin(tilt);
  return [x + keelX * scale + dx * cos - dy * sin, y + dx * sin + dy * cos];
}

/**
 * Points on the hull in the world (world units), with the ship at a pose over water that has travelled `passed`:
 * - `stemAtWater`: where the stem (the bow's front edge) meets the water, followed up from the keel to the first point
 *   above the surface; over the whole stem, its top;
 * - `waterOnBow`: how high the felt water stands on the stem (world units, up from the stem's middle): it climbs as the
 *   bow plunges or a crest runs into it;
 * - `troughUnder`: the lowest the water is (world y) between two world xs, so a long, rigid wash set on it never floats
 *   above a trough.
 */
export const hull = {
  waterOnBow(pose: Pose, passed: number): number {
    const { step, xs } = ship.stem, last = xs.length - 1, i = xs.length >> 1;
    const middle = shipPoint([xs[i], ship.keel.y - i * step], pose), top = shipPoint([xs[last], ship.keel.y - last * step], pose);
    // Over the whole stem (a big crest), the water's own height above its top: clamped there, the reading would follow
    // only the ship's tilt, and its wobbles would read as more crests.
    const over = seaSurface(passed, top[0], "felt");
    return middle[1] - (over < top[1] ? over : hull.stemAtWater(pose, passed, "felt")[1]);
  },
  troughUnder(x0: number, x1: number, passed: number): number {
    let low = -Infinity;
    const { step } = scene.spray.wash;
    for (let x = x0; x < x1 + step; x += step) low = Math.max(low, seaSurface(passed, Math.min(x, x1), "drawn"));
    return low;
  },
  stemAtWater(pose: Pose, passed: number, surface: Surface): [number, number] {
    const { step, xs } = ship.stem, points = xs.map((x, i) => shipPoint([x, ship.keel.y - i * step], pose));
    const above = ([x, y]: [number, number]) => seaSurface(passed, x, surface) - y;
    if (above(points[0]) >= 0) return points[0]; // the whole bow out of the water: it touches at its foot
    for (let i = 1; i < points.length; i++) {
      const out = above(points[i]);
      if (out < 0) continue;
      const [lo, hi] = [points[i - 1], points[i]], into = above(lo), k = into / (into - out);
      return [lo[0] + (hi[0] - lo[0]) * k, lo[1] + (hi[1] - lo[1]) * k];
    }
    return points[points.length - 1]; // the whole stem under water: its top, the crest in front hiding it
  },
};

/**
 * Where the ship rides: its keel's ends sit `draft` below the felt surface under them, which gives the keel's middle
 * (world y) and the tilt (radians; bow up is positive, clockwise like CSS `rotate`).
 */
export function shipPose(passed: number): Pose {
  const { x, scale, draft } = scene.ship;
  const bow = x + ship.keel.from * scale, stern = x + ship.keel.to * scale;
  const yBow = seaSurface(passed, bow, "felt"), yStern = seaSurface(passed, stern, "felt");
  return { y: (yBow + yStern) / 2 + draft, tilt: Math.atan2(yStern - yBow, stern - bow) };
}

/** The near sea's mean surface (world y). */
const seaLevel = (() => {
  const { near } = layers, { profile: { ys } } = sprite("sea", near.strip);
  return near.y + (ys.reduce((a, y) => a + y, 0) / ys.length) * near.scale;
})();

/**
 * The ship's box in the world, with its keel's middle on its rest (the sea's level plus the draft), and the transform
 * that moves it to a pose. One element holds the whole ship group, so a pose is one transform.
 */
export const shipLayout = (() => {
  const { x, scale, draft } = scene.ship, w = ship.w * scale, h = ship.h * scale;
  const rest = seaLevel + draft;
  const keelX = (ship.keel.from + ship.keel.to) / 2, top = rest - ship.keel.y * scale;
  const origin = `${pct(keelX, ship.w)} ${pct(ship.keel.y, ship.h)}`;
  const transform = ({ y, tilt }: Pose) => `translateY(${pct(y - rest, h)}) rotate(${round((tilt * 180) / Math.PI)}deg)`;
  return { middle: x + w / 2, style: `${box(x, top, w, h)};transform-origin:${origin}`, transform };
})();

export type RexiePose = keyof typeof rexieDoodle.poses;

/**
 * Rexie on the bowsprit in a pose, as a box in the ship's picture: his feet on its top edge at `scene.rexie.at`, his
 * lines weighted to the ship's pen (`weight`, multiplying the doodle's own).
 */
export function rexieLayout(pose: RexiePose) {
  const { height, at } = scene.rexie, p = rexieDoodle.poses[pose];
  const [vx, vy, vw, vh] = p.view, [[sx, sy]] = p.soles, u = height / rexieDoodle.frame;
  const weight = ship.ink / (rexieDoodle.line * u);
  const footX = (vw - (sx - vx)) * u, footY = (sy - vy) * u;
  const { tip, slope } = ship.bowsprit;
  const spar = tip[1] + slope * (at - tip[0]) - ship.ink / 2;
  const origin = `transform-origin:${pct(footX, vw * u)} ${pct(footY, vh * u)}`;
  return { weight, style: `${box(at - footX, spar - footY, vw * u, vh * u, ship)};${origin}` };
}

/** How many throws of spray can be in the air at once: each picture is in the strip that many times. */
export const sprayCopies = () => Math.ceil((scene.spray.wash.delay + scene.spray.life) / scene.spray.gap);

type SprayPicture = { name: FxName; w: number; h: number; anchor: readonly [number, number]; style: string; base?: number };

/**
 * The spray's pictures, each at its world size, boxed at the world's top left, with `anchor`: the point (fractions of
 * its box) spray.ts puts where it's thrown, and grows it about. A wash is anchored where its flat base starts, its tail
 * faded out along the base, and `base` is how much of that base shows (world units).
 */
export function sprayLayout(): SprayPicture[] {
  const { sheets, drops, wash, scale } = scene.spray;
  const one = (name: FxName, pictureScale: number, anchor: SprayPicture["anchor"] = [1, 1], mask = ""): SprayPicture => {
    const s = sprite("fx", name), k = pictureScale * scene.ship.scale, w = s.w * k, h = s.h * k;
    return { name, w, h, anchor, style: `${box(0, 0, w, h)};transform-origin:${anchor[0] * 100}% ${anchor[1] * 100}%${mask}` };
  };
  const washed = (name: FxName) => {
    const { w, h, feet, stance } = sprite("fx", name);
    if (!feet || !stance) throw new Error(`art.json has no base for fx/${name}`);
    const [from, to] = wash.fade.map((f) => (stance[0] + f * (stance[1] - stance[0])) / w);
    const mask = `;mask-image:linear-gradient(90deg,#000 ${from * 100}%,transparent ${to * 100}%)`;
    const picture = one(name, wash.scale, [stance[0] / w, feet[1] / h], mask);
    return { ...picture, base: (stance[1] - stance[0]) * wash.fade[1] * wash.scale * scene.ship.scale };
  };
  return [
    ...sheets.map((s) => one(s.sprite, scale, [scene.spray.root, 1])),
    one(drops.sprite, scale),
    ...wash.sizes.map((s) => washed(s.sprite)),
  ];
}

/**
 * The message in a bottle and its ring of foam (scene.bottle), at their world size with their boxes at the world's
 * origin: bottle.ts moves them, each about its `anchor` (shares of its box): the bottle's waterline, the foam's middle.
 */
export function bottleLayout() {
  const { width, sink, foam } = scene.bottle;
  const one = (name: "bottle" | "foam", w: number, anchor: readonly [number, number]) => {
    const s = sprite("fx", name), h = (w * s.h) / s.w;
    return { w, h, anchor, style: `${box(0, 0, w, h)};transform-origin:${anchor[0] * 100}% ${anchor[1] * 100}%` };
  };
  return { bottle: one("bottle", width, [0.5, 1 - sink]), foam: one("foam", width * foam.size, [0.5, 0.5]) };
}
