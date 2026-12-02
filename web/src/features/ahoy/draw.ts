// Drawing Rexie Ahoy (the homepage's src/scripts/game/draw.ts): a cross-section of the sea. The sky (the run's
// weather and hour) on a canvas of its own, behind the world, which is graded for the weather and the hour as the
// strip is. On the world's canvas: the horizon's islands drifting by on the waterline; below it the underwater scene;
// the sea's waves along the surface (its swells, and its rough waves in Rain and the Storm), in front of whatever
// floats in it; the hazards and pickups; Rexie in his boat, rowing while the dive is held, his lantern at the stern;
// then what the weather and the hour do to the view: rain, fog, the storm's dark ahead and its lightning (struck as
// the homepage's), and the night but for his lantern. Everything in world units (tuning.ts), scaled to the canvas.
import { tuning, type Sprite } from "./tuning";
import { heaveOf, yOf, type Run, type Thing, type Troughs } from "./run";
import { boltDown, horizonY, lightning, strikeFrame } from "./bolts";

const { waterline, rexie } = tuning;

/** A picture ready to draw, at its real pixels. */
export type Picture = ImageBitmap | HTMLCanvasElement;

/** A wave picture's top edge (art.ts `edgeOf`): its rows as shares of its height, every `step` of its width
 *  (round the tile), and their mean, `crest`, which sits on the waterline. */
export interface Edge {
  crest: number;
  step: number;
  ys: number[];
}

/** The pictures, with the facts about them the drawing needs (as shares of their own size, so any width
 *  of them will do). */
export interface Art {
  underwater: Picture;
  /** The near seabed, its sand's top `seabedSand` of its height down. */
  seabed: Picture;
  swells: Picture;
  swellsEdge: Edge;
  /** The sea's colour below the swells' lines (their measured bottom colour, as #rrggbb), which fades
   *  into the underwater scene's. */
  sea: string;
  /** The rough near waves, for Rain and the Storm. */
  rough: { image: Picture; edge: Edge };
  /** Each with the row it sits on (a share of its height) and its height as a share of the tallest one's. */
  horizon: { image: Picture; base: number; height: number }[];
  things: Record<Sprite, Picture>;
  /** Rexie rowing: a stroke of the oar, the first frame his rest. */
  rowing: Picture[];
  /** Going in, a crown of water; coming out, spray thrown back. */
  splashes: { dive: Picture; surface: Picture };
  /** His lantern, unlit and lit (the same size). */
  lantern: { unlit: Picture; lit: Picture };
  /** The theme's body face, for the gold that rises from a pickup. */
  font: string;
}

/** What's in view: the world's width (units: it's 100 tall), and how far above its top the view reaches (units: the
 *  sky behind the game's bar, which lies over the stage; the world is below it). */
export interface View {
  width: number;
  top: number;
}

/** Where the swells' lines end, as a share of their picture's height (below is plain sea): the game's surface. */
const swellsCut = 0.48;

/** Where the near seabed's sand begins, as a share of its picture's height: drawn so that lies on
 *  `tuning.seabed`, its foot at the stage's. */
const seabedSand = 0.667;

