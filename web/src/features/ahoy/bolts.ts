// Lightning in Rexie Ahoy's storm: the homepage's bolts (its src/scripts/sea/bolts.ts and scene.lightning), pure, in
// the homepage's world units and seconds: jagged bolts from beyond the top of the sky to the horizon, and the timeline
// of one strike (two quick sky flashes, the bolt showing then fading). With a strike's two flashes 0.14 s apart, no
// second ever holds more than two flash starts, under WCAG 2.3.1's three.
import { sprite } from "@/ludicrous/sea/art";

/** The painted horizon's y (world units: the homepage's sky, which every sky shares). */
export const horizonY = sprite("sky", "day").horizon;

/**
 * A bolt starts `top` world units down (its clouds), `width` wide, in `segments` zigzags swinging up to `jitter` each
 * way, and is drawn `edge` wide in ink round its fill; a near strike's is `near` times as wide. A fork leaves its upper
 * half, reaching `fork.reach` of the way down from there in `fork.steps` of the zigzags, splaying to its full swing over
 * `fork.splay`, `fork.width` as wide. A strike: the sky flashes over each of `pulses` (s), `flash` at the brightest;
 * the bolt shows for `bolt` s, then fades over `fade`.
 */
export const lightning = {
  top: 260, above: 80, segments: 7, jitter: 120, width: 44, edge: 14, near: 1.3,
  fork: { reach: 0.4, splay: 300, steps: 1 / 3, jitter: 0.6, width: 0.55 },
  pulses: [[0, 0.08], [0.14, 0.2]], flash: 0.5, bolt: 0.2, fade: 0.25,
} as const;

type Point = [number, number];

/**
 * A zigzag from (x, top) down to `bottom` in `segments` steps, each swinging the other way by up to `jitter`, and
 * moving `drift` sideways each step on top (a fork heading away from the strike).
 */
function zigzag(x: number, top: number, bottom: number, segments: number, jitter: number, drift = 0): Point[] {
  const points: Point[] = [[x, top]];
  let side = Math.random() < 0.5 ? -1 : 1;
  for (let i = 1; i <= segments; i++) {
    x += side * jitter * (0.4 + 0.6 * Math.random()) + drift;
    side = -side;
    points.push([x, top + ((bottom - top) * i) / segments]);
  }
  return points;
}

/** A zigzag as a filled shape, `width` wide at its top and tapering to a point at its end. */
function shape(points: Point[], width: number): string {
  const n = points.length - 1, half = (i: number) => (width / 2) * (1 - i / n);
  const left = points.slice(0, -1).map(([x, y], i) => `${Math.round(x - half(i))} ${Math.round(y)}`);
  const right = points.slice(0, -1).map(([x, y], i) => `${Math.round(x + half(i))} ${Math.round(y)}`).reverse();
  const [tx, ty] = points[n];
  return `M${left.join("L")}L${Math.round(tx)} ${Math.round(ty)}L${right.join("L")}Z`;
}

/**
 * A fork leaving a bolt at (x, y), heading `side` (1 right, -1 left): thinner and shorter (lightning's `fork`).
 */
function fork([x, y]: Point, side: number): Point[] {
  const { segments, jitter, fork: { reach, splay, steps, jitter: swings } } = lightning;
  const long = (horizonY - y) * reach, swing = jitter * Math.min(1, long / splay);
  return zigzag(x, y, y + long, Math.ceil(segments * steps), swing * swings, swing * side);
}

/** Steps for a zigzag from `top` to `bottom`: as many for each unit of height as a full bolt's (`segments` from the
 *  clouds to the horizon), so a longer bolt takes more. */
const steps = (top: number, bottom: number) => Math.max(3, Math.round((lightning.segments * (bottom - top)) / (horizonY - lightning.top)));

/** A bolt from (x, top) down to `bottom`, with a fork from its upper half heading `side`, as an SVG path. */
export function boltDown(x: number, top: number, bottom: number, width: number, side: number): string {
  const n = steps(top, bottom), main = zigzag(x, top, bottom, n, lightning.jitter);
  const at = 1 + Math.floor(Math.random() * (n / 2));
  return shape(main, width) + shape(fork(main[at], side), width * lightning.fork.width * (1 - at / n));
}

const strikeLength = Math.max(lightning.pulses.at(-1)![1], lightning.bolt + lightning.fade);

/**
 * How bright the sky flash and the bolt are `s` seconds into a strike (0–1 of their peaks): each flash pulse rises and
 * falls once (a half sine); the bolt is fully there, then fades. Undefined once the strike is over.
 */
export function strikeFrame(s: number): { flash: number; bolt: number } | undefined {
  if (s < 0 || s > strikeLength) return undefined;
  const pulse = lightning.pulses.find(([a, b]) => s >= a && s <= b);
  const flash = pulse ? Math.sin((Math.PI * (s - pulse[0])) / (pulse[1] - pulse[0])) : 0;
  const bolt = s <= lightning.bolt ? 1 : Math.max(0, 1 - (s - lightning.bolt) / lightning.fade);
  return { flash, bolt };
}
