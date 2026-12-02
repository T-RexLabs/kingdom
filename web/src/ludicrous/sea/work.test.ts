import { expect, it } from "vitest";
import { rexiePose } from "./work";

it("poses Rexie for the work, and only rests by the clock", () => {
  for (const time of ["day", "dusk", "night"] as const) {
    expect(rexiePose("waiting", time)).toBe("surprised");
    expect(rexiePose("shipped", time)).toBe("proud");
    expect(rexiePose("working", time)).toBe("spyglass");
  }
  expect(rexiePose("resting", "day")).toBe("fishing");
  expect(rexiePose("resting", "dusk")).toBe("fishing");
  expect(rexiePose("resting", "night")).toBe("dozing");
});
