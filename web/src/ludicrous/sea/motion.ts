// The sea strip in motion, ported from the homepage's src/scripts/sea/motion.ts: pure maths from how far each layer has
// travelled to its transform, with no DOM access. Zero travel is the still frame, so starting the loop causes no jump.
// Every transform is a percentage of the element's own box, so it scales with the strip without measuring anything.
// The ship sails left (its bow), so the water passes by to the right.
import { scene } from "./scene";
import { pct, shipPose, type Pose, type Strip } from "./geometry";

const mod = (a: number, n: number) => ((a % n) + n) % n;

/** How far each layer has passed by (world units, rightwards), and the ship's bob's phase (turns). */
export type Travel = { near: number; swells: number; bob: number };

export const still: Travel = { near: 0, swells: 0, bob: 0 };

/** The travel after `dt` seconds of fair weather. */
export function advance(t: Travel, dt: number): Travel {
  const { near, swells, bobPeriod } = scene.fair;
  return { near: t.near + near * dt, swells: t.swells + swells * dt, bob: t.bob + dt / bobPeriod };
}

/** A strip whose water has passed `passed` world units to the right: its row moves right, mod one tile. */
export function stripTransform(strip: Strip, passed: number): string {
  return `translateX(${pct(mod(passed, strip.tileW), strip.tileW * strip.count)})`;
}

/** The ship's pose for a travel: riding the waves, with its own gentle bob. Spray also asks for it a moment ahead. */
export function shipFrame(t: Travel): Pose {
  const pose = shipPose(t.near);
  return { y: pose.y + scene.fair.bob * Math.sin(2 * Math.PI * t.bob), tilt: pose.tilt };
}

/**
 * Where a sheet or a wash is in its life `s` seconds after it's thrown: `up`, how far it has risen (0–1, eased out over
 * `rise`); `down`, how far it has gone back into the water since it stopped hanging (0–1); and `shown`, how far it has
 * come in (over `appear`). Undefined once it's over.
 */
function phases(s: number) {
  const { rise, hang, life, appear } = scene.spray;
  if (s > life) return undefined;
  const up = 1 - (1 - Math.min(s / rise, 1)) ** 2;
  const down = Math.max(0, (s - rise - hang) / (life - rise - hang));
  return { up, down, shown: Math.min(1, s / appear) };
}

/**
 * A sheet of spray `s` seconds after it's thrown, at full size: its scale about its root (growing as it rises,
 * spreading a little as it falls), how far it has fallen (world units, gathering speed) and its opacity (solid while it
 * rises, hangs and starts to fall; gone as it sinks behind the near waves). Undefined once it's over.
 */
export function sheetFrame(s: number): { scale: number; fall: number; opacity: number } | undefined {
  const { fall, grow: [from, risen, spread] } = scene.spray, p = phases(s);
  if (!p) return undefined;
  const { up, down, shown } = p;
  return { scale: from + (risen - from) * up + (spread - risen) * down, fall: fall * down * down, opacity: shown * (1 - down * down) };
}

/**
 * A wash of spray `s` seconds after it's thrown, at full size: its scale about where its base starts, how far it has
 * sunk into the water (world units) and its opacity (fading fast as it sinks). Undefined once it's over.
 */
export function washFrame(s: number): { scale: number; sink: number; opacity: number } | undefined {
  const { grow, sink } = scene.spray.wash, p = phases(s);
  return p && { scale: grow + (1 - grow) * p.up, sink: sink * p.down, opacity: p.shown * (1 - p.down) ** 2 };
}

/** The thrown drops `s` seconds on, at full size: how far they've flown from the stem (world units) and their opacity. */
export function dropsFrame(s: number): { x: number; y: number; opacity: number } | undefined {
  const { life, appear, drops: { throw: [vx, vy], gravity, fadeFrom } } = scene.spray;
  if (s > life) return undefined;
  const fade = Math.max(0, (s - life * fadeFrom) / (life * (1 - fadeFrom)));
  return { x: vx * s, y: vy * s + (gravity * s * s) / 2, opacity: Math.min(1, s / appear) * (1 - fade) };
}

/** Eased in and out, 0–1. */
export const ease = (p: number) => 0.5 - Math.cos(Math.PI * p) / 2;

/**
 * The message in a bottle `age` s after it began to surface, and `opened` s after it was opened, if it was
 * (scene.bottle): how far it has risen out of the water (`lift`, shares of its height; below 0 still under), its rock
 * about the waves' slope (degrees), its scale and opacity, and its ring of foam's scale and opacity.
 */
export function bottleFrame(age: number, opened?: number) {
  const { rise, rock, foam, pop } = scene.bottle;
  const up = ease(Math.min(1, age / rise)), p = opened === undefined ? 0 : Math.min(1, opened / pop.time);
  const rising = ease(Math.min(1, p / pop.peak)), falling = ease(Math.max(0, (p - pop.peak) / (1 - pop.peak)));
  const beat = Math.sin((2 * Math.PI * age) / rock.period);
  return {
    lift: pop.hop[0] * rising + (pop.hop[1] - pop.hop[0]) * falling - (1 - up),
    rock: rock.angle * beat,
    scale: 1 + (pop.swell[0] - 1) * rising + (pop.swell[1] - pop.swell[0]) * falling,
    opacity: up * (1 - falling),
    foam: { scale: foam.from + (1 - foam.from) * up + foam.breathe * beat, opacity: foam.opacity * up * (1 - ease(p)) },
  };
}
