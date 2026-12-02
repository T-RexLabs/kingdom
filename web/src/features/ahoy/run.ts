// One run of Rexie Ahoy (the homepage's src/scripts/game/run.ts), with no drawing and no page: the world moves in
// short steps (step()), and what happened in a step comes back as events, for the sound and the words on screen.
import { pick, tuning, type Hazard, type Kind, type Lane, type Look, type Pickup } from "./tuning";
import { weather as seas, type Weather } from "@/ludicrous/sea/weather";
import type { Time } from "@/theme/time-of-day";

const { rexie, air, legs, speed, gap, looks, kraken, waterline } = tuning;
const hazards = new Set<Kind>([...tuning.hazards.surface, ...tuning.hazards.under, ...tuning.hazards.middle]);

/** The shape (width per height) of each thing's picture, which the run needs for their sizes. */
export type Shapes = Record<Kind, number>;

/** How far below the waterline the surface's troughs reach (units), as drawn (draw.ts `troughsOf`): the calm swells'
 *  at their full size, and the rough waves'. */
export interface Troughs {
  calm: number;
  rough: number;
}

export interface Thing {
  kind: Kind;
  /** Its centre: x from the stage's left edge, y where it rests (it bobs about it: yOf). */
  x: number;
  y: number;
  width: number;
  height: number;
  /** Where in its bob it starts, so things don't bob in step. */
  phase: number;
  taken: boolean;
  /** The kraken: whether it's rising to the surface or sinking into the deep, and where it came in (its depth
   *  follows how far it has come). */
  lane?: Lane;
  from?: number;
  /** Whether it's been heard: the rising kraken as it comes into view, the swordfish as it darts past him. */
  heard?: boolean;
}

export type Event =
  | { type: "dive" | "surface" | "over" | "lightning" }
  | { type: "wreck"; kind: Hazard }
  | { type: "rise" | "dart" }
  | { type: "leg" | "port"; leg: number }
  | { type: "take"; kind: Pickup; gold: number }
  | { type: "sky"; weather: Weather; time: Time };

/** What the weather and the hour are doing to the sea now, eased from one to the next (tuning.effects). */
export interface Effects {
  fog: number;
  rain: number;
  bob: number;
  heave: number;
  heaveRate: number;
  dark: number;
  night: number;
  /** How strongly the sun's rays reach down through the water (0–1). */
  rays: number;
  /** The surface's waves, as weather.ts has them: how far they've turned rough (0–1), how tall they stand, how fast
   *  the swells and the rough waves run on their own (units a second). */
  rough: number;
  swell: number;
  swellsDrift: number;
  roughDrift: number;
}

export interface Run {
  /** Seconds since the start. */
  time: number;
  /** Rexie's centre's y, how fast it's changing (down is positive), and whether he's out of breath (pulled up until he
   *  has some back). */
  y: number;
  vy: number;
  air: number;
  winded: boolean;
  gold: number;
  /** How many coins he's been paid for his time at sea (one every `tuning.pay` s). */
  paid: number;
  /** How much faster the pickups have made the world. */
  boost: number;
  /** The leg he's on (an index of `tuning.legs`), or `legs.length` once past the port; and how many legs' worth of
   *  time he's rowed (the hour changes with each, past the port too). */
  leg: number;
  stretch: number;
  things: Thing[];
  /** How far the world has gone by (the scenery behind scrolls by it). */
  travelled: number;
  /** Where the room before the next obstacle ends (x, moving with the world: its left edge goes here, placed by the
   *  last one, never before the stage's edge, so a stage that narrows mid-run can't bring one in ahead of those already
   *  out there), in which lane (the last `streak` in it), and the lane of the last one (where he'll be once it's
   *  passed). Only one obstacle at the middle depth between two in the lanes; never three of a kind in a row. */
  ahead: number;
  nextLane: Lane;
  lastLane: Lane;
  streak: number;
  middle: boolean;
  kindsLately: Hazard[];
  /** The weather and the hour, the last two of each (never three the same in a row), when the weather next changes,
   *  and when lightning next strikes (Storm). */
  weather: Weather;
  hour: Time;
  weathersLately: Weather[];
  hoursLately: Time[];
  weatherUntil: number;
  flashAt: number;
  /** When lightning last struck, for the drawing. */
  flashed: number;
  effects: Effects;
  /** Where the surface's heave is in its rise and fall (radians: it goes on at the weather's rate, so a change of rate
   *  doesn't jump it). */
  swell: number;
  /** When he was wrecked (the run is over `tuning.wreck` s later). */
  wrecked?: number;
  over: boolean;
  /** Everything at `calm` speed (reduced motion). */
  calm: boolean;
  shapes: Shapes;
  troughs: Troughs;
}

