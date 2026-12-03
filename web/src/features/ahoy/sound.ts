// Rexie Ahoy's sound, the homepage's (its src/scripts/sea/sound.ts and scene.sound, cut to the game): its cues, the
// sea's weather under them (four loops, mixed for the weather), and the deep while Rexie is under water, where the
// outside is muffled and quieter and only his own sounds stay clear. Off until the person turns it on (keep.ts
// remembers the choice in this browser). One AudioContext for the game, made when sound is first on; a browser that
// won't start audio outside a gesture starts it at the next click or key. Quiet, and suspended, while sound is off or
// the tab is hidden. Each file is fetched and decoded the first time it's needed.
import type { Weather } from "@/ludicrous/sea/weather";

const files = import.meta.glob<string>("./sounds/*.m4a", { query: "?url", import: "default", eager: true });
const fileURL = (name: string) => files[`./sounds/${name}.m4a`];

type Range = readonly [number, number];
/** A cue: its file (one of several takes, never the same twice running), its level (0–100+, heard squared), its
 *  playback `rate`, how many can sound at once (`voices`: one more fades the oldest), whether it's Rexie's own and so
 *  never muffled under water (`inside`), and whether it keeps its pitch (`steady`; others vary within `pitch`). */
interface CueSpec { file: string | readonly string[]; level: number; rate?: number; voices?: number; inside?: boolean; steady?: boolean }

const sound = {
  volume: 80,
  /** How long a change of level takes to settle (s). */
  ease: 1,
  pitch: [0.94, 1.06] as Range,
  voices: 2,
  /** How long a voice fades over when a newer one takes its place (s). */
  steal: 0.4,
  beds: { gentle: "sea-gentle", heavy: "sea-heavy", wind: "wind", rain: "rain" },
  mix: {
    hazy: { gentle: 45, heavy: 0, wind: 0, rain: 0 },
    fair: { gentle: 55, heavy: 0, wind: 30, rain: 0 },
    cloudy: { gentle: 45, heavy: 25, wind: 55, rain: 0 },
    rain: { gentle: 60, heavy: 35, wind: 50, rain: 75 },
    storm: { gentle: 0, heavy: 90, wind: 85, rain: 90 },
  } satisfies Record<Weather, Record<string, number>>,
  /** Under water: the outside at `level`, muffled to `muffle` Hz, the deep's loop at its level, eased over `ease` s. */
  underwater: { level: 30, muffle: 300, loop: { file: "underwater", level: 50 }, ease: 0.15 },
  /** The outside's filter wide open (Hz). */
  open: 20000,
  cues: {
    dive: { file: "splash", level: 40, rate: 1.15, inside: true },
    surface: { file: "splash", level: 50, inside: true },
    takeCoin: { file: "coin", level: 50, voices: 3, inside: true },
    takeStarfish: { file: "starfish", level: 52, inside: true },
    takeBottle: { file: "bottle-clink", level: 50, inside: true },
    takeCompass: { file: "compass", level: 72, inside: true },
    takeChest: { file: "chest", level: 60, voices: 1, inside: true },
    crashWood: { file: "crash-wood", level: 82, voices: 1, inside: true },
    crashKraken: { file: "crash-kraken", level: 80, voices: 1, inside: true },
    crashMine: { file: "crash-mine", level: 86, voices: 1, inside: true },
    crashFish: { file: "crash-fish", level: 76, voices: 1, inside: true },
    crashSting: { file: "crash-sting", level: 76, voices: 1, inside: true },
    dart: { file: "dart", level: 52, inside: true },
    rise: { file: "kraken-rise", level: 68, voices: 1, inside: true },
    leg: { file: "leg-bell", level: 48, voices: 1, inside: true },
    heartbeat: { file: "heartbeat", level: 130, voices: 1, inside: true, steady: true },
    bell: { file: "bell", level: 45 },
    thunderNear: { file: ["thunder-near", "thunder-near-2", "thunder-near-3"], level: 213, voices: 3 },
  } satisfies Record<string, CueSpec>,
};
export type Cue = keyof typeof sound.cues;
type Bed = keyof typeof sound.beds;

const gainOf = (level: number) => (level / 100) ** 2;
const between = ([a, b]: Range) => a + Math.random() * (b - a);

/** What the game hears: its cues, the sea's weather, and whether Rexie is under water. */
export interface Hearing {
  cue(name: Cue): void;
  weather(weather: Weather): void;
  underwater(under: boolean): void;
}

export interface Sound extends Hearing {
  /** Sound on or off (from a click, so the context may start). */
  setOn(on: boolean): void;
  /** Let go of the context. */
  close(): void;
}

