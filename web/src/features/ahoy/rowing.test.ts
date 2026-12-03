import { expect, it } from "vitest";
import { rowing } from "./rowing";

// The frames are cut from the homepage's doodle by edits that each must find what they change (rowing.ts throws
// otherwise), so a redrawn doodle fails here rather than in the game.
it("draws a stroke of the oar in twelve frames, from the doodle at twice its size", () => {
  expect(rowing.frames).toHaveLength(12);
  expect([rowing.width, rowing.height]).toEqual([1232, 1092]);
  const first = decodeURIComponent(rowing.frames[0]), turned = decodeURIComponent(rowing.frames[3]);
  expect(first).toContain('rotate(0.00 467 392)');
  expect(turned).not.toBe(first);
  expect(first).not.toContain("<title>");
  expect(first).toContain(".rx-wood{fill:#c08a52}");
});
