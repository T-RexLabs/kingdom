// Rexie Ahoy's numbers, the homepage's (its src/scripts/game/tuning.ts), each with its reason. The world is 100 units
// tall and as wide as the stage's shape makes it; y grows downward, from the top of the sky. Speeds are in units per
// second.
import { weathers, type Weather } from "@/ludicrous/sea/weather";
import { times, type Time } from "@/theme/time-of-day";

/** Where an obstacle is answered: up (it's at the surface), down (it's below), or either, as long as he's all the way
 *  up or all the way down (it's at the middle depth). */
export type Lane = "surface" | "under";
export type Hazard = "rock" | "barrel" | "kraken" | "jellyfish" | "urchin" | "mine" | "swordfish" | "school";
export type Pickup = "coin" | "bottle" | "starfish" | "compass" | "chest";
export type Kind = Hazard | Pickup;
/** The pictures: one for each kind, but two for the kraken, rising and sinking. */
export type Sprite = Exclude<Kind, "kraken"> | "kraken-rising" | "kraken-sinking";

/** How a thing sits in the water: its drawn height, its centre's y (or its lane's: `lanes`), how far it bobs (units,
 *  at `bob[1]` Hz). */
export interface Look {
  height: number;
  y?: number;
  bob?: [number, number];
}

export const tuning = {
  /** The world's narrowest shape (its width over its height), so he always sees far enough ahead. A stage narrower
   *  than that (an upright phone's) keeps the world at this shape along its bottom, and its sky reaches up above. */
  narrowest: 1.15,
  /** Where the sea's surface is: the sky above, a cross-section of the sea below (both depths always in view); and
   *  where the sand of the underwater scene's seabed begins, under the rocks and weed. */
  waterline: 40,
  seabed: 93,
  rexie: {
    /** Where he rows, from the left edge (what he sees coming is the rest of the world: at least ~90 units, as it's
     *  never narrower than `narrowest`). */
    x: 24,
    /** His drawn width (the rowing pose, boat and all). */
    width: 18,
    /** His centre's y afloat (the boat's hull on the swells' crest), and at the bottom of a dive: all the way down,
     *  his keel (`keel` below his centre) on the sand. */
    up: 34,
    down: 87,
    keel: 5.7,
    /** How fast he goes down while the dive is held, and comes back up when let go (a little quicker: buoyant). */
    dive: 110,
    rise: 125,
    /** His hitbox (width, height), smaller than the picture: a graze that looks like a miss shouldn't end a run. */
    hit: [11, 8],
  },
  /** Under past `under`, his air goes (a full breath in 1 / `drain` s) and comes back at the surface; empty, he's
   *  pulled up and can't dive again until he has `back` of it. */
  air: { under: 46, drain: 0.2, refill: 0.9, back: 0.35 },
  /** His heart, heard pounding when his air falls under `low`: a beat every `beat[0]` s there, quickening to `beat[1]`
   *  s as it runs out (and while he's winded). */
  heart: { low: 0.3, beat: [0.8, 0.42] },
  /** The purser pays a gold coin for every `pay` s at sea, on top of what he picks up. */
  pay: 0.5,
  /** The five legs of a Mission (Kingdom's stages, then the port), each `leg` s long; after Port the run goes on. */
  legs: ["Plan", "Build", "Review", "Validate", "Port"],
  leg: 22,
  /** The world's speed: `start`, rising by `gain` every second all through the run and by `boost` for every pickup
   *  (gold is worth chasing, and costs), up to `top`. With reduced motion everything is `calm` times as fast. */
  speed: { start: 32, gain: 0.8, boost: 0.8, top: 160, calm: 0.85 },
  /** How far past the stage's right edge a new obstacle comes in (out of sight: wider than half the widest). */
  enter: 16,
  /** Room between obstacles (from one's picture's edge to the next's): at least `same` units when he can stay where he
   *  is; when he has to change depth, as far as he goes while doing it (`change` s) plus `room`; and up to `extra`
   *  more, less as the run speeds up (`pace`: 0 at the start's speed, 1 at the top). */
  gap: { same: 6, change: 0.42, room: 9, extra: 14 },
  /** How likely the next obstacle is in the other lane (always after `streak` in one: a row of surface hazards longer
   *  than a breath would wreck him whatever he did), and an obstacle has a pickup in the other lane (where the right
   *  move takes him). */
  switch: 0.6,
  streak: 3,
  reward: 0.55,
  /** How likely an obstacle at the middle depth comes before the next one: from `middle[0]` at the start to
   *  `middle[1]` at the top speed. */
  middle: [0.15, 0.45],
  /** Gold for each pickup, and how often each turns up in its lane (weights). */
  gold: { coin: 1, starfish: 2, bottle: 3, compass: 5, chest: 10 } satisfies Record<Pickup, number>,
  pickups: {
    surface: { coin: 6, bottle: 2, compass: 1 },
    under: { coin: 5, starfish: 3, compass: 1, chest: 0.6 },
  } satisfies Record<Lane, Partial<Record<Pickup, number>>>,
  /** The hazards answered in each lane (the kraken in both: rising, it's at the surface when it reaches him; sinking,
   *  it's below; the mine's chain shuts the deep as well as the middle), and the ones in between. */
  hazards: {
    surface: ["rock", "barrel", "kraken"],
    under: ["jellyfish", "urchin", "mine", "kraken"],
    middle: ["swordfish", "school"],
  } satisfies Record<Lane | "middle", Hazard[]>,
  /** How each thing sits: the surface hazards reach down past where he floats (so a half dive doesn't clear them), the
   *  ones under reach up toward it (so it doesn't clear those either), the ones between sit where a half dive takes
   *  him; the urchin, the starfish and the chest sit on the sand, their feet in it. The mine's picture runs from the
   *  mine down its chain to its block (its height here is the picture's own, with `mine.links` links: tuning.mine). */
  looks: {
    rock: { height: 20, y: 38 },
    barrel: { height: 9, y: 39, bob: [0.8, 0.6] },
    kraken: { height: 34 },
    jellyfish: { height: 22, y: 77, bob: [1.2, 0.35] },
    urchin: { height: 12, y: 88 },
    mine: { height: 38 },
    swordfish: { height: 7, y: 60, bob: [0.8, 0.9] },
    school: { height: 10, y: 60, bob: [1.2, 0.5] },
    coin: { height: 5, bob: [0.6, 0.8] },
    bottle: { height: 8, y: 37, bob: [0.8, 0.6] },
    starfish: { height: 7, y: 90 },
    compass: { height: 7, bob: [0.6, 0.7] },
    chest: { height: 9, y: 89 },
  } satisfies Record<Kind, Look>,
  /** The kraken's centre, from where it comes in to where it is once it's `reach` units from him: rising, from the
   *  deep to just under the surface, its arms up through it; sinking, from the middle into the deep. Its pose shows
   *  which, from the moment it's in sight. */
  kraken: { surface: [66, 45], under: [52, 77], reach: 8 },
  /** The swordfish darts in `dart` times faster than the world goes by (placed further out to match, so it reaches
   *  him when a still thing in its place would). */
  dart: 1.7,
  /** The mine, anchored (it doesn't bob): its block `sunk` units into the sand, on a chain of `links` links (the
   *  picture's own; each `link` of its height), any number in `range`, so mines stand at different heights, but never
   *  so tall the surface's waves (drawn in front) hide it. Its hitbox: the mine (the top `ball` of its picture), and
   *  its chain (`chain` of its width) below it. */
  mine: { sunk: 1, links: 10, link: 0.0638, range: [6, 11], ball: 0.16, chain: 0.2 },
  /** A pickup's y by lane, where its look doesn't fix one (the coin and the compass turn up in both). */
  lanes: { surface: 33, under: 86 } satisfies Record<Lane, number>,
  /** A hazard's hitbox, as a share of its picture: they're drawn with soft edges. */
  hitShare: 0.75,
  /** A pickup is taken when he comes this close to it (its picture's share), generous on purpose. */
  takeShare: 1.1,
  /** After a hit: how long the wreck plays before the run's card. */
  wreck: 1,
  /** The sea changes as he rows: the run starts in fair weather at Kingdom's time of day; then the weather is one of the
   *  five, picked at random every `every` s (the range), and the time each leg; never the same three in a row. */
  weathers: weathers as readonly Weather[],
  times: times as readonly Time[],
  every: [6, 12],
  /** What each weather and time does to the sea, eased over `ease` s: Hazy's fog over the right of the stage (things
   *  show later: `fog`, how far in from the right edge it reaches, as a share of the stage); Rain's choppier sea; the
   *  Storm's heaving swells and bobbing, its dark ahead and the lightning that lights it (the first strike `flash.first`
   *  s after it sets in, then every `flash.every` s: the ranges);
   *  Night's dark, but for the lantern at his stern. `bob` scales every thing's bob, `heave` lifts and drops the surface
   *  (units, at `heave[1]` Hz), `dark` is how dark it gets, `rays` how strongly the sun's rays reach down through the
   *  water (by day; not at all at night). The waves on the surface are the sea's for the weather
   *  (weather.ts: Hazy's glassy, Rain's and the Storm's rough), each running on its own at that weather's pace
   *  (the swells at its swells', the rough waves at its near waves', so they slide over each other), `drift` units a
   *  second for each of its world units a second. */
  ease: 1.5,
  drift: 0.4,
  effects: {
    fair: { fog: 0, rain: 0, bob: 1, heave: [0, 0], dark: 0, rays: 1 },
    cloudy: { fog: 0, rain: 0, bob: 1, heave: [0, 0], dark: 0, rays: 0.35 },
    hazy: { fog: 0.55, rain: 0, bob: 1, heave: [0, 0], dark: 0, rays: 0.5 },
    rain: { fog: 0, rain: 1, bob: 1.5, heave: [0.8, 0.5], dark: 0.1, rays: 0 },
    storm: { fog: 0, rain: 1.6, bob: 2.2, heave: [2.2, 0.35], dark: 0.3, rays: 0 },
  } satisfies Record<Weather, { fog: number; rain: number; bob: number; heave: [number, number]; dark: number; rays: number }>,
  /** How far a floating thing's foot always stays under the waves' troughs (units: run.ts `yOf`). */
  afloat: 0.4,
  night: 0.36,
  flash: { first: [0.6, 1.5], every: [2.5, 5] },
} as const;

/** One of `weights`' keys, picked by weight with the random number `r` (0–1). */
export function pick<K extends string>(weights: Partial<Record<K, number>>, r: number): K {
  const entries = Object.entries(weights) as [K, number][];
  let left = r * entries.reduce((sum, [, w]) => sum + w, 0);
  for (const [kind, w] of entries) if ((left -= w) < 0) return kind;
  return entries[entries.length - 1][0];
}

/** Every kind of thing, and every picture: each kind's, but the kraken's two. */
export const kinds = Object.keys(tuning.looks) as Kind[];
export const sprites = [...kinds.filter(kind => kind !== "kraken"), "kraken-rising", "kraken-sinking"] as Sprite[];
/** The kind of thing a picture shows. */
export const kindOf = (sprite: Sprite): Kind => (sprite.startsWith("kraken") ? "kraken" : (sprite as Kind));
