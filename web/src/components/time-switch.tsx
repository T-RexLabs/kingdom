import { Clock, Moon, Sun, Sunset } from "lucide-react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { useTheme } from "@/theme";
import { nextChoice, timeOf, type Time, type TimeChoice } from "@/theme/time-of-day";

const icons = { day: Sun, dusk: Sunset, night: Moon } as const;

/** How a choice reads, in a sentence: the time shown and whether the clock picked it. */
function describe(choice: TimeChoice, time: Time) {
  return choice === "auto" ? `${time}, following your clock` : `${time}, pinned`;
}

/** The sun and moon: one button that steps through following the clock, day, dusk, and night. It shows the time on
 * screen, with a small clock while the clock picks it; its name says the same, and each press is announced. */
export function TimeSwitch() {
  const { choice, time, chooseTime } = useTheme();
  const [announced, setAnnounced] = useState("");
  const next = nextChoice(choice);
  const Icon = icons[time];
  const label = `Time of day: ${describe(choice, time)}. Switch to ${next === "auto" ? "following your clock" : next}`;
  return <>
    <Button
      variant="ghost"
      size="icon"
      className="group relative shrink-0"
      onClick={() => {
        chooseTime(next);
        setAnnounced(`Time of day: ${describe(next, timeOf(next))}`);
      }}
      aria-label={label}
      title={label}
    >
      <Icon size={16} aria-hidden="true" />
      {choice === "auto" && <Clock size={9} strokeWidth={3} aria-hidden="true" className="absolute bottom-1.5 right-1.5 rounded-full bg-background transition-colors group-hover:bg-surface-raised" />}
    </Button>
    <span className="sr-only" role="status">{announced}</span>
  </>;
}