const between = ([a, b]: readonly number[]) => a + Math.random() * (b - a);

/** What a weather at an hour does to the sea. */
function effectsOf(weather: Weather, hour: Time): Effects {
  const e = tuning.effects[weather], sea = seas[weather];
  return {
    fog: e.fog, rain: e.rain, bob: e.bob, heave: e.heave[0], heaveRate: e.heave[1], dark: e.dark,
    night: hour === "night" ? 1 : hour === "dusk" ? 0.3 : 0, rays: e.rays * (hour === "night" ? 0 : hour === "dusk" ? 0.5 : 1),
    rough: sea.rough, swell: sea.swell, swellsDrift: sea.swells * tuning.drift, roughDrift: sea.near * tuning.drift,
  };
}

export function startRun(shapes: Shapes, troughs: Troughs, calm: boolean, weather: Weather, hour: Time): Run {
  const lane: Lane = Math.random() < 0.5 ? "surface" : "under";
  return {
    time: 0, y: rexie.up, vy: 0, air: 1, winded: false, gold: 0, paid: 0, boost: 0, leg: 0, stretch: 0, things: [],
    // The first obstacle comes in at the stage's edge at once: it takes a few seconds to reach him.
    travelled: 0, ahead: 0, nextLane: lane, lastLane: lane, streak: 0, middle: false, kindsLately: [],
    weather, hour, weathersLately: [weather], hoursLately: [hour], weatherUntil: between(tuning.every),
    flashAt: between(tuning.flash.first), flashed: -Infinity, effects: effectsOf(weather, hour), swell: 0,
    over: false, calm, shapes, troughs,
  };
}

/** One of `all` at random, but not the one the last two were. */
function next<T>(all: readonly T[], lately: T[]): T {
  const [a, b] = lately.slice(-2), choices = all.filter(x => !(x === a && x === b));
  const pickOne = choices[Math.floor(Math.random() * choices.length)];
  lately.push(pickOne);
  if (lately.length > 2) lately.shift();
  return pickOne;
}

/** How fast the world goes by now (before reduced motion's `calm`), and how far through the speeds that is (0 at the
 *  start's, 1 at the top). */
const fullSpeed = (run: Run) => Math.min(speed.top, speed.start + speed.gain * run.time + run.boost);
const paceOf = (run: Run) => (fullSpeed(run) - speed.start) / (speed.top - speed.start);

/** How fast the world goes by now. */
const speedOf = (run: Run) => fullSpeed(run) * (run.calm ? speed.calm : 1);

/** The rise and fall of the surface (the storm's swells), for whatever floats on it. */
export const heaveOf = (run: Run) => run.effects.heave * Math.sin(run.swell);

/** How far below the waterline the surface's troughs reach now (units): the swells' as tall as the weather's waves
 *  stand, the rough waves' as far as it has turned rough (as draw.ts mixes them). */
function troughOf(run: Run) {
  const fx = run.effects, calm = run.troughs.calm * fx.swell;
  return calm + (run.troughs.rough - calm) * Math.min(1, fx.rough);
}

/** Where a thing is now: the kraken on its way up or down; anything else in its bob (bigger in rough weather). What
 *  floats heaves with the storm's swells, and sits as deep as it must for its foot to stay `tuning.afloat` under the
 *  waves' troughs at the top of its bob (lower in a rough sea), so it never hangs over one. */
export function yOf(thing: Thing, run: Run): number {
  if (thing.kind === "kraken") {
    const to = kraken[thing.lane!][1], end = rexie.x + kraken.reach;
    const k = Math.min(1, Math.max(0, (thing.from! - thing.x) / (thing.from! - end)));
    return thing.y + (to - thing.y) * k * k * (3 - 2 * k);
  }
  const bob = (looks[thing.kind] as Look).bob;
  if (!bob) return thing.y;
  const t = run.time, rough = run.effects.bob, w = 2 * Math.PI * bob[1] * t + thing.phase;
  // In rough weather a second, faster sway on top, so the bob is harder to read.
  const sway = (rough - 1) * 0.35, y = thing.y + bob[0] * rough * (Math.sin(w) + sway * Math.sin(1.7 * w + 1));
  if (thing.y >= waterline) return y;
  const foot = thing.y + thing.height / 2 - bob[0] * rough * (1 + sway) - waterline;
  return y + Math.max(0, troughOf(run) + tuning.afloat - foot) + heaveOf(run);
}

