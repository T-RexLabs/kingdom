// Rexie Ahoy on its stage (the homepage's src/scripts/game/ahoy.ts): the pictures loaded, the canvases sized, the run
// moved on and drawn each frame, the dive held by a key or a press. What the words over the stage show (the gold, the
// legs, which card) goes to whoever shows them (`show`), and what's said and flashed with it; his air, which changes
// every frame, the game sets on its gauge itself. It starts in fair weather at Kingdom's time of day; during a run the
// sea's own weather and hour take over (run.ts), the sky crossfading to each and the world graded for it (the stage's
// --sea-grade for the hour, dimmed for the weather). Paused when the tab is hidden or the window loses focus.
import { draw, drawSky, strike, trail, troughsOf, type Art, type Picture, type Trail, type View } from "./draw";
import { startRun, step, type Event, type Run, type Shapes, type Troughs } from "./run";
import { kinds, sprites, tuning, type Hazard, type Pickup, type Sprite } from "./tuning";
import { art as facts, artURL, islands, shared, skyURLs } from "./art";
import { rowing } from "./rowing";
import { skyFor, weather as seas, type SkyName, type Weather } from "@/ludicrous/sea/weather";
import { timeNames, type Time } from "@/theme/time-of-day";
import type { Cue, Hearing } from "./sound";

/** The run moves on in steps no longer than this (s): each frame's time gone, in as many equal steps as that takes,
 *  so the world moves with every frame, at any screen's frame rate (a fixed step would move it some frames and not
 *  others on a 90 or 144 Hz screen: a stutter). */
const longest = 1 / 120;
/** The canvases' pixels per screen pixel, at most: a phone's 3x screen would draw more than twice a 2x one's pixels
 *  each frame, for detail too fine to see there. */
const sharpest = 2;
/** How long the sky and the world's grade take to change to a new weather or hour (s): the homepage's. */
const weatherFade = 2.55;
/** What each pickup sounds like as he takes it, and each hazard as he hits it. */
const takes = { coin: "takeCoin", starfish: "takeStarfish", bottle: "takeBottle", compass: "takeCompass", chest: "takeChest" } as const satisfies Record<Pickup, Cue>;
const crashes = {
  rock: "crashWood", barrel: "crashWood", kraken: "crashKraken", mine: "crashMine", swordfish: "crashFish", school: "crashFish",
  jellyfish: "crashSting", urchin: "crashSting",
} as const satisfies Record<Hazard, Cue>;
/** What's said (to a screen reader) as the weather turns. */
const turns: Record<Weather, string> = {
  fair: "The sky clears.", cloudy: "Clouds roll over.", hazy: "A fog comes in.", rain: "It starts to rain.", storm: "A storm blows up.",
};

export type State = "loading" | "ready" | "playing" | "paused" | "over" | "failed";

/** What the words over the stage show. */
export interface Readout {
  state: State;
  gold: number;
  /** The leg he's on (an index of `tuning.legs`), or `legs.length` once past the port. */
  leg: number;
  /** What wrecked him, once a run is over. */
  wreck?: Hazard;
}

export interface Game {
  /** Row out (from the first card, or again after a run). */
  begin(): void;
  /** He's on his way into the game (the way in, passage.ts): he rows in from its left edge. */
  arrive(): void;
  resume(): void;
  /** Stop the loop and let go of everything. */
  stop(): void;
}

export interface GameOptions {
  time: Time;
  /** Reduced motion: everything slower. */
  calm: boolean;
  /** Whether Rexie is on his way in (passage.ts): not drawn until he arrives. */
  away: boolean;
  hear: Hearing;
  show(readout: Readout): void;
  /** Words for a screen reader, and a banner over the stage. */
  say(words: string): void;
  flash(words: string): void;
}

/** A picture at its real pixels: a raster one as a bitmap; an SVG drawn once onto a canvas at its own size. */
async function picture(src: string, size?: { width: number; height: number }): Promise<Picture> {
  const img = new Image();
  img.src = src;
  await img.decode();
  if (!size) return createImageBitmap(img);
  const canvas = document.createElement("canvas");
  canvas.width = size.width;
  canvas.height = size.height;
  canvas.getContext("2d")!.drawImage(img, 0, 0, size.width, size.height);
  return canvas;
}

