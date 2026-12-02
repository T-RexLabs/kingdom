import { describe, expect, it } from "vitest";
import { startRun, step, type Event, type Run, type Shapes, type Thing } from "./run";
import { kinds, tuning, type Kind } from "./tuning";

const { rexie, air } = tuning;
const shapes = Object.fromEntries(kinds.map((kind) => [kind, 1])) as Shapes;

/** A run on an empty sea: nothing comes in unless a test puts it there. */
function calmSea(): Run {
  const run = startRun(shapes, { calm: 1, rough: 2 }, false, "fair", "day");
  run.ahead = Infinity;
  return run;
}
/** Moves `run` on `seconds` in small steps; every event on the way. */
function sail(run: Run, seconds: number, holding = false): Event[] {
  const events: Event[] = [];
  for (let t = 0; t < seconds - 1e-9; t += 0.01) events.push(...step(run, 0.01, holding, 160));
  return events;
}
const thing = (kind: Kind, y: number, x: number = rexie.x): Thing => ({ kind, x, y, width: 6, height: 6, phase: 0, taken: false });

describe("a run of Rexie Ahoy", () => {
  it("dives while the dive is held and comes back up when let go, at the homepage's speeds", () => {
    const run = calmSea();
    step(run, 0.1, true, 160);
    expect(run.y).toBeCloseTo(rexie.up + rexie.dive * 0.1);
    step(run, 0.05, false, 160);
    expect(run.y).toBeCloseTo(rexie.up + rexie.dive * 0.1 - rexie.rise * 0.05);
    sail(run, 1, true);
    expect(run.y).toBe(rexie.down);
    sail(run, 1);
    expect(run.y).toBe(rexie.up);
  });

  it("runs out of air under water, is pulled up winded, and dives again once he has breath back", () => {
    const run = calmSea();
    const down = sail(run, 1, true);
    expect(down).toContainEqual({ type: "dive" });
    // A full breath lasts 1 / drain seconds under (he's been under most of the second already).
    sail(run, 1 / air.drain - 1.2, true);
    expect(run.winded).toBe(false);
    while (!run.winded && run.time < 10) step(run, 0.01, true, 160);
    expect(run.time).toBeCloseTo(1 / air.drain + (air.under - rexie.up) / rexie.dive, 1);
    expect(run.air).toBe(0);
    // Held or not, he comes up while winded, and stays up until he has some breath back.
    const up: Event[] = [];
    while (run.y > rexie.up) up.push(...step(run, 0.01, true, 160));
    expect(up).toContainEqual({ type: "surface" });
    expect(run.winded).toBe(true);
    while (run.winded) {
      step(run, 0.01, true, 160);
      expect(run.y).toBe(rexie.up);
    }
    expect(run.air).toBeGreaterThanOrEqual(air.back);
    expect(sail(run, 0.2, true)).toContainEqual({ type: "dive" });
  });

  it("pays a coin for every half second at sea, and marks each leg of the Mission, then the port", () => {
    const run = calmSea();
    const events = sail(run, tuning.leg * tuning.legs.length + 0.05);
    expect(run.gold).toBe(Math.floor(run.time / tuning.pay));
    const legs = events.filter((e) => e.type === "leg" || e.type === "port");
    expect(legs).toEqual([
      ...tuning.legs.slice(1).map((_, i) => ({ type: "leg", leg: i + 1 })),
      { type: "port", leg: tuning.legs.length },
    ]);
    expect(run.leg).toBe(tuning.legs.length);
    // The hour changes with every leg.
    expect(events.filter((e) => e.type === "sky").length).toBeGreaterThanOrEqual(tuning.legs.length);
  });

  it("is wrecked by a hazard at the surface while afloat, and the run is over once the wreck has played", () => {
    const run = calmSea();
    run.things = [thing("rock", 38)];
    expect(step(run, 0.01, false, 160)).toContainEqual({ type: "wreck", kind: "rock" });
    expect(sail(run, tuning.wreck)).toContainEqual({ type: "over" });
    expect(run.over).toBe(true);
    expect(step(run, 0.01, false, 160)).toEqual([]);
  });

  it("clears the surface's hazards all the way down, and the deep's all the way up", () => {
    const deep = calmSea();
    deep.y = rexie.down;
    deep.things = [thing("rock", 38)];
    expect(step(deep, 0.01, true, 160)).not.toContainEqual(expect.objectContaining({ type: "wreck" }));
    const afloat = calmSea();
    afloat.things = [thing("urchin", 88)];
    expect(step(afloat, 0.01, false, 160)).not.toContainEqual(expect.objectContaining({ type: "wreck" }));
  });

  it("takes a pickup for its gold, and goes faster for it", () => {
    const run = calmSea();
    run.things = [thing("chest", rexie.up)];
    expect(step(run, 0.01, false, 160)).toContainEqual({ type: "take", kind: "chest", gold: tuning.gold.chest });
    expect(run.gold).toBe(tuning.gold.chest);
    expect(run.boost).toBe(tuning.speed.boost);
    expect(run.things[0].taken).toBe(true);
  });

  it("brings in obstacles from beyond the stage's right edge, never on screen", () => {
    const run = startRun(shapes, { calm: 1, rough: 2 }, false, "fair", "day");
    step(run, 0.01, false, 160);
    expect(run.things.length).toBeGreaterThan(0);
    for (const t of run.things) expect(t.x + t.width / 2).toBeGreaterThan(160);
  });
});