const other = (lane: Lane): Lane => (lane === "surface" ? "under" : "surface");

function add(run: Run, kind: Kind, y: number, x: number, extra: Partial<Thing> = {}) {
  const look: Look = looks[kind];
  run.things.push({
    kind, x, y, width: look.height * run.shapes[kind], height: look.height,
    phase: Math.random() * 2 * Math.PI, taken: false, ...extra,
  });
}

/** The next obstacle, where it's due (never before `edge`, just past the stage's right edge, where it can't be seen
 *  arriving): one at the middle depth now and then, or one in the next lane, maybe with a pickup in the other lane;
 *  then where the room after it ends. The room is between the pictures' edges, so a wide one leaves as much as a
 *  narrow one. */
function spawn(run: Run, edge: number) {
  const v = speedOf(run), pace = paceOf(run);
  const room = gap.extra * (1 - pace) * Math.random(), change = v * gap.change + gap.room;
  const middle = !run.middle && Math.random() < tuning.middle[0] + (tuning.middle[1] - tuning.middle[0]) * pace;
  // Never three of a kind in a row, and the kraken (in both lanes) never twice.
  const lane = run.nextLane, kinds = (middle ? tuning.hazards.middle : tuning.hazards[lane]) as readonly Hazard[];
  const kind = next(kinds.filter(k => k !== "kraken" || run.kindsLately.at(-1) !== "kraken"), run.kindsLately);
  const half = (looks[kind].height * run.shapes[kind]) / 2, x = Math.max(run.ahead + half, edge);
  run.middle = middle;
  if (middle) {
    // Between two obstacles in the lanes: he passes it all the way up or down, changing depth after it if he must.
    // The swordfish darts in: placed further out, so it reaches him when a still thing here would.
    add(run, kind, (looks[kind] as Look).y!, kind === "swordfish" ? rexie.x + (x - rexie.x) * tuning.dart : x);
    run.ahead = x + half + gap.same + (run.nextLane === run.lastLane ? 0 : change) + room;
    return;
  }
  if (kind === "kraken") add(run, kind, kraken[lane][0], x, { lane, from: x });
  else if (kind === "mine") {
    // On a chain of its own length, its block in the sand.
    const { range, links, link, sunk } = tuning.mine, count = range[0] + Math.floor(Math.random() * (range[1] - range[0] + 1));
    const height = looks.mine.height * (1 + (count - links) * link);
    add(run, kind, tuning.seabed + sunk - height / 2, x, { height });
  } else add(run, kind, (looks[kind] as Look).y!, x);
  if (Math.random() < tuning.reward) {
    const prize = pick(tuning.pickups[other(lane)], Math.random());
    add(run, prize, (looks[prize] as Look).y ?? tuning.lanes[other(lane)], x);
  }
  run.lastLane = lane;
  run.streak++;
  if (run.streak >= tuning.streak || Math.random() < tuning.switch) {
    run.nextLane = other(lane);
    run.streak = 0;
  }
  run.ahead = x + half + (run.nextLane === lane ? gap.same : change) + room;
}

/** Whether two centred boxes overlap. */
const touch = (dx: number, dy: number, w: number, h: number) => Math.abs(dx) < w / 2 && Math.abs(dy) < h / 2;

/** Whether he hits a hazard `dx`, `dy` from him (its centre's offset from his): the mine by its ball or anywhere
 *  along its chain below it, anything else by its box. */
function hits(thing: Thing, dx: number, dy: number): boolean {
  const [hw, hh] = rexie.hit, share = tuning.hitShare;
  if (thing.kind !== "mine") return touch(dx, dy, hw + thing.width * share, hh + thing.height * share);
  // Where he is from the mine's top (its picture's), down.
  const { ball, chain } = tuning.mine, below = thing.height / 2 - dy, ballHeight = looks.mine.height * ball;
  return touch(dx, below - ballHeight / 2, hw + thing.width * share, hh + ballHeight * share)
    || (below + hh / 2 > ballHeight && touch(dx, 0, hw + thing.width * chain, 1));
}

/** The weather's and the hour's effects, eased towards what they are now. */
function ease(run: Run, dt: number) {
  const to = effectsOf(run.weather, run.hour), share = 1 - Math.exp(-dt / tuning.ease);
  for (const key of Object.keys(to) as (keyof Effects)[]) run.effects[key] += (to[key] - run.effects[key]) * share;
}