/**
 * Starts the game on `stage` (its two canvases, the sky behind the world, and the `bar` that lies over the top of the
 * sky: the world is below it). It shows the first card once its pictures are in.
 */
export function startGame(
  parts: { stage: HTMLElement; sky: HTMLCanvasElement; world: HTMLCanvasElement; bar: HTMLElement; air: HTMLElement },
  { time, calm, away, hear, show, say, flash }: GameOptions,
): Game {
  const { stage, sky: skyCanvas, world: canvas, bar, air: gauge } = parts;
  const ctx = canvas.getContext("2d")!, skyCtx = skyCanvas.getContext("2d")!;
  const life = new AbortController(), on = { signal: life.signal };
  stage.style.setProperty("--weather-fade", `${weatherFade}s`);

  let art: Art, shapes: Shapes, troughs: Troughs;
  let state: State = "loading", run: Run | undefined, kept: Trail = trail(), holding = false;
  // What's in view, and the world's scale on the canvases (device px per unit) and where its top is on them (device px).
  let view: View = { width: 100, top: 0 }, scale = 1, worldTop = 0, frame = 0, last = 0, clock = 0;

  let shown: Readout | undefined;
  /** Tell whoever shows the words what they say now, if it's changed. */
  function readout() {
    const next: Readout = { state, gold: run?.gold ?? 0, leg: run?.leg ?? 0, wreck: state === "over" ? wrecked : undefined };
    if (shown && (Object.keys(next) as (keyof Readout)[]).every((key) => next[key] === shown![key])) return;
    shown = next;
    show(next);
  }
  let wrecked: Hazard | undefined;

  // The skies, each loaded the first time it's wanted; the one shown and its veil, and the one before it while the new
  // one fades in over it (from `fading`, on the game's clock).
  const skies = new Map<SkyName, Promise<Picture>>();
  type Shown = { picture: Picture; veil: { colour: string; amount: number } };
  let sky: Shown | undefined, before: Shown | undefined, fading = -Infinity;
  function skyPicture(name: SkyName) {
    let loading = skies.get(name);
    if (!loading) {
      loading = picture(skyURLs[name]);
      loading.catch(() => skies.delete(name)); // asked again next time
      skies.set(name, loading);
    }
    return loading;
  }
  /** The scene in a weather at an hour: its sky (once loaded), graded and veiled for the weather; the world graded. A
   *  later one asked for while this one's sky loads wins. */
  let asked = 0;
  async function dress(w: Weather, t: Time) {
    const ask = ++asked, name = skyFor(w, t), loaded = await skyPicture(name);
    if (life.signal.aborted || ask !== asked) return;
    const { saturate, brightness, veil } = seas[w].sky;
    before = sky;
    fading = clock;
    sky = { picture: loaded, veil: { colour: facts.skyMeans[t].mean, amount: veil } };
    stage.style.setProperty("--sky-grade", `saturate(${saturate}) brightness(${brightness})`);
    stage.style.setProperty("--weather-dim", String(seas[w].dim));
    stage.dataset.time = t;
    paintSky();
    stage.setAttribute("data-sky-drawn", "");
  }

  /** The canvases at the screen's pixels; the world 100 units tall below the bar, as wide as the stage, along its
   *  bottom: on a stage too narrow for the world's shape (tuning's `narrowest`), only as tall as that allows, the sky
   *  reaching up over the rest. */
  function size() {
    const { width: w, height: h } = stage.getBoundingClientRect(), dpr = Math.min(devicePixelRatio || 1, sharpest);
    const world = Math.min(h - (bar.offsetTop + bar.offsetHeight), w / tuning.narrowest), top = h - world;
    for (const c of [canvas, skyCanvas]) {
      c.width = Math.round(w * dpr);
      c.height = Math.round(h * dpr);
    }
    view = { width: (100 * w) / world, top: (100 * top) / world };
    scale = (world * dpr) / 100;
    worldTop = top * dpr;
    paintSky();
    paint();
    // A stage that changes size mid-run (a phone turned) waits for the player to look again.
    pause();
  }

  /** The sky, fading in over the one before. */
  function paintSky() {
    if (!sky) return;
    skyCtx.setTransform(scale, 0, 0, scale, 0, worldTop);
    const k = Math.min(1, (clock - fading) / weatherFade);
    if (before && k < 1) drawSky(skyCtx, before.picture, facts.skyHorizon, view, before.veil);
    else before = undefined;
    drawSky(skyCtx, sky.picture, facts.skyHorizon, view, sky.veil, before ? k : 1);
  }

  function paint() {
    if (!run) return;
    ctx.setTransform(scale, 0, 0, scale, 0, worldTop);
    draw(ctx, run, art, view, clock, kept, holding && state === "playing");
  }

  function heard(r: Run, events: Event[]) {
    for (const event of events) {
      switch (event.type) {
        case "dive":
        case "surface":
          hear.cue(event.type);
          hear.underwater(event.type === "dive");
          kept.splashes.push({ at: r.time, x: tuning.rexie.x, travelled: r.travelled, dive: event.type === "dive" });
          break;
        case "sky":
          void dress(event.weather, event.time);
          hear.weather(event.weather);
          say(`${turns[event.weather]} ${timeNames[event.time]}.`);
          break;
        case "lightning":
          strike(kept, view);
          hear.cue("thunderNear");
          break;
        case "rise":
        case "dart":
          hear.cue(event.type);
          break;
        case "take":
          hear.cue(takes[event.kind]);
          kept.golds.push({ at: r.time, x: tuning.rexie.x, y: r.y, gold: event.gold });
          break;
        case "leg":
          hear.cue("leg");
          flash(`Leg ${event.leg + 1}: ${tuning.legs[event.leg]}`);
          say(`Leg ${event.leg + 1} of ${tuning.legs.length}: ${tuning.legs[event.leg]}.`);
          break;
        case "port":
          hear.cue("bell");
          flash("Mission Complete");
          say(`Mission complete, with ${r.gold} gold. The sea goes on, faster.`);
          break;
        case "wreck":
          hear.cue(crashes[event.kind]);
          hear.underwater(false);
          holding = false;
          wrecked = event.kind;
          break;
        case "over":
          state = "over";
          break;
      }
    }
  }

  /** His heart, pounding as his air runs low (faster as it runs out), while the run is on. */
  let lastBeat = -Infinity;
  function pound(r: Run) {
    const { low, beat } = tuning.heart, air = r.winded ? 0 : r.air;
    if (air >= low || r.wrecked !== undefined) return;
    const every = beat[1] + (beat[0] - beat[1]) * (air / low);
    if (clock - lastBeat < every) return;
    lastBeat = clock;
    hear.cue("heartbeat");
  }

  /** Each frame: the run moved on by the time gone (at most a fifth of a second's worth), then drawn. */
  function loop(now: number) {
    frame = requestAnimationFrame(loop);
    const dt = last ? Math.min(0.2, (now - last) / 1000) : 0;
    last = now;
    clock += dt;
    if (before) paintSky();
    if (state === "playing" && run) {
      const steps = Math.ceil(dt / longest);
      for (let i = 0; i < steps && state === "playing"; i++) heard(run, step(run, dt / steps, holding, view.width));
      pound(run);
      gauge.style.setProperty("--air", run.air.toFixed(3));
      gauge.toggleAttribute("data-low", run.winded || run.air < 0.25);
    }
    paint();
    readout();
  }

  function begin() {
    if (state !== "ready" && state !== "over") return;
    run = startRun(shapes, troughs, calm, "fair", time);
    // Every sky on its way for what the sea turns to.
    for (const name of Object.keys(skyURLs) as SkyName[]) skyPicture(name).catch(() => {});
    void dress("fair", time);
    hear.weather("fair");
    kept = trail(kept); // still on his way in, if he is
    holding = false;
    wrecked = undefined;
    state = "playing";
    flash(`Leg 1: ${tuning.legs[0]}`);
    say(`Leg 1 of ${tuning.legs.length}: ${tuning.legs[0]}.`);
    readout();
  }
  function pause() {
    if (state !== "playing") return;
    state = "paused";
    holding = false;
    readout();
  }
  function resume() {
    if (state !== "paused") return;
    state = "playing";
    readout();
  }

  // The dive: held by Space or the down arrow while a run is on (but on a control, Space presses it), or a press of the
  // stage by the main button or the first finger (until that one lets go). A dive key still held as the run ends keeps
  // repeating: those repeats never reach a card's button. P pauses and resumes.
  const control = (e: KeyboardEvent) => e.key === " " && e.target instanceof Element && !!e.target.closest("button, a[href]");
  const diveKey = (e: KeyboardEvent) => (e.key === " " || e.key === "ArrowDown") && !control(e);
  let presser: number | undefined;
  addEventListener("keydown", (e) => {
    if (diveKey(e) && (state === "playing" || e.repeat)) {
      e.preventDefault();
      if (state === "playing") holding = true;
    } else if (e.key.toLowerCase() === "p" && !e.repeat && !e.metaKey && !e.ctrlKey && !e.altKey) {
      if (state === "playing") pause();
      else if (state === "paused") resume();
    }
  }, on);
  addEventListener("keyup", (e) => {
    if (diveKey(e)) holding = false;
  }, on);
  canvas.addEventListener("pointerdown", (e) => {
    if (state !== "playing" || !e.isPrimary || e.button !== 0) return;
    e.preventDefault();
    presser = e.pointerId;
    holding = true;
  }, on);
  for (const type of ["pointerup", "pointercancel"] as const) {
    addEventListener(type, (e) => {
      if (e.pointerId !== presser) return;
      presser = undefined;
      holding = false;
    }, on);
  }
  canvas.addEventListener("contextmenu", (e) => e.preventDefault(), on);
  addEventListener("blur", pause, on);
  document.addEventListener("visibilitychange", () => document.visibilityState === "hidden" && pause(), on);
  // Sized from the start, so the first sky is drawn to the stage as soon as it's in.
  const resizing = new ResizeObserver(size);
  resizing.observe(stage);

  // The first sky, then every other picture: a still run (the boat bobbing on an empty sea) behind the first card.
  void dress("fair", time);
  hear.weather("fair");
  readout();
  Promise.all([
    picture(artURL("underwater")), picture(artURL("seabed")), picture(shared.swells), picture(artURL("waves-rough")),
    picture(shared.crown), picture(shared.spray), picture(artURL("lantern")), picture(artURL("lantern-lit")),
    Promise.all(rowing.frames.map((src) => picture(src, rowing))),
    Promise.all(islands.map(({ name }) => picture(artURL(name)))),
    Promise.all(sprites.map((name) => picture(artURL(name)))),
  ]).then(([underwater, seabed, swells, rough, dive, surface, unlit, lit, frames, horizon, things]) => {
    if (life.signal.aborted) return;
    art = {
      underwater, seabed, swells, swellsEdge: facts.swellsEdge, sea: facts.sea, rough: { image: rough, edge: facts.roughEdge },
      splashes: { dive, surface }, lantern: { unlit, lit }, rowing: frames,
      horizon: islands.map(({ base, height }, i) => ({ image: horizon[i], base, height })),
      things: Object.fromEntries(sprites.map((name, i) => [name, things[i]])) as Record<Sprite, Picture>,
      font: getComputedStyle(stage).getPropertyValue("--theme-font-body"),
    };
    const shape = (p: Picture) => p.width / p.height;
    shapes = Object.fromEntries(kinds.map((kind) => [kind, shape(art.things[kind === "kraken" ? "kraken-rising" : kind])])) as Shapes;
    troughs = troughsOf(art);
    run = startRun(shapes, troughs, calm, "fair", time);
    state = "ready";
    // The drawn stage fades in over its colours, with him in his boat unless he's on his way.
    kept = trail({ away });
    paint();
    frame = requestAnimationFrame(loop);
    stage.setAttribute("data-drawn", "");
    readout();
  }, () => {
    if (life.signal.aborted) return;
    state = "failed";
    readout();
  });

  return {
    begin,
    arrive() {
      kept.away = false;
      kept.arriving = clock;
    },
    resume,
    stop() {
      life.abort();
      cancelAnimationFrame(frame);
      resizing.disconnect();
    },
  };
}