/** The look of the scene, in units. */
const look = {
  /** The swells' band: drawn this tall, cut where their lines end (`swellsCut`; below is plain sea, which the
   *  continues), and as tall again as the weather's waves stand (Hazy's glassy). It goes by with the run (the near
   *  water), and on its own at the weather's pace. The rough waves fade in over them in Rain and the Storm, drawn at
   *  the same scale as the swells' picture, fading out below their foaming crests (from `roughCut[0]` to `[1]` of their
   *  height, in `roughCut[2]` steps: lower down, their sea would hide what swims just under the surface). */
  swells: 12,
  roughCut: [0.42, 0.6, 6],
  /** How much of the run's speed the far things move at: the sky not at all, the horizon a little, the underwater
   *  scene (behind the hazards) at half. */
  horizonPace: 0.06,
  underPace: 0.5,
  /** The islands on the horizon: drawn this tall (the tallest, the lighthouse), this far apart. */
  horizonHeight: 6,
  horizonGap: 70,
  /** The sun's rays in the water (drawRays): their colour; one in every `every` units, reaching `reach` down, leaning
   *  `slant` units across per unit down, `wide` at the surface (fanning out below), at most `most` opaque, swaying
   *  (`sway`: lean, Hz) and brightening and dimming on their own. */
  rays: { colour: "226 246 230", every: 26, reach: 46, slant: -0.35, wide: [2.5, 5], most: 0.3, sway: [0.05, 0.08] },
  /** The fade from the swells' sea into the underwater scene's, below the band. */
  blend: 4,
  /** His boat's tilt as he dives or comes up (radians at full speed). Afloat, he rides the water under his hull: the
   *  storm's heave all the way, and the waves' height and slope over the boat's length (`hull` units, felt at `feel`
   *  points along it) the less the faster they pass under him (at `skim` units a second, half as much: at speed he
   *  skims the crests); leaving it over `leave` units as he dives (and back as he comes up). His hull sits `sit` units
   *  into the water (the waves in front of it cover its keel: a boat afloat, not on top of the sea). */
  tilt: 0.32,
  ride: { hull: 13, feel: 5, skim: 70, leave: 3, sit: 0.9 },
  /** A stroke of his oar (s). */
  stroke: 0.55,
  /** A splash where he goes in or comes out: how long, how big (wide, units). */
  splash: [0.55, 16],
  /** Bubbles off his snout (where it is in his picture, as shares of its width and height from his centre) under water:
   *  one `every` s, rising `rise` over `life` s while their radius grows from `size[0]` to `size[1]` and they wobble (`wobble`:
   *  radians a second, units), drifting back at `drift` of the run's speed. */
  bubbles: { snout: [0.32, -0.2], every: 0.16, life: 1.1, rise: 9, size: [0.6, 1.1], wobble: [9, 0.6], drift: 0.5 },
  /** A pickup's gold: how long it shows, how far above him it starts, how far it rises. */
  gold: [0.9, 8, 8],
  /** The kraken's sway (Hz, radians), and how much of the surface shows over it (it's drawn whole, in front of the
   *  swells, so the surface doesn't cut it in two). */
  sway: [0.25, 0.07],
  through: 0.45,
  /** The mine's picture: the mine and the top of its chain (`head` of its height), then its links (tuning.mine), then
   *  the last link and its block; the block `block` of its width. */
  mine: { head: 0.2, block: 0.7 },
  /** Sand heaped at the feet of what sits on the seabed (bedding it in): `wide` times as wide as
   *  its foot, `high` units, the sand's colour (the seabed's), its top inked as its lines are. */
  sand: { wide: 1.7, high: 2.2, colour: "rgb(70 141 128)", line: "rgb(23 64 70 / .75)", width: 0.22 },
  /** Wrecked, he rolls over (radians) and sinks (units) as the wreck plays. */
  wreck: [-2.6, 4],
  /** Arriving, he rows in from beyond the left edge over this long (s). */
  arrive: 1.6,
  /** His lantern, hung at the stern, behind him: a pole from the boat's stern (`foot`, shares of his picture's width
   *  and height from his centre) up to `top`, crooked back to `hook`, where the lantern (`height` units tall) hangs by
   *  its ring, swinging a little (`swing`: radians, Hz) and lagging the boat's tilt (`lag`: how much of it it keeps
   *  out of). Lit as it gets dark: the lit picture over the unlit one, its glow (radius, units) flickering by
   *  `flicker`, and the water it lights about him (the light's centre ahead of him, how far it reaches across and up
   *  and down). */
  lantern: {
    foot: [-0.28, 0.22], top: [-0.36, -0.5], hook: [-0.46, -0.47], height: 4.6, swing: [0.06, 0.6], lag: 0.75,
    flicker: 0.12, glow: 6, light: [12, 34, 24],
  },
  /** The rain: streaks at most this many, this long and slanted this far (units across per unit down), falling this
   *  fast (units a second). */
  rain: { most: 90, length: 5, slant: 0.28, fall: 160 },
  /** Hazy's fog (drawFog): its colour, cool and pale, and the murk's under water (the deep water's); its mist on the
   *  horizon (how far up and down it reaches from the waterline, units, and how thick it is there); its banks (centre's
   *  y, half-length, half-height, how much of the run's speed they drift back at, how thick); how thick it closes in
   *  ahead (at the middle of its reach, and at the right edge), the mist turning into the murk from `through[0]` above
   *  the waterline to `[1]` below it. */
  fog: {
    colour: "212 222 226", murk: "38 96 108", horizon: [16, 5, 0.85],
    banks: [[33, 34, 5, 0.12, 0.55], [28, 46, 6, 0.08, 0.4], [37, 26, 3.5, 0.2, 0.5]],
    ahead: [0.7, 0.95], through: [3, 6, 8],
  },
  /** The colours the weather lays over the view: the storm's dark, the night. */
  storm: "20 34 44",
  night: "6 16 28",
  /** Lightning: the bolt's colours (the homepage's: its paper inside an ink edge), and how much of the dark ahead
   *  the bolt lifts while it shows (the flash lifts it all). */
  bolt: { fill: "rgb(250 248 241)", edge: "#213f43", lifts: 0.5 },
} as const;

/** What the drawing keeps between frames: its splashes, its bubbles and the gold floating up, each with when it began
 *  (in run time), where, and how far the world had gone by then (they go back with it, and stop when it stops); where
 *  his oar is in its stroke. */
export interface Trail {
  splashes: { at: number; x: number; travelled: number; dive: boolean }[];
  bubbles: { at: number; x: number; y: number; travelled: number }[];
  golds: { at: number; x: number; y: number; gold: number }[];
  lastBubble: number;
  stroke: number;
  lastClock: number;
  /** How far the swells and the rough waves have run on their own (units: each goes on at the weather's pace, so a
   *  change of weather doesn't jump it). */
  drift: Waves;
  /** How far the world had gone at the last frame, and how fast the water's been passing under him (smoothed). */
  travelled: number;
  passing: number;
  /** The last lightning bolt (the homepage's shape, in its world units), where it strikes (x, units). */
  bolt?: { path: Path2D; x: number };
  /** Whether he's still on his way (rowing out of the sea strip: passage.ts), and so not drawn yet; and when (the game's
   *  clock) he started rowing in from the left edge, if he's arriving. */
  away: boolean;
  arriving?: number;
}
export const trail = ({ away = false, arriving }: Partial<Pick<Trail, "away" | "arriving">> = {}): Trail => ({ splashes: [], bubbles: [], golds: [], lastBubble: 0, stroke: 0, lastClock: 0, drift: { swells: 0, rough: 0 }, travelled: 0, passing: 0, away, arriving });

