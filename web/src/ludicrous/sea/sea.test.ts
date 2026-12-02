import { describe, expect, it } from "vitest";
import { sprite } from "./art";
import { scene } from "./scene";
import { seaLayers, shipPose, sprayLayout } from "./geometry";
import { advance, shipFrame, still, stripTransform } from "./motion";
import { clouds, placeSky } from "./sky";
import { times } from "@/theme/time-of-day";

describe("the ported sea", () => {
  it("rides the ship exactly where the homepage's own code does", () => {
    // Measured from the homepage's geometry.ts: the ship's pose at rest, over the calm near waves.
    expect(shipPose(0).y).toBeCloseTo(1704.1120689655172, 6);
    expect(shipPose(0).tilt).toBeCloseTo(-0.06429170874823527, 9);
    expect(seaLayers().swells.tileW).toBeCloseTo(1037.88, 2);
    expect(seaLayers().near.tileW).toBeCloseTo(1516.2, 2);
  });
  it("moves the water at fair weather's speeds and bobs the ship on its period", () => {
    const later = advance(still, 2);
    expect(later).toEqual({ near: 88, swells: 32, bob: 2 / 5.5 });
    expect(stripTransform(seaLayers().near, seaLayers().near.tileW)).toBe(stripTransform(seaLayers().near, 0));
    expect(shipFrame({ ...still, bob: 0.25 }).y).toBeCloseTo(shipPose(0).y + scene.fair.bob, 6);
  });
  it("lays out every spray picture the bow throws", () => {
    expect(sprayLayout().map((s) => s.name)).toEqual(["spray-large", "spray-medium", "spray-small", "droplets", "wash-large", "wash-medium", "wash-small"]);
  });
});

describe("the strip's sky", () => {
  const widths = [390, 768, 1280, 1920, 2560];
  const cases = times.flatMap((time) => widths.map((view) => ({ time, view, height: view < 600 ? 120 : 150 })));
  it.each(cases)("places the $time sky right at $view px", ({ time, view, height }) => {
    const k = height / (scene.band.bottom - scene.band.top), s = sprite("sky", time);
    const { pieces, body: [, bodyTop], radius } = placeSky(time, view, height, k);
    const [paint] = pieces, unit = paint.height / s.h, swellsTop = (seaLayers().swells.y - scene.band.top) * k;
    // The sky reaches both of the strip's edges, without a gap between its pieces.
    expect(paint.left + paint.width).toBeGreaterThanOrEqual(view);
    expect(Math.min(...pieces.map((p) => p.left))).toBeLessThanOrEqual(0);
    for (const [a, b] of pieces.slice(1).map((p, i) => [pieces[i], p])) expect(b.left + b.width).toBeGreaterThanOrEqual(a.left);
    // Its painted horizon stays under the swells, and its sun or moon is whole below the strip's top.
    expect(paint.top + s.horizon * unit).toBeGreaterThanOrEqual(swellsTop - 1);
    expect(bodyTop - radius).toBeGreaterThanOrEqual(0);
    // By day and at night the sun or moon is clear of the sea; at dusk it may set halfway into it.
    if (time === "dusk") expect(bodyTop).toBeLessThanOrEqual(swellsTop + radius * 0.5 + 1);
    else expect(bodyTop + radius).toBeLessThanOrEqual(swellsTop);
    // No outlined cloud in view is cut by the strip's top edge.
    const edge = -paint.top / paint.height, shown = [-paint.left / paint.width, (view - paint.left) / paint.width];
    for (const [l, r, top, bottom] of clouds[time]) if (r >= shown[0] && l <= shown[1]) expect(edge <= top || edge >= bottom).toBe(true);
  });
});
