// Typed access to art.json: the facts the homepage's art pipeline measured for the sea strip's pictures (in each
// picture's own pixels), copied from the homepage's src/data/art.json and art/rexie/poses.json. The pictures beside it
// in ./art are web-sized copies of the same files.
import data from "./art.json";
import type { Time } from "@/theme/time-of-day";
import skyDayURL from "./art/sky-day.avif";
import skyDuskURL from "./art/sky-dusk.avif";
import skyNightURL from "./art/sky-night.avif";

type Point = [number, number];

interface Sprite {
  w: number;
  h: number;
}
export interface SeaStrip extends Sprite {
  tile: { width: number };
  /** The wave's top edge: `ys[i]` is the y at x = i × step. */
  profile: { step: number; ys: number[] };
  /** The first row that is fully opaque in every column. */
  solid: number;
}
interface ShipFront extends Sprite {
  /** The whole ship's extent (both layers): bowsprit tip to stern, and the mast tops' row. */
  extent: { from: number; to: number; top: number };
  /** The bowsprit's tip on its top edge, and that edge's slope (Rexie stands on it). */
  bowsprit: { tip: Point; slope: number };
  /** The flat run of the hull's bottom edge, which sits on the water. */
  keel: { from: number; to: number; y: number };
  /** The bow's front edge: its x on every `step`th row up from the keel (`xs[i]` on row `keel.y - i * step`). */
  stem: { step: number; xs: number[] };
  /** The ink line's width. */
  ink: number;
}
interface Sky extends Sprite {
  /** The painted horizon's row (the same in every sky). */
  horizon: number;
  /** The painted sun's or moon's centre. */
  body: Point;
}
/** A picture that stands on a line (a hull wash on the water). */
interface Footed extends Sprite {
  /** Where the feet are: x the middle of the bottom band's pixels, y the bottom row. */
  feet?: Point;
  /** The columns the feet cover, from the leftmost toe to the rightmost (where a wash's base starts and ends). */
  stance?: [number, number];
}

const art = data as unknown as {
  sea: Record<"swells" | "waves-calm", SeaStrip>;
  ship: Record<"ship-front", ShipFront>;
  sky: Record<"day" | "dusk" | "night", Sky>;
  fx: Record<"spray-large" | "spray-medium" | "spray-small" | "droplets" | "wash-large" | "wash-medium" | "wash-small" | "crown" | "ring" | "bottle" | "foam", Footed>;
  rexie: { frame: number; line: number; poses: Record<"spyglass" | "dozing" | "fishing" | "proud" | "surprised", { view: [number, number, number, number]; soles: Point[] }> };
};

type Art = Omit<typeof art, "rexie">;
/** The effects' pictures: the spray and splashes, and the message in a bottle with its foam. */
export type FxName = keyof Art["fx"];
export function sprite<G extends keyof Art, N extends keyof Art[G]>(group: G, name: N): Art[G][N] {
  return art[group][name];
}
export const rexieDoodle = art.rexie;

/** The clear sky for each time of day. */
export const skyURLs: Record<Time, string> = { day: skyDayURL, dusk: skyDuskURL, night: skyNightURL };