/** How far each layer of the surface's waves is scrolled (units). */
interface Waves {
  swells: number;
  rough: number;
}

/** Draw an image so `cx`, `cy` is its centre and it is `height` tall, turned `angle`. */
function place(ctx: CanvasRenderingContext2D, image: Picture, cx: number, cy: number, height: number, angle = 0, alpha = 1) {
  const width = (height * image.width) / image.height;
  ctx.save();
  ctx.globalAlpha = alpha;
  ctx.translate(cx, cy);
  if (angle) ctx.rotate(angle);
  ctx.drawImage(image, -width / 2, -height / 2, width, height);
  ctx.restore();
}

/** A picture repeated across the stage, `offset` units scrolled, cropped to `from`–`to` of its height; each tile
 *  `tile` units wide (by default, as wide as its shape makes it at this height). */
function band(ctx: CanvasRenderingContext2D, image: Picture, width: number, top: number, height: number, offset: number, from = 0, to = 1, tile = (height * image.width) / (image.height * (to - from))) {
  const sh = image.height * (to - from);
  for (let x = -(((offset % tile) + tile) % tile); x < width; x += tile) {
    // A hair wider, so the tiles' joins never show a seam of the background.
    ctx.drawImage(image, 0, image.height * from, image.width, sh, x, top, tile + 0.05, height);
  }
}

/** The sky, filling the view above the waterline, its painted horizon (`horizon`, a share of its height: the same row
 *  in every sky) on it; under a weather's `veil` (Hazy's and Cloudy's: its own mean colour over it), as on the homepage;
 *  `alpha` to fade it in over the one before. */
export function drawSky(ctx: CanvasRenderingContext2D, sky: Picture, horizon: number, { width, top }: View, veil: { colour: string; amount: number }, alpha = 1) {
  const height = Math.max((waterline + top) / horizon, (width * sky.height) / sky.width), skyWidth = (height * sky.width) / sky.height;
  ctx.globalAlpha = alpha;
  ctx.drawImage(sky, (width - skyWidth) / 2, waterline - height * horizon, skyWidth, height);
  if (veil.amount) {
    ctx.globalAlpha = veil.amount * alpha;
    ctx.fillStyle = veil.colour;
    ctx.fillRect(0, -top, width, waterline + top);
  }
  ctx.globalAlpha = 1;
}

/** What sits on the seabed, with sand heaped at its feet. */
const grounded = new Set<string>(["mine", "urchin", "starfish", "chest"]);

/** A mine on its chain, as tall as `thing` is: its head, as many links as fit, then its block (the picture's own
 *  links, in turn), each a hair taller so no seam shows between them. */
function drawMine(ctx: CanvasRenderingContext2D, image: Picture, thing: Thing) {
  const { links, link } = tuning.mine, { head } = look.mine, h = image.height, scale = thing.width / image.width;
  const count = Math.round((thing.height / (h * scale) - 1) / link + links), left = thing.x - thing.width / 2;
  let y = thing.y - thing.height / 2;
  const part = (from: number, rows: number) => {
    ctx.drawImage(image, 0, from, image.width, rows, left, y, thing.width, rows * scale + 0.05);
    y += rows * scale;
  };
  part(0, head * h);
  for (let i = 0; i < count; i++) part((head + (i % links) * link) * h, link * h);
  part((head + links * link) * h, h * (1 - head - links * link));
}

/** Sand heaped about the foot of something on the seabed, `foot` units wide, centred on `x`: a low mound in the
 *  sand's colour, its top inked. */
function drawSand(ctx: CanvasRenderingContext2D, x: number, foot: number) {
  const { wide, high, colour, line, width } = look.sand, half = (foot * wide) / 2, base = tuning.seabed + high * 0.75;
  const top = base - high;
  ctx.beginPath();
  ctx.moveTo(x - half, base);
  ctx.bezierCurveTo(x - half * 0.55, top, x + half * 0.55, top, x + half, base);
  ctx.closePath();
  ctx.fillStyle = colour;
  ctx.fill();
  ctx.beginPath();
  ctx.moveTo(x - half * 0.92, base - high * 0.12);
  ctx.bezierCurveTo(x - half * 0.5, top + 0.05, x + half * 0.5, top + 0.05, x + half * 0.92, base - high * 0.12);
  ctx.strokeStyle = line;
  ctx.lineWidth = width;
  ctx.lineCap = "round";
  ctx.stroke();
}

/** A thing's picture: the kraken's shows which way it's going. */
const spriteOf = (thing: Thing): Sprite =>
  thing.kind === "kraken" ? (thing.lane === "surface" ? "kraken-rising" : "kraken-sinking") : thing.kind;

/**
 * Draw `run` on `ctx` (already scaled to world units) in `view`. `clock` is the game's time in seconds, so the boat and
 * the sea move while the run waits to start or is paused; `holding`, whether the dive is held (he rows).
 */
