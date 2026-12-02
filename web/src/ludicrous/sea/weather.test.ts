import { describe, expect, it } from "vitest";
import { skyFor } from "./weather";

describe("the sky for each weather", () => {
  it("is the time's clear sky but in Rain and the Storm, which have their own for each time", () => {
    expect(skyFor("fair", "dusk")).toBe("dusk");
    expect(skyFor("hazy", "night")).toBe("night");
    expect(skyFor("rain", "day")).toBe("overcast");
    expect(skyFor("rain", "night")).toBe("overcast-night");
    expect(skyFor("storm", "dusk")).toBe("storm-dusk");
  });
});
