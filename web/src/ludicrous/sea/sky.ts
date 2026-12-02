// Where the sea strip's sky picture goes: the homepage's painted sky for the time of day, placed by its sun or moon.
// The strip is far wider than the homepage's world, so the picture is scaled up a little (never past `scale` times the
// scene, so its sun, moon and clouds keep their size beside the ship), set so its sun or moon sits over the open water
// on the right, and continued leftwards, on wide strips, with mirrored copies of its calm left part. Pure maths, in the
// strip's pixels.
import { sprite } from "./art";
import { scene } from "./scene";
import { seaLayers } from "./geometry";
import type { Time } from "@/theme/time-of-day";

/**
 * Each painting's outlined clouds (shares of its width and height: left, right, top, bottom, measured with a small
 * margin). The strip's top edge never cuts through one; soft, unlined streaks may be cut.
 */
export const clouds: Record<Time, readonly (readonly [number, number, number, number])[]> = {
  day: [[0.40, 0.63, 0.13, 0.26], [0.47, 0.66, 0.38, 0.48], [0.84, 0.99, 0.23, 0.33], [0.80, 0.93, 0.54, 0.62]],
  dusk: [[0.42, 0.66, 0.18, 0.31], [0.49, 0.68, 0.41, 0.51], [0.83, 0.99, 0.32, 0.42]],
  night: [[0.41, 0.63, 0.15, 0.25], [0.50, 0.68, 0.42, 0.50], [0.85, 1.0, 0.26, 0.34], [0.81, 0.96, 0.54, 0.62]],
};

/** The homepage's sun and moon discs (their glow's `disc`, world units), to keep each whole in the strip. */
const disc: Record<Time, number> = { day: 180, dusk: 160, night: 176 };

/** At most this many times the scene's scale; the sun or moon this far across; the calm share of the painting's left. */
const most = 1.6, across = 0.8, calm = 0.4;
/** Where the sun or moon wants to sit, down the strip: high by day and night, low over the water at dusk. */
const down: Record<Time, number> = { day: 0.42, dusk: 0.6, night: 0.42 };

type SkyPiece = { left: number; top: number; width: number; height: number; mirror: boolean; size: [number, number] };

/**
 * The sky's pieces for a strip `view` px wide and `height` px tall, the world drawn `k` px per world unit: the
 * painting, then the calm copies going left. Whole pixels, each copy overlapping the next by one, so no seam shows.
 */
export function placeSky(time: Time, view: number, height: number, k: number): { pieces: SkyPiece[]; body: [number, number]; radius: number } {
  const s = sprite("sky", time), [bodyX, bodyY] = s.body, W = scene.world.w;
  const swellsTop = (seaLayers().swells.y - scene.band.top) * k;

  /**
   * The painting `wide` px across, if it can be placed by every rule: on a wide strip against its right edge (its sun
   * or moon nearer that edge, the calm sky going on to the left), its sun or moon as near the wanted height as can be
   * where the strip's top edge cuts no outlined cloud in view. By day and at night the sun or moon stays clear above the
   * swells; only at dusk may the sun be half set behind them; the painted horizon always stays hidden under the swells.
   */
  const placed = (wide: number) => {
    const tall = (wide * s.h) / s.w, unit = tall / s.h, radius = disc[time] * unit;
    const bodyLeft = Math.max(view * across, view - (s.w - bodyX) * unit), left = bodyLeft - bodyX * unit;
    const lowest = Math.max(radius + 4, swellsTop + 2 - (s.horizon - bodyY) * unit);
    const deepest = time === "dusk" ? swellsTop + radius * 0.5 : swellsTop - radius - 2;
    const shown = [-left / wide, (view - left) / wide];
    const clear = (y: number) => {
      const edge = bodyY / s.h - y / tall;
      return clouds[time].every(([l, r, top, bottom]) => r < shown[0] || l > shown[1] || edge <= top || edge >= bottom);
    };
    const wanted = Math.min(Math.max(height * down[time], lowest), Math.max(deepest, lowest));
    for (let d = 0; d <= height; d += 1) {
      for (const bodyTop of [wanted + d, wanted - d]) {
        if (bodyTop >= lowest && bodyTop <= deepest && clear(bodyTop)) return { wide, tall, unit, radius, bodyLeft, left, bodyTop };
      }
    }
    return undefined;
  };
  // As large as `most` times the scene allows (and no wider than the strip needs), stepping down towards the scene's own
  // size until every rule holds: where two clouds overlap in height, a smaller painting fits the strip's edge between them.
  const largest = Math.max(Math.min(W * k * most, view), W * k);
  let fit: NonNullable<ReturnType<typeof placed>> | undefined;
  for (let wide = largest; !fit && wide >= W * k - 0.5; wide -= W * k * 0.05) fit = placed(Math.max(wide, W * k));
  // Each of today's skies has a place at every strip width (sea.test.ts checks them all); should a new sky have none,
  // it keeps its largest size with its sun or moon at the wanted height.
  fit ??= (() => {
    const tall = (largest * s.h) / s.w, unit = tall / s.h, bodyLeft = Math.max(view * across, view - (s.w - bodyX) * unit);
    return { wide: largest, tall, unit, radius: disc[time] * unit, bodyLeft, left: bodyLeft - bodyX * unit, bodyTop: height * down[time] };
  })();
  const { wide, tall, unit, radius, bodyLeft, left, bodyTop } = fit;
  const px = Math.round, [L, T, Wd, Ht] = [px(left), px(bodyTop - bodyY * unit), px(wide), px(tall)], step = px(Wd * calm);
  const pieces: SkyPiece[] = [{ left: L, top: T, width: Wd, height: Ht, mirror: false, size: [Wd, Ht] }];
  for (let i = 0, x = L; x > 0; i++) {
    x -= step;
    pieces.push({ left: x, top: T, width: step + 1, height: Ht, mirror: i % 2 === 0, size: [Wd, Ht] });
  }
  return { pieces, body: [bodyLeft, bodyTop], radius };
}