export function draw(ctx: CanvasRenderingContext2D, run: Run, art: Art, view: View, clock: number, kept: Trail, holding: boolean) {
  const travelled = run.travelled, t = run.time, fx = run.effects, { width } = view;
  ctx.clearRect(0, -view.top, width, 100 + view.top);

  // The horizon's islands and boats, drifting by slowly, sitting on the waterline.
  const span = art.horizon.length * look.horizonGap, drift = travelled * look.horizonPace;
  art.horizon.forEach(({ image, base, height }, i) => {
    const h = look.horizonHeight * height, w = (h * image.width) / image.height;
    const x = ((((i * look.horizonGap - drift) % span) + span) % span) - look.horizonGap / 2;
    for (let at = x; at < width; at += span) ctx.drawImage(image, at, waterline - base * h, w, h);
  });

  if (fx.fog > 0.01) drawMist(ctx, run, width, clock);

  // Under the surface: the underwater scene and the sun's rays through it, behind everything in the water, from below
  // the swells' deepest trough (the swells' own water covers it down to there; above, the sky shows between their
  // crests); the near seabed in front.
  const heave = heaveOf(run), below = waterline + heave + run.troughs.calm * fx.swell;
  ctx.save();
  ctx.beginPath();
  ctx.rect(0, below, width, 100 - below);
  ctx.clip();
  band(ctx, art.underwater, width, waterline, 100 - waterline, travelled * look.underPace);
  if (fx.rays > 0.01) drawRays(ctx, run, width, clock);
  ctx.restore();
  // The near seabed goes by at the run's speed (what sits on it stays put; the underwater scene's own, far off behind,
  // at `underPace`).
  const bed = (100 - tuning.seabed) / (1 - seabedSand);
  band(ctx, art.seabed, width, 100 - bed, bed, travelled);

  // The hazards and pickups (but the kraken), those on the seabed with sand heaped at their feet, and Rexie.
  for (const thing of run.things) {
    if (thing.taken || thing.kind === "kraken") continue;
    const image = art.things[spriteOf(thing)], y = yOf(thing, run);
    if (thing.kind === "mine") drawMine(ctx, image, thing);
    else place(ctx, image, thing.x, y, thing.height);
    if (grounded.has(thing.kind)) drawSand(ctx, thing.x, thing.kind === "mine" ? look.mine.block * thing.width : thing.width);
  }
  // The game's time since the last frame (none before the first).
  const dt = kept.lastClock ? Math.max(0, clock - kept.lastClock) : 0;
  kept.lastClock = clock;
  kept.drift.swells += dt * fx.swellsDrift;
  kept.drift.rough += dt * fx.roughDrift;
  const waves = { swells: travelled + kept.drift.swells, rough: travelled + kept.drift.rough };
  if (dt) {
    const rough = Math.min(1, fx.rough), own = fx.swellsDrift + (fx.roughDrift - fx.swellsDrift) * rough;
    kept.passing += ((travelled - kept.travelled) / dt + own - kept.passing) * (1 - Math.exp(-dt / 0.4));
  }
  kept.travelled = travelled;
  const lantern = drawRexie(ctx, run, art, clock, dt, kept, holding, waves, heave);

  // The surface, in front of whatever floats (so it sits in the water).
  const surface = drawSurface(ctx, run, art, width, waves, heave);

  // The kraken, whole, with the surface faintly over it where it crosses it.
  for (const thing of run.things) {
    if (thing.kind !== "kraken") continue;
    const y = yOf(thing, run), image = art.things[spriteOf(thing)], w = (thing.height * image.width) / image.height;
    place(ctx, image, thing.x, y, thing.height, look.sway[1] * Math.sin(2 * Math.PI * look.sway[0] * t + thing.phase));
    ctx.save();
    ctx.beginPath();
    ctx.rect(thing.x - w / 2 - 2, surface.top, w + 4, surface.bottom - surface.top);
    ctx.clip();
    ctx.globalAlpha = look.through;
    drawSurface(ctx, run, art, width, waves, heave);
    ctx.restore();
  }

  // Splashes where he went in (a crown) or came out (spray), and the gold he took, rising.
  kept.splashes = kept.splashes.filter(s => t - s.at < look.splash[0]);
  for (const s of kept.splashes) {
    const image = s.dive ? art.splashes.dive : art.splashes.surface;
    const k = (t - s.at) / look.splash[0], height = (look.splash[1] * image.height) / image.width;
    place(ctx, image, s.x - (travelled - s.travelled), waterline + heave - height * (0.3 + 0.2 * k), height * (0.6 + 0.4 * k), 0, 1 - k * k);
  }
  kept.golds = kept.golds.filter(g => t - g.at < look.gold[0]);
  for (const g of kept.golds) {
    const k = (t - g.at) / look.gold[0];
    ctx.globalAlpha = 1 - k * k;
    ctx.fillStyle = "#f7e6b4";
    ctx.strokeStyle = "#213f43";
    ctx.lineWidth = 0.5;
    ctx.font = `500 4px ${art.font}`;
    ctx.textAlign = "center";
    const y = g.y - look.gold[1] - look.gold[2] * k;
    ctx.strokeText(`+${g.gold}`, g.x, y);
    ctx.fillText(`+${g.gold}`, g.x, y);
    ctx.globalAlpha = 1;
  }

  drawWeather(ctx, run, view, clock, heave, kept);
  // The lantern's light, over the dark.
  if (lantern) drawLanternLight(ctx, run, art, lantern, clock);
}

/** The swells' picture's height, as drawn (units: cut at `swellsCut`, `look.swells` tall), at their full size. */
const swellsWhole = look.swells / swellsCut;

/** A wave's edge at `u` tiles along it (any distance: it repeats): the row there, as a share of its picture's height. */
function edgeAt({ ys, step }: Edge, u: number) {
  const at = (((u % 1) + 1) % 1) / step, i = Math.floor(at), next = ys[(i + 1) % ys.length];
  return ys[i] + (next - ys[i]) * (at - i);
}