/**
 * Move the run on by `dt` s, with the dive held or not, on a stage `width` units wide. Returns what happened.
 */
export function step(run: Run, dt: number, holding: boolean, width: number): Event[] {
  const events: Event[] = [];
  if (run.over) return events;
  run.time += dt;
  // Wrecked: the world stops while it plays, then the run is over.
  if (run.wrecked !== undefined) {
    if (run.time - run.wrecked >= tuning.wreck) {
      run.over = true;
      events.push({ type: "over" });
    }
    return events;
  }

  // Paid a coin for every `pay` s at sea.
  const due = Math.floor(run.time / tuning.pay);
  if (due > run.paid) {
    run.gold += due - run.paid;
    run.paid = due;
  }

  // The legs, then the port; a new hour each leg, a new weather every few seconds, lightning in a storm.
  const stretch = Math.floor(run.time / tuning.leg);
  if (stretch > run.stretch) {
    run.stretch = stretch;
    if (stretch <= legs.length) {
      run.leg = stretch;
      events.push({ type: stretch === legs.length ? "port" : "leg", leg: stretch });
    }
    run.hour = next(tuning.times, run.hoursLately);
    events.push({ type: "sky", weather: run.weather, time: run.hour });
  }
  if (run.time >= run.weatherUntil) {
    const was = run.weather;
    run.weather = next(tuning.weathers, run.weathersLately);
    run.weatherUntil = run.time + between(tuning.every);
    if (run.weather === "storm" && was !== "storm") run.flashAt = run.time + between(tuning.flash.first);
    events.push({ type: "sky", weather: run.weather, time: run.hour });
  }
  ease(run, dt);
  run.swell += 2 * Math.PI * run.effects.heaveRate * dt;
  if (run.time >= run.flashAt) {
    run.flashAt = run.time + between(tuning.flash.every);
    if (run.weather === "storm") {
      run.flashed = run.time;
      events.push({ type: "lightning" });
    }
  }

  const v = speedOf(run);
  run.travelled += v * dt;
  run.ahead -= v * dt;
  for (const thing of run.things) thing.x -= v * dt * (thing.kind === "swordfish" ? tuning.dart : 1);
  run.things = run.things.filter(thing => thing.x + thing.width / 2 > -4);
  const edge = width + tuning.enter;
  while (run.ahead <= edge) spawn(run, edge);
  // The kraken rising, heard as it comes into view; the swordfish, as it darts past him.
  for (const thing of run.things) {
    if (thing.heard) continue;
    if (thing.kind === "kraken" && thing.lane === "surface" && thing.x - thing.width / 2 <= width) events.push({ type: "rise" });
    else if (thing.kind === "swordfish" && thing.x <= rexie.x) events.push({ type: "dart" });
    else continue;
    thing.heard = true;
  }

  // Down while the dive is held (and he has the breath), back up when it's let go.
  const was = run.y > air.under, down = holding && !run.winded;
  const from = run.y;
  run.y = down ? Math.min(rexie.down, run.y + rexie.dive * dt) : Math.max(rexie.up, run.y - rexie.rise * dt);
  run.vy = (run.y - from) / dt;
  const under = run.y > air.under;
  if (under !== was) events.push({ type: under ? "dive" : "surface" });
  if (under) {
    run.air = Math.max(0, run.air - air.drain * dt);
    if (run.air === 0) run.winded = true;
  } else {
    run.air = Math.min(1, run.air + air.refill * dt);
    if (run.winded && run.air >= air.back) run.winded = false;
  }

  // What he meets.
  const [hw, hh] = rexie.hit;
  for (const thing of run.things) {
    if (thing.taken) continue;
    const dx = thing.x - rexie.x, dy = yOf(thing, run) - run.y;
    if (hazards.has(thing.kind)) {
      if (hits(thing, dx, dy)) {
        run.wrecked = run.time;
        events.push({ type: "wreck", kind: thing.kind as Hazard });
        break;
      }
    } else if (touch(dx, dy, hw + thing.width * tuning.takeShare, hh + thing.height * tuning.takeShare)) {
      thing.taken = true;
      const kind = thing.kind as Pickup, gold = tuning.gold[kind];
      run.gold += gold;
      run.boost += speed.boost;
      events.push({ type: "take", kind, gold });
    }
  }
  return events;
}