/** The game's sound, off until `setOn(true)`, in `weather` until told otherwise. */
export function startSound(): Sound {
  let on = false, weather: Weather = "fair", submerged = false;
  let ctx: AudioContext | undefined, out: GainNode, outside: GainNode, muffle: BiquadFilterNode;
  let deep: GainNode | undefined, sleeping = 0;
  const buffers = new Map<string, Promise<AudioBuffer>>();
  const beds = new Map<Bed, GainNode>(), starting = new Set<string>();
  const voices = new Map<Cue, { fade(): void }[]>();
  const lastTake = new Map<Cue, string>();
  const audible = () => on && document.visibilityState === "visible";

  const load = (name: string) => {
    let buffer = buffers.get(name);
    if (!buffer) {
      buffer = fetch(fileURL(name))
        .then((r) => (r.ok ? r.arrayBuffer() : Promise.reject(new Error(`Rexie Ahoy: sound ${name} ${r.status}`))))
        .then((data) => ctx!.decodeAudioData(data));
      buffer.catch(() => buffers.delete(name)); // asked again when next needed
      buffers.set(name, buffer);
    }
    return buffer;
  };

  /** A loop, once loaded, from a random point, fading in to `level()`; it plays until the context closes. */
  async function loop(name: string, into: AudioNode, level: () => number, ease: number): Promise<GainNode | undefined> {
    if (starting.has(name)) return undefined;
    starting.add(name);
    try {
      const buffer = await load(name);
      if (!ctx) return undefined;
      const gain = ctx.createGain(), source = ctx.createBufferSource();
      gain.gain.value = 0;
      gain.connect(into);
      source.buffer = buffer;
      source.loop = true;
      source.connect(gain);
      source.start(0, Math.random() * buffer.duration);
      gain.gain.setTargetAtTime(level(), ctx.currentTime, ease);
      return gain;
    } catch {
      return undefined; // not loaded: the next change asks again
    } finally {
      starting.delete(name);
    }
  }

  // A browser that holds audio until a gesture: the next click or key starts it.
  const gestures = ["pointerup", "keydown"] as const;
  const onGesture = () => audible() && void ctx?.resume().then(() => {
    if (ctx?.state === "running") for (const type of gestures) removeEventListener(type, onGesture, true);
  });

  function wake() {
    if (ctx) return;
    ctx = new AudioContext();
    out = ctx.createGain();
    out.gain.value = 0;
    out.connect(ctx.destination);
    // Everything outside his boat reaches him through this: open on the surface, muffled under water.
    muffle = ctx.createBiquadFilter();
    muffle.type = "lowpass";
    muffle.frequency.value = sound.open;
    muffle.connect(out);
    outside = ctx.createGain();
    outside.connect(muffle);
    for (const type of gestures) addEventListener(type, onGesture, { capture: true, passive: true });
  }

  /** Everything to where it should be: the volume, the context awake or asleep, the weather's mix, the water. */
  function update() {
    if (!ctx) return;
    const now = ctx.currentTime, water = sound.underwater;
    out.gain.setTargetAtTime(audible() ? gainOf(sound.volume) : 0, now, sound.ease / 3);
    clearTimeout(sleeping);
    if (audible()) void ctx.resume();
    else sleeping = window.setTimeout(() => !audible() && ctx?.suspend(), sound.ease * 1000); // faded by then
    outside.gain.setTargetAtTime(submerged ? gainOf(water.level) : 1, now, water.ease);
    muffle.frequency.setTargetAtTime(submerged ? water.muffle : sound.open, now, water.ease);
    deep?.gain.setTargetAtTime(submerged ? gainOf(water.loop.level) : 0, now, water.ease);
    if (submerged && !deep) void loop(water.loop.file, out, () => (submerged ? gainOf(water.loop.level) : 0), water.ease).then((gain) => { deep ??= gain; });
    for (const bed of Object.keys(sound.beds) as Bed[]) {
      const level = () => gainOf(sound.mix[weather][bed]), live = beds.get(bed);
      if (live) live.gain.setTargetAtTime(level(), now, sound.ease);
      else if (level() > 0) void loop(sound.beds[bed], outside, level, sound.ease).then((gain) => gain && !beds.has(bed) && beds.set(bed, gain));
    }
  }
  document.addEventListener("visibilitychange", update);

  /** The file a cue plays this time: one of its takes at random, never the one it played last. */
  function take(name: Cue, file: CueSpec["file"]) {
    if (typeof file === "string") return file;
    const others = file.filter((f) => f !== lastTake.get(name)), pick = others[Math.floor(Math.random() * others.length)];
    lastTake.set(name, pick);
    return pick;
  }

  return {
    setOn(next) {
      on = next;
      if (on) wake();
      update();
    },
    weather(next) {
      weather = next;
      update();
    },
    underwater(under) {
      if (under === submerged) return;
      submerged = under;
      update();
    },
    cue(name) {
      const spec: CueSpec = sound.cues[name];
      if (!ctx || !audible()) return;
      const live = voices.get(name) ?? [];
      voices.set(name, live);
      if (live.length >= (spec.voices ?? sound.voices)) live.shift()!.fade();
      const voice = { fade: () => {} }, release = () => void (live.includes(voice) && live.splice(live.indexOf(voice), 1));
      live.push(voice);
      load(take(name, spec.file)).then((buffer) => {
        if (!ctx || !audible() || !live.includes(voice)) return release();
        const source = ctx.createBufferSource(), gain = ctx.createGain();
        source.buffer = buffer;
        source.playbackRate.value = (spec.steady ? 1 : between(sound.pitch)) * (spec.rate ?? 1);
        gain.gain.value = gainOf(spec.level);
        source.connect(gain).connect(spec.inside ? out : outside);
        source.onended = release;
        source.start();
        voice.fade = () => {
          const now = ctx!.currentTime;
          gain.gain.setTargetAtTime(0, now, sound.steal / 3);
          source.stop(now + sound.steal);
        };
      }, release);
    },
    close() {
      document.removeEventListener("visibilitychange", update);
      for (const type of gestures) removeEventListener(type, onGesture, true);
      clearTimeout(sleeping);
      void ctx?.close();
      ctx = undefined;
    },
  };
}