/** How far below the waterline the surface's troughs reach (units): the calm swells' at their full size, and the rough
 *  waves' (for what floats: run.ts `yOf`). */
export function troughsOf(art: Art): Troughs {
  const deepest = ({ ys, crest }: Edge) => Math.max(...ys) - crest;
  return {
    calm: deepest(art.swellsEdge) * swellsWhole,
    rough: deepest(art.rough.edge) * ((swellsWhole * art.rough.image.height) / art.swells.height),
  };
}

/** The water's top at `x` (y, units), as drawSurface draws it: the swells' edge, the rough waves' over it as far as
 *  the weather has turned rough. */
function surfaceAt(run: Run, art: Art, waves: Waves, heave: number, x: number) {
  const fx = run.effects, tile = (swellsWhole * art.swells.width) / art.swells.height;
  const swells = waterline + heave + (edgeAt(art.swellsEdge, (x + waves.swells) / tile) - art.swellsEdge.crest) * swellsWhole * fx.swell;
  if (fx.rough <= 0.01) return swells;
  const { image, edge } = art.rough, height = (swellsWhole * image.height) / art.swells.height;
  const rough = waterline + heave + (edgeAt(edge, (x + waves.rough) / ((height * image.width) / image.height)) - edge.crest) * height;
  return swells + (rough - swells) * Math.min(1, fx.rough);
}

/** The surface's waves, each layer scrolled as far as `waves` says, heaving with the storm: the swells' lines, as tall
 *  as the weather's waves stand, then their sea fading into the underwater scene's; as far as the weather has turned
 *  rough, the rough waves instead, their own sea fading the same way into plain sea (the swells giving way under
 *  them). Returns the rows it covers. Drawn at the canvas's alpha (the kraken's view through it). */
function drawSurface(ctx: CanvasRenderingContext2D, run: Run, art: Art, width: number, waves: Waves, heave: number) {
  const fx = run.effects, whole = swellsWhole, tile = (whole * art.swells.width) / art.swells.height;
  const height = look.swells * fx.swell, crestTop = waterline + heave - height * (art.swellsEdge.crest / swellsCut);
  const alpha = ctx.globalAlpha, rough = Math.min(1, fx.rough);
  // As the weather turns rough the swells give way to the rough waves: plain sea under those (from below their deepest
  // trough, where their own water covers it), not a second set of lines.
  if (rough > 0.01) {
    const from = waterline + heave + run.troughs.rough;
    ctx.fillStyle = art.sea;
    ctx.fillRect(0, from, width, crestTop + height - from);
  }
  ctx.globalAlpha = alpha * (1 - rough);
  band(ctx, art.swells, width, crestTop, height, waves.swells, 0, swellsCut, tile);
  ctx.globalAlpha = alpha;
  let bottom = fade(ctx, art.sea, crestTop + height, width);
  if (fx.rough > 0.01) {
    const { image, edge } = art.rough, roughHeight = (whole * image.height) / art.swells.height;
    const roughTop = waterline + heave - roughHeight * edge.crest;
    ctx.globalAlpha = alpha * Math.min(1, fx.rough);
    const [from, to, steps] = look.roughCut, tile = (roughHeight * image.width) / image.height;
    band(ctx, image, width, roughTop, roughHeight * from, waves.rough, 0, from, tile);
    for (let i = 0; i < steps; i++) {
      const a = from + ((to - from) * i) / steps, b = from + ((to - from) * (i + 1)) / steps;
      ctx.globalAlpha = alpha * Math.min(1, fx.rough) * (1 - (i + 1) / (steps + 1));
      band(ctx, image, width, roughTop + roughHeight * a, roughHeight * (b - a), waves.rough, a, b, tile);
    }
    bottom = Math.max(bottom, roughTop + roughHeight * to);
    ctx.globalAlpha = alpha;
  }
  return { top: crestTop - look.swells, bottom };
}

/** A sea's colour from `y` down, fading clear into the underwater scene's over `look.blend`; returns where it ends. */
function fade(ctx: CanvasRenderingContext2D, sea: string, y: number, width: number) {
  const gradient = ctx.createLinearGradient(0, y - 0.05, 0, y + look.blend);
  gradient.addColorStop(0, sea);
  gradient.addColorStop(1, `${sea}00`); // the same sea, clear (a gradient to 'transparent' would pass through black)
  ctx.fillStyle = gradient;
  ctx.fillRect(0, y - 0.05, width, look.blend + 0.05);
  return y + look.blend;
}

/** The sun's rays down through the water, as far as the weather and the hour let them (`fx.rays`): soft shafts from
 *  the surface, slanting, fading as they go down, each swaying and brightening on its own; they go by with the
 *  underwater scene. */
