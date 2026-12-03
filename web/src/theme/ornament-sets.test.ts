import { expect, it } from "vitest";
import { ornamentSetProperties, type OrnamentSet } from "./ornament-sets";

const sets: OrnamentSet[] = ["cord", "gilt", "stars", "circuit", "window"];
const markup = (value: string) => value === "none" ? "" : decodeURIComponent(value.slice('url("data:image/svg+xml,'.length, -2));
/** A set's corner (for the cards rounded at the theme's own radius) and rule as the CSS receives them, back to markup
 *  ("" for a rule the CSS draws itself). */
const drawn = (set: OrnamentSet, radius = 10, border = 1) => {
  const properties = ornamentSetProperties(set, radius, border);
  return { corner: markup(properties["--ornament-corner"]), rule: markup(properties["--ornament-rule"]), properties };
};

it("hands every set's drawings to the CSS, each rule in the one box ornament-sets.css places", () => {
  for (const set of sets) {
    const { corner, rule } = drawn(set);
    expect(corner).toMatch(/^<svg /);
    if (rule) expect(rule).toContain('width="88" height="14"');
  }
  // Window draws its rule (a progress bar) in CSS from the theme's colours.
  expect(drawn("window").properties["--ornament-rule"]).toBe("none");
});

it("draws a corner for each of the cards' roundings, round each one's own inner curve", () => {
  for (const set of ["cord", "gilt", "stars", "circuit"] as const) {
    const { properties } = drawn(set, 10, 1);
    for (const suffix of ["", "-lg", "-xl", "-2xl"]) {
      expect(markup(properties[`--ornament-corner${suffix}`])).toMatch(/^<svg /);
      expect(properties[`--ornament-corner${suffix}-size`]).toMatch(/^\d+px$/);
    }
    // A rounder card's corner bends wider, so its drawing's box grows with it; its legs stay as short.
    const size = (suffix: string) => parseInt(properties[`--ornament-corner${suffix}-size`]);
    expect(size("-2xl")).toBeGreaterThan(size(""));
    expect(size("-2xl") - size("")).toBeLessThanOrEqual(10);
  }
  // Gilt's outer line follows the curve: the 2xl card's (radius 20, border 1) is 4px in, so its arc's radius is 15.
  expect(markup(drawn("gilt").properties["--ornament-corner-2xl"])).toContain("M4 19A15 15 0 0 1 19 4");
  // A square card gets a square corner.
  expect(markup(drawn("gilt", 0, 1).properties["--ornament-corner"])).toContain("M4 4A0 0 0 0 1 4 4");
});

it("keeps every corner in the card's margin: it reaches no more than 34px past the card's curve, at any rounding", () => {
  for (const set of ["cord", "gilt", "stars", "circuit"] as const) {
    for (const radius of [0, 10, 16]) {
      const { properties } = drawn(set, radius, 1);
      for (const [suffix, scale] of [["", 1], ["-lg", 1.25], ["-xl", 1.5], ["-2xl", 2]] as const) {
        const curve = Math.max(0, radius * scale - 1), size = parseInt(properties[`--ornament-corner${suffix}-size`]);
        expect(size - curve, `${set}${suffix} at radius ${radius}`).toBeLessThanOrEqual(34);
      }
    }
  }
});

it("keeps a single-colour set to one ink, so the theme's ornament colour fills it", () => {
  for (const set of ["gilt", "stars", "circuit"] as const) {
    const { corner, rule } = drawn(set);
    const colours = new Set(`${corner}${rule}`.match(/#[0-9a-f]{3,6}\b/gi));
    expect([...colours]).toEqual(["#000"]);
  }
});

it("draws the cord in the ship's own colours", () => {
  const { corner } = drawn("cord");
  for (const colour of ["#ecb34a", "#182633"]) expect(corner).toContain(colour);
});
