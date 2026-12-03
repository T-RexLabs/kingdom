import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { startSound } from "./sound";

/** A Web Audio stand-in that records the contexts made, the sources started and the nodes' levels. */
const made: FakeContext[] = [];
const node = () => ({ connect: vi.fn((to) => to), gain: { value: 1, setTargetAtTime: vi.fn() }, frequency: { value: 0, setTargetAtTime: vi.fn() }, type: "" });
class FakeContext {
  state = "running";
  currentTime = 0;
  destination = {};
  sources: { start: ReturnType<typeof vi.fn>; buffer?: unknown; loop?: boolean }[] = [];
  closed = false;
  constructor() { made.push(this); }
  createGain = node;
  createBiquadFilter = node;
  createBufferSource = () => {
    const source = { ...node(), playbackRate: { value: 1 }, start: vi.fn(), stop: vi.fn(), loop: false, buffer: undefined, onended: null };
    this.sources.push(source);
    return source;
  };
  decodeAudioData = vi.fn(async () => ({ duration: 2 }));
  resume = vi.fn(async () => {});
  suspend = vi.fn(async () => {});
  close = vi.fn(async () => { this.closed = true; });
  addEventListener() {}
}

beforeEach(() => {
  made.length = 0;
  vi.stubGlobal("AudioContext", FakeContext);
  vi.stubGlobal("fetch", vi.fn(async () => ({ ok: true, arrayBuffer: async () => new ArrayBuffer(8) })));
});
afterEach(() => { vi.unstubAllGlobals(); });

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

it("makes no sound, and no audio context, until it's turned on", async () => {
  const sound = startSound();
  sound.weather("storm");
  sound.cue("takeCoin");
  await settle();
  expect(made).toHaveLength(0);
  expect(fetch).not.toHaveBeenCalled();
  sound.close();
});

it("plays the weather's loops and the cues once on, and lets go of its context when closed", async () => {
  const sound = startSound();
  sound.setOn(true);
  await settle();
  expect(made).toHaveLength(1);
  // Fair weather's mix: the gentle sea and the wind.
  const loops = () => made[0].sources.filter((s) => s.loop);
  expect(loops()).toHaveLength(2);
  sound.weather("storm");
  await settle();
  expect(loops()).toHaveLength(4); // the heavy sea and the rain join; the gentle sea fades out but plays on
  sound.cue("takeChest");
  await settle();
  expect(made[0].sources.filter((s) => !s.loop)).toHaveLength(1);
  sound.underwater(true);
  await settle();
  expect(loops()).toHaveLength(5); // the deep
  sound.close();
  expect(made[0].closed).toBe(true);
});

it("plays no cue once turned off", async () => {
  const sound = startSound();
  sound.setOn(true);
  await settle();
  sound.setOn(false);
  sound.cue("crashMine");
  await settle();
  expect(made[0].sources.filter((s) => !s.loop)).toHaveLength(0);
  sound.close();
});