function drawRays(ctx: CanvasRenderingContext2D, run: Run, width: number, clock: number) {
  const { colour, every, reach, slant, wide, most, sway } = look.rays, span = every * 4;
  const scroll = run.travelled * look.underPace;
  for (let i = 0; i * every < width + span; i++) {
    // Each its own: where it falls in its stretch, how wide and bright, its sway's phase (a hash of its number).
    const n = i + Math.floor(scroll / every), r = (k: number) => Math.abs((Math.sin(n * 12.9898 + k * 78.233) * 43758.5453) % 1);
    const x = n * every + r(1) * every * 0.6 - scroll, w = wide[0] + (wide[1] - wide[0]) * r(2);
    const lean = slant + sway[0] * Math.sin(2 * Math.PI * sway[1] * clock + r(3) * 6.28);
    const a = run.effects.rays * most * (0.55 + 0.45 * Math.sin(2 * Math.PI * sway[1] * 0.7 * clock + r(4) * 6.28)) * (0.5 + r(5) / 2);
    const bottom = waterline + reach * (0.7 + 0.3 * r(6));
    const shaft = ctx.createLinearGradient(0, waterline, 0, bottom);
    shaft.addColorStop(0, `rgb(${colour} / ${a})`);
    shaft.addColorStop(1, `rgb(${colour} / 0)`);
    ctx.fillStyle = shaft;
    ctx.beginPath();
    ctx.moveTo(x, waterline);
    ctx.lineTo(x + w, waterline);
    ctx.lineTo(x + w * 2.2 + lean * (bottom - waterline), bottom);
    ctx.lineTo(x - w * 0.4 + lean * (bottom - waterline), bottom);
    ctx.fill();
  }
}

/** A gradient filling a rectangle; its stops in `rgb`, each alpha times `k`. */
function fillFaded(ctx: CanvasRenderingContext2D, gradient: CanvasGradient, rgb: string, k: number, stops: readonly (readonly [number, number])[], [x, y, w, h]: number[]) {
  for (const [offset, a] of stops) gradient.addColorStop(offset, `rgb(${rgb} / ${a * k})`);
  ctx.fillStyle = gradient;
  ctx.fillRect(x, y, w, h);
}

/** How thick Hazy's fog is now (0–1). */
const fogOf = (run: Run) => Math.min(1, run.effects.fog / tuning.effects.hazy.fog);

/** Hazy's fog in the distance, behind everything near: a cool mist lying on the sea, thickest at the horizon, over its
 *  islands, and its banks drifting by. */
function drawMist(ctx: CanvasRenderingContext2D, run: Run, width: number, clock: number) {
  const k = fogOf(run), { colour, horizon, banks } = look.fog;
  fillFaded(ctx, ctx.createLinearGradient(0, waterline - horizon[0], 0, waterline + horizon[1]), colour, k, [[0, 0], [0.75, horizon[2]], [1, 0]],
    [0, waterline - horizon[0], width, horizon[0] + horizon[1]]);
  // Its banks, long and soft, drifting by on the wind and with the run (each at its own height and pace, round the
  // stage again and again).
  for (const [i, [y, long, high, pace, a]] of banks.entries()) {
    const span = width + 2 * long, x = (((i * 0.37 * span - run.travelled * pace - clock * 1.5) % span) + span) % span - long;
    ctx.save();
    ctx.translate(x, y);
    ctx.scale(long / high, 1);
    fillFaded(ctx, ctx.createRadialGradient(0, 0, 0, 0, 0, high), colour, k, [[0, a], [0.6, a * 0.5], [1, 0]], [-high, -high, 2 * high, 2 * high]);
    ctx.restore();
  }
}

/** Hazy's fog closing in from the right, over everything (`fx.fog` of the stage: things show later): mist above the
 *  water, and below it the water turning murky (in its own deep colour, not the fog's: light doesn't carry far down
 *  there), the one turning into the other through the surface's waves (`look.fog.through`, units, in as many steps). */
function drawFog(ctx: CanvasRenderingContext2D, run: Run, { width, top }: View) {
  const k = fogOf(run), { colour, murk, ahead, through } = look.fog, from = width * (1 - run.effects.fog);
  const stops = [[0, 0], [0.55, ahead[0]], [1, ahead[1]]] as const, [above, below, steps] = through;
  const closeIn = (rgb: string, y: number, h: number, share = 1) => {
    ctx.globalAlpha = share;
    fillFaded(ctx, ctx.createLinearGradient(from, 0, width, 0), rgb, k, stops, [from, y, width - from, h]);
  };
  const start = waterline - above, step = (above + below) / steps;
  closeIn(colour, -top, start + top);
  for (let i = 0; i < steps; i++) {
    const share = (i + 0.5) / steps;
    closeIn(colour, start + i * step, step, 1 - share);
    closeIn(murk, start + i * step, step, share);
  }
  closeIn(murk, waterline + below, 100 - waterline - below);
  ctx.globalAlpha = 1;
}

/** What the weather and the hour do to the view: rain streaks; Hazy's fog over the right (things show later); the
 *  storm's dark ahead, which lightning lifts for a moment; the night, but for the water his lantern lights. */
