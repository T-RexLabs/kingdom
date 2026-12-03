// Rexie Ahoy's pictures and the facts the drawing needs about them: the game's own (./art, web-sized copies of the
// homepage's art pipeline's files, with art.json's facts the pipeline measured, in each picture's own pixels) and those
// it shares with the sea strip and the splash (ludicrous/sea/art).
import facts from "./art.json";
import { skyURLs as clearSkies, sprite } from "@/ludicrous/sea/art";
import type { SkyName } from "@/ludicrous/sea/weather";
import type { Sprite } from "./tuning";
import type { Edge } from "./draw";
import swellsURL from "@/ludicrous/sea/art/swells.avif";
import crownURL from "@/ludicrous/sea/art/crown.avif";
import spraySmallURL from "@/ludicrous/sea/art/spray-small.avif";

type Profiled = { w: number; h: number; profile: { step: number; ys: number[] } };

/** A wave picture's top edge (draw.ts `Edge`): its rows as shares of its height, every `step` of its width, and their
 *  mean (`crest`: where it sits on the waterline). */
function edgeOf({ w, h, profile }: Profiled): Edge {
  const ys = profile.ys.map((y) => y / h);
  return { crest: ys.reduce((a, b) => a + b, 0) / ys.length, step: profile.step / w, ys };
}

// The game's own pictures, by name (their file's).
const own = import.meta.glob<string>("./art/*.avif", { query: "?url", import: "default", eager: true });
type OwnName = Sprite | IslandName | "underwater" | "seabed" | "waves-rough" | "lantern" | "lantern-lit";
/** One of the game's own pictures. */
export const artURL = (name: OwnName) => own[`./art/${name}.avif`];
/** The pictures it shares with the strip and the splash: the swells, and the splash's crown and spray. */
export const shared = { swells: swellsURL, crown: crownURL, spray: spraySmallURL };

/** The horizon's islands and boats, in the order they pass: each with the row it sits on (a share of its height) and
 *  its height as a share of the tallest one's. */
const islandNames = ["island-cypress", "sailboat-2", "lighthouse", "islet-1", "sailboat-1", "island-1"] as const;
type IslandName = (typeof islandNames)[number];
const tallest = Math.max(...islandNames.map((name) => facts.horizon[name].h));
export const islands = islandNames.map((name) => {
  const { base, h } = facts.horizon[name];
  return { name, base: base / h, height: h / tallest };
});

/** Every sky: the clear ones the strip shows, and the game's own for Rain and the Storm. */
const weatherSkies = ["overcast", "overcast-dusk", "overcast-night", "storm", "storm-dusk", "storm-night"] as const;
export const skyURLs = {
  ...clearSkies,
  ...Object.fromEntries(weatherSkies.map((name) => [name, own[`./art/sky-${name}.avif`]])),
} as Record<SkyName, string>;

const sky = sprite("sky", "day");
export const art = {
  /** The skies' painted horizon (the same row in each), as a share of their height. */
  skyHorizon: sky.horizon / sky.h,
  /** Each clear sky's mean colour above the horizon: the veil Hazy and Cloudy lay over it. Rain's and the Storm's
   *  skies are never veiled. */
  skyMeans: facts.skies,
  swellsEdge: edgeOf(sprite("sea", "swells")),
  roughEdge: edgeOf(facts.rough),
  /** The swells' measured bottom colour, where the sea goes on below their lines. */
  sea: facts.sea,
};
