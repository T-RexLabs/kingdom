import type { WhenRoundsRunOut } from "@/api/hooks";

export const WHEN_ROUNDS_RUN_OUT_LABELS: Record<WhenRoundsRunOut, string> = {
  pass_and_continue: "Pass and Continue",
  stop_and_ask: "Stop and Ask Me",
  keep_going: "Keep Going Until Approved",
};

/** How a review or validation gate's setting reads in a summary: Off, its round limit, or No Limit. */
export function gateRoundsLabel(enabled: boolean, rounds: number | undefined, whenRoundsRunOut: WhenRoundsRunOut | undefined, unknownRounds = "Limit Not Recorded"): string {
  if (!enabled) {
    return "Off";
  }
  if (whenRoundsRunOut === "keep_going") {
    return "No Limit";
  }
  if (rounds === undefined) {
    return unknownRounds;
  }
  return `${rounds} ${rounds === 1 ? "Round" : "Rounds"}`;
}