function drawWeather(ctx: CanvasRenderingContext2D, run: Run, { width, top }: View, clock: number, heave: number, kept: Trail) {
  const fx = run.effects, tall = 100 + top;
  if (fx.rain > 0.02) {
    const { most, length, slant, fall } = look.rain, count = Math.round(most * Math.min(1, fx.rain / tuning.effects.storm.rain));
    ctx.strokeStyle = "rgb(232 240 242 / .45)";
    ctx.lineWidth = 0.22;
    ctx.beginPath();
    for (let i = 0; i < count; i++) {
      // Each streak falls from a place of its own, again and again (a hash of its number, not a list to keep).
      const r1 = (Math.sin(i * 12.9898) * 43758.5453) % 1, r2 = (Math.sin(i * 78.233) * 12345.678) % 1;
      const y = (((Math.abs(r2) * tall + clock * fall) % (tall + 10)) + tall + 10) % (tall + 10) - 10 - top;
      const x = (((Math.abs(r1) * (width + 30) - y * slant - run.travelled * 0.3) % (width + 30)) + width + 30) % (width + 30) - 15;
      ctx.moveTo(x, y);
      ctx.lineTo(x - length * slant, y + length);
    }
    ctx.stroke();
  }
  if (fx.fog > 0.01) drawFog(ctx, run, { width, top });
  // Lightning lights it all for a moment: the homepage's flashes, and its bolt while it shows.
  const strike = strikeFrame(run.time - run.flashed), lit = strike ? Math.max(strike.flash, strike.bolt * look.bolt.lifts) : 0;
  if (fx.dark > 0.01) {
    const from = rexie.x + 14, dark = ctx.createLinearGradient(from, 0, width, 0), a = fx.dark * (1 - lit);
    dark.addColorStop(0, `rgb(${look.storm} / 0)`);
    dark.addColorStop(1, `rgb(${look.storm} / ${a})`);
    ctx.fillStyle = dark;
    ctx.fillRect(from, -top, width - from, tall);
  }
  if (fx.night > 0.01) {
    // Dark everywhere but an oval of water ahead of the lantern.
    const [ahead, across, high] = look.lantern.light, lx = rexie.x + ahead, ly = run.y + heave;
    ctx.save();
    ctx.translate(lx, ly);
    ctx.scale(across / high, 1);
    const night = ctx.createRadialGradient(0, 0, high * 0.15, 0, 0, high), a = tuning.night * fx.night * (1 - lit * 0.8);
    night.addColorStop(0, `rgb(${look.night} / 0)`);
    night.addColorStop(1, `rgb(${look.night} / ${a})`);
    ctx.fillStyle = night;
    ctx.fillRect(-lx * (high / across) - 1, -ly - top - 1, (width + 2) * (high / across), tall + 2);
    ctx.restore();
  }
  if (strike && kept.bolt) drawBolt(ctx, kept.bolt, strike.bolt);
  if (strike?.flash) {
    ctx.fillStyle = `rgb(255 255 255 / ${lightning.flash * strike.flash})`;
    ctx.fillRect(0, -top, width, tall);
  }
}


// The game's bolts are the homepage's (in its world units), drawn at one scale: a bolt from its clouds
// (`lightning.top`) to its horizon is as tall as the game's world above its waterline. A taller sky (an upright
// phone's) makes them longer, not bigger.
const boltScale = waterline / (horizonY - lightning.top);

/** A new bolt for a strike, somewhere ahead of him in `view`, from beyond its top to the waterline, its fork heading
 *  either way. */
export function strike(kept: Trail, { width, top }: View) {
  const { width: wide, above } = lightning, x = rexie.x + 20 + Math.random() * Math.max(0, width - rexie.x - 30);
  const from = lightning.top - top / boltScale - above;
  kept.bolt = { path: new Path2D(boltDown(0, from, horizonY, wide * lightning.near, Math.random() < 0.5 ? -1 : 1)), x };
}

/** The bolt, `alpha` of it: drawn twice, outlined then filled (so where the fork meets it no edge crosses the fill). */
function drawBolt(ctx: CanvasRenderingContext2D, bolt: { path: Path2D; x: number }, alpha: number) {
  if (alpha <= 0) return;
  ctx.save();
  ctx.globalAlpha = alpha;
  ctx.translate(bolt.x, 0);
  ctx.scale(boltScale, boltScale);
  ctx.translate(0, -lightning.top);
  ctx.strokeStyle = look.bolt.edge;
  ctx.lineJoin = "round";
  ctx.lineWidth = lightning.edge;
  ctx.stroke(bolt.path);
  ctx.fillStyle = look.bolt.fill;
  ctx.fill(bolt.path);
  ctx.restore();
}

/** Rexie in his boat: riding the waves afloat, tilted as he dives or comes up, rowing while the dive is held, trailing
 *  bubbles under water; his lantern lit at night; wrecked, he rolls over and sinks a little. Nothing while he's away.
 *  Returns where his lantern hangs, if it's drawn. */
