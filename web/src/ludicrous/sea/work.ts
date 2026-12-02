// What the crew's Missions are up to, all of them together, as the sea strip shows it: Rexie on the bowsprit takes a
// pose for it. The work never shows how well it's going (a failed Mission simply stops counting as working), only
// what it's doing, and the state that most needs you wins: one waiting for your decision, then one just home, then
// any at work, else none.
import type { Time } from "@/theme/time-of-day";
import type { RexiePose } from "./geometry";

export type ShipWork = "waiting" | "shipped" | "working" | "resting";

/** Rexie's pose for the work: only resting depends on the time (he dozes at night). */
export function rexiePose(work: ShipWork, time: Time): RexiePose {
  switch (work) {
    case "waiting": return "surprised";
    case "shipped": return "proud";
    case "working": return "spyglass";
    case "resting": return time === "night" ? "dozing" : "fishing";
  }
}
