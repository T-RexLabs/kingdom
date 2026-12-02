import { expect, it } from "vitest";
import { ornamentSetProperties, type OrnamentSet } from "./ornament-sets";

const sets: OrnamentSet[] = ["cord", "gilt", "stars", "circuit", "window"];
/** A set's corner and rule as the CSS receives them, back to markup ("" for a rule the CSS draws itself). */
const drawn = (set: OrnamentSet) => {
  const markup = (value: string) => value === "none" ? "" : decodeURIComponent(value.slice('url("data:image/svg+xml,'.length, -2));
  const properties = ornamentSetProperties(set);
  return { corner: markup(properties["--ornament-corner"]), rule: markup(properties["--ornament-rule"]) };
};

it("hands every set's drawings to the CSS, each rule in the one box ludicrous.css places", () => {
  for (const set of sets) {
    expect(ornamentSetProperties(set)["--ornament-corner"]).toMatch(/^url\("data:image\/svg\+xml,/);
    const { corner, rule } = drawn(set);
    expect(corner).toMatch(/^<svg /);
    if (rule) expect(rule).toContain('width="88" height="14"');
  }
  // Window draws its rule (a progress bar) in CSS from the theme's colours.
  expect(ornamentSetProperties("window")["--ornament-rule"]).toBe("none");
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