function drawRexie(ctx: CanvasRenderingContext2D, run: Run, art: Art, clock: number, dt: number, kept: Trail, holding: boolean, waves: Waves, heave: number): Hung | undefined {
  const frames = art.rowing, still = frames[0], height = (rexie.width * still.height) / still.width, t = run.time;
  // The waves under his hull, felt from stern to bow: how far they lift him off the heaving sea's level and how they
  // slope (nose up on a rising wave), less the faster they pass; all of it less as he leaves the surface.
  const { hull, feel, skim, leave, sit } = look.ride;
  const felt = Array.from({ length: feel }, (_, i) => surfaceAt(run, art, waves, heave, rexie.x + hull * (i / (feel - 1) - 0.5)) - waterline - heave);
  const half = Math.floor(feel / 2), mean = (ys: number[]) => ys.reduce((a, b) => a + b, 0) / ys.length;
  const afloat = Math.max(0, 1 - (run.y - rexie.up) / leave), skimming = 1 / (1 + (kept.passing / skim) ** 2);
  let y = run.y + afloat * (heave + sit + skimming * mean(felt));
  let angle = look.tilt * Math.max(-1, Math.min(1, run.vy / rexie.dive));
  angle += afloat * skimming * Math.atan((mean(felt.slice(-half)) - mean(felt.slice(0, half))) / (hull / 2));
  if (run.wrecked !== undefined) {
    const k = Math.min(1, (t - run.wrecked) / tuning.wreck);
    angle = look.wreck[0] * k * (2 - k);
    y += look.wreck[1] * k;
  }
  // The oar: stroking while the dive is held; let go, it finishes its stroke and rests.
  if (holding && run.wrecked === undefined) kept.stroke += dt / look.stroke;
  else if (kept.stroke % 1) kept.stroke = Math.min(Math.ceil(kept.stroke), kept.stroke + dt / look.stroke);
  const frame = frames[Math.floor((kept.stroke % 1) * frames.length)];
  // Bubbles off his snout while he's under.
  const bubbles = look.bubbles;
  if (run.y > tuning.air.under && run.wrecked === undefined && t - kept.lastBubble > bubbles.every) {
    kept.lastBubble = t;
    kept.bubbles.push({ at: t, x: rexie.x + rexie.width * bubbles.snout[0], y: y + height * bubbles.snout[1], travelled: run.travelled });
  }
  kept.bubbles = kept.bubbles.filter(b => t - b.at < bubbles.life);
  ctx.strokeStyle = "#213f43";
  ctx.fillStyle = "rgb(246 241 228 / .55)";
  ctx.lineWidth = 0.3;
  for (const b of kept.bubbles) {
    const k = (t - b.at) / bubbles.life, by = b.y - bubbles.rise * k;
    if (by < waterline + 1) continue; // burst at the surface
    const bx = b.x - (run.travelled - b.travelled) * bubbles.drift + Math.sin(k * bubbles.life * bubbles.wobble[0]) * bubbles.wobble[1];
    ctx.beginPath();
    ctx.arc(bx, by, bubbles.size[0] + (bubbles.size[1] - bubbles.size[0]) * k, 0, 2 * Math.PI);
    ctx.fill();
    ctx.stroke();
  }
  if (kept.away) return undefined;
  // Rowing in: eased to a stop where he rows.
  const k = kept.arriving === undefined ? 1 : Math.min(1, (clock - kept.arriving) / look.arrive);
  const x = rexie.x - (1 - k) ** 3 * (rexie.x + rexie.width);
  const lantern = drawLantern(ctx, art, x, y, height, angle, clock);
  place(ctx, frame, x, y, height, angle);
  return lantern;
}

/** Where his lantern hangs: the hook, and how far it's turned. */
interface Hung {
  x: number;
  y: number;
  turn: number;
}

/** His lantern on its pole at the stern: the pole turns with the boat; the lantern hangs from its hook, swinging. */
function drawLantern(ctx: CanvasRenderingContext2D, art: Art, x: number, y: number, height: number, angle: number, clock: number): Hung {
  const { foot, top, hook, swing, lag } = look.lantern;
  const at = ([u, v]: readonly number[]) => [u * rexie.width, v * height];
  const [fx, fy] = at(foot), [tx, ty] = at(top), [hx, hy] = at(hook);
  // The pole and its crook, with the boat.
  ctx.save();
  ctx.translate(x, y);
  ctx.rotate(angle);
  ctx.strokeStyle = "#213f43";
  ctx.lineCap = "round";
  ctx.lineJoin = "round";
  ctx.lineWidth = 0.5;
  ctx.beginPath();
  ctx.moveTo(fx, fy);
  ctx.lineTo(tx, ty);
  ctx.quadraticCurveTo(tx - 0.2, ty - 1.2, hx, hy);
  ctx.stroke();
  ctx.restore();
  // The lantern, hanging from the hook (where the boat's turn has taken it).
  const hung = {
    x: x + hx * Math.cos(angle) - hy * Math.sin(angle), y: y + hx * Math.sin(angle) + hy * Math.cos(angle),
    turn: angle * (1 - lag) + swing[0] * Math.sin(2 * Math.PI * swing[1] * clock),
  };
  const { unlit } = art.lantern, h = look.lantern.height, w = (h * unlit.width) / unlit.height;
  ctx.save();
  ctx.translate(hung.x, hung.y);
  ctx.rotate(hung.turn);
  ctx.drawImage(unlit, -w / 2, 0, w, h);
  ctx.restore();
  return hung;
}

/** As it gets dark, the lantern lit (over the dark it lights), and its glow, flickering. */
function drawLanternLight(ctx: CanvasRenderingContext2D, run: Run, art: Art, hung: Hung, clock: number) {
  const { flicker, glow } = look.lantern, lit = Math.min(1, run.effects.night + run.effects.dark);
  if (lit <= 0.02) return;
  const { lit: picture } = art.lantern, h = look.lantern.height, w = (h * picture.width) / picture.height;
  const k = 1 + flicker * (Math.sin(17 * clock) * 0.6 + Math.sin(29 * clock + 1) * 0.4);
  ctx.save();
  ctx.translate(hung.x, hung.y);
  ctx.rotate(hung.turn);
  const cy = h * 0.62, halo = ctx.createRadialGradient(0, cy, 0, 0, cy, glow * k);
  halo.addColorStop(0, `rgb(255 214 130 / ${0.45 * lit})`);
  halo.addColorStop(1, "rgb(255 214 130 / 0)");
  ctx.fillStyle = halo;
  ctx.fillRect(-glow * k, cy - glow * k, glow * k * 2, glow * k * 2);
  ctx.globalAlpha = lit;
  ctx.drawImage(picture, -w / 2, 0, w, h);
  ctx.restore();
}
