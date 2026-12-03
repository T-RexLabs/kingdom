// The sea strip's layout: the homepage's own numbers (its src/scripts/sea/scene.ts), in world units, for the part of
// its Living Sea the strip shows: the swells, the calm near waves, the ship riding them, Rexie on the bowsprit, the
// bow's spray and the gulls, always in fair weather. The world is the homepage sky's size.
import { sprite } from "./art";
import { weather } from "./weather";

const sky = sprite("sky", "day");
const { horizon } = sky;

/**
 * The ship (the homepage's W-11, cut into ship-back and ship-front). `x` is its picture's left edge. Its keel rides the
 * near waves, sunk `draft` below their surface so the waves cover the foot of the hull; it feels the surface averaged
 * over `feel` world units, so it rides the swell and not the foam.
 */
const ship = { x: 810, scale: 0.62, draft: 75, feel: 160 };
const { extent } = sprite("ship", "ship-front");
const bow = ship.x + extent.from * ship.scale;

export const scene = {
  world: { w: sky.w, h: sky.h },
  /** The painted horizon (the homepage's pipeline aligns every sky to it). */
  horizon,
  /** Longest step the strip's clock takes in one frame (s), so a stall or a resumed tab never jumps it. */
  maxStep: 0.05,
  /** The band of the world the strip shows (world units): from above the mast tops to just under the waterline. */
  band: { top: 560, bottom: 1760 },
  ship,
  sea: {
    /** How far (world units) the near waves' fully opaque part tucks under the swells, so no seam opens between them. */
    overlap: 12,
    swells: { strip: "swells", scale: 0.36, top: horizon + 42 },
    near: { strip: "waves-calm", scale: 0.7, top: 1590 },
  } as const,
  /**
   * Fair weather's sea: how fast the near waves and the swells pass (weather.ts), and the ship's own gentle rise and fall
   * on top of riding the waves (`bob` world units, over `bobPeriod` s).
   */
  fair: { near: weather.fair.near, swells: weather.fair.swells, bob: 4, bobPeriod: 5.5 },
  /**
   * The bow's spray (the homepage's FX-01, FX-02): whenever the water climbs the bow by a sheet's `from` (world units),
   * that sheet and the drops are thrown from where the stem meets the water, and a wash `delay` s later streams back
   * along the hull, sized by how far the water climbed. See the homepage's scene.spray for each number's story.
   */
  spray: {
    scale: 0.55,
    sheets: [{ sprite: "spray-large", from: 160 }, { sprite: "spray-medium", from: 45 }, { sprite: "spray-small", from: 20 }],
    drops: { sprite: "droplets", size: 0.45, throw: [-220, -380], gravity: 1100, fadeFrom: 0.6 },
    wash: {
      sizes: [{ sprite: "wash-large", from: 180 }, { sprite: "wash-medium", from: 100 }, { sprite: "wash-small", from: 30 }],
      scale: 0.5, fade: [0.2, 0.45], step: 20, delay: 0.08, grow: 0.3, sink: 20,
    },
    root: 0.8, drift: 0.25,
    rise: 0.22, hang: 0.18, life: 1, fall: 220, grow: [0.5, 1, 1.08], appear: 0.06,
    window: 0.15, look: 2, least: 0.6, gap: 1.2, vary: 0.15,
  } as const,
  /** Rexie on the bowsprit: `height` world units tall, his feet `at` this x along the bowsprit (ship pixels). */
  rexie: { height: 320, at: 500 },
  /** A few gulls circling over the bow (the flock's box), lower than the homepage's so the strip shows them. */
  gulls: { box: [bow + 60, 600, 420, 260] as const },
  /**
   * A message in a bottle (bottle.ts), the homepage's scene.interact.bottle on a playable strip: `first` s after the
   * strip starts moving (a random time in the range; `again` after one drifts away unopened) it surfaces over `rise` s
   * in the near water, `at` (shares of the strip's width from its left: ahead of the ship's wake, with room to drift),
   * `width` world units long (never under `smallest` CSS px), its waterline `sink` of its height below the water's felt
   * surface. It rides the water, lying along the waves' slope and rocking `rock.angle`° about it every `rock.period` s,
   * in a ring of foam `foam.size` times its length (spreading from `foam.from` as it surfaces, breathing
   * `foam.breathe` with the rock), and drifts out of view with the water. Its button reaches `reach` times its
   * half-size (at least `least` px) round it. Opened, over `pop.time` s it hops `pop.hop` of its height (by `pop.peak`
   * of that time, then on as it fades), swelling and then shrinking (`pop.swell`).
   */
  bottle: {
    first: [40, 90], again: [40, 90], rise: 1.4, at: [0.45, 0.7], width: 150, smallest: 40, sink: 0.3,
    rock: { angle: 3, period: 3.7 }, foam: { size: 1.7, from: 0.55, breathe: 0.04, opacity: 0.9 },
    reach: 1.5, least: 24, pop: { time: 0.6, peak: 0.4, hop: [0.45, 0.7], swell: [1.12, 0.6] },
  } as const,
};
