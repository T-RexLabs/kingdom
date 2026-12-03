// The time of day Kingdom is shown at: the person's clock by default, or a time they pin. The periods are the
// homepage's, so Kingdom and t-rexlabs.com turn to dusk and night together.

export const times = ["day", "dusk", "night"] as const;
export type Time = (typeof times)[number];
export const timeNames: Record<Time, string> = { day: "Day", dusk: "Dusk", night: "Night" };
/** What a person can choose: a time, or `auto` to follow their clock. */
export type TimeChoice = Time | "auto";
const timeChoices: readonly TimeChoice[] = ["auto", ...times];
function isTimeChoice(value: unknown): value is TimeChoice {
  return typeof value === "string" && (timeChoices as readonly string[]).includes(value);
}

/** The hour each period starts: dusk around sunrise (5 to 7) and sunset (18 to 21), night between, day otherwise. */
const periods: readonly (readonly [number, Time])[] = [[5, "dusk"], [7, "day"], [18, "dusk"], [21, "night"]];

export function timeAt(date: Date): Time {
  const hour = date.getHours();
  let time: Time = "night";
  for (const [from, period] of periods) if (hour >= from) time = period;
  return time;
}
export function timeOf(choice: TimeChoice, now = new Date()): Time {
  return choice === "auto" ? timeAt(now) : choice;
}
/** The moment the next period starts, on the local clock. */
export function nextPeriodStart(date: Date): Date {
  const hour = periods.map(([from]) => from).find((from) => from > date.getHours());
  const next = new Date(date);
  if (hour === undefined) next.setDate(next.getDate() + 1);
  next.setHours(hour ?? periods[0][0], 0, 0, 0);
  return next;
}
/** The switch's order: Auto, then each time through the day, then back to Auto. */
export function nextChoice(choice: TimeChoice): TimeChoice {
  return timeChoices[(timeChoices.indexOf(choice) + 1) % timeChoices.length];
}

const choiceKey = "kingdom:time-of-day:v1";
/** The pinned time belongs to the person, not the workspace: one choice per browser. */
export function readTimeChoice(): TimeChoice {
  try {
    const stored = localStorage.getItem(choiceKey);
    return isTimeChoice(stored) ? stored : "auto";
  } catch {
    return "auto";
  }
}
function writeTimeChoice(choice: TimeChoice) {
  try {
    localStorage.setItem(choiceKey, choice);
  } catch { /* Not remembered; the choice holds for this visit. */ }
}

export type TimeOfDay = { choice: TimeChoice; time: Time };

/** Follows the clock while the choice is `auto`, waking once at each period's start rather than polling, and keeps
 * other tabs' choices in step. Timers don't run while a computer sleeps or a tab is frozen, and the clock itself can
 * move (a new time zone), so it looks again whenever the page is shown. A change of time is committed through `fade`,
 * which may hold it back until it can fade the page to it (time-fade.ts); until then the clock still shows the old
 * time, so nothing can paint the new one early. A change of choice alone commits at once. */
export class TimeOfDayClock {
  private state: TimeOfDay;
  /** The newest state asked for, which the shown one catches up with once its fade commits. */
  private target: TimeOfDay;
  private listeners = new Set<() => void>();
  private timer: ReturnType<typeof setTimeout> | undefined;
  /** The clock wakes only while someone is listening. */
  private started = false;
  private readonly fade: (commit: () => void) => void;
  constructor(fade: (commit: () => void) => void = (commit) => commit()) {
    this.fade = fade;
    const choice = readTimeChoice();
    this.state = this.target = { choice, time: timeOf(choice, new Date()) };
  }
  getSnapshot = () => this.state;
  subscribe = (listener: () => void) => {
    if (this.listeners.size === 0) this.start();
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
      if (this.listeners.size === 0) this.stop();
    };
  };
  /** Where the browser can't remember the choice, it still holds for this visit. */
  choose = (choice: TimeChoice) => {
    writeTimeChoice(choice);
    this.update(choice);
  };
  private update(choice: TimeChoice) {
    const next = { choice, time: timeOf(choice, new Date()) };
    // The timer and the page's return follow the newest choice, even while its commit waits for a fade.
    this.schedule(choice);
    if (next.choice === this.target.choice && next.time === this.target.time) return;
    this.target = next;
    const commit = () => {
      // A newer change has overtaken this one while it waited.
      if (this.target !== next) return;
      this.state = next;
      this.listeners.forEach((listener) => listener());
    };
    if (next.time === this.state.time) commit();
    else this.fade(commit);
  }
  private schedule(choice: TimeChoice) {
    clearTimeout(this.timer);
    this.timer = undefined;
    if (choice !== "auto" || !this.started) return;
    const now = new Date();
    this.timer = setTimeout(() => this.update("auto"), nextPeriodStart(now).getTime() - now.getTime());
  }
  private onStorage = (event: StorageEvent) => {
    if (event.key === choiceKey) this.update(readTimeChoice());
  };
  private onShown = () => {
    if (document.visibilityState === "visible") this.update(this.target.choice);
  };
  private start() {
    this.started = true;
    window.addEventListener("storage", this.onStorage);
    document.addEventListener("visibilitychange", this.onShown);
    this.update(readTimeChoice());
  }
  private stop() {
    this.started = false;
    window.removeEventListener("storage", this.onStorage);
    document.removeEventListener("visibilitychange", this.onShown);
    clearTimeout(this.timer);
    this.timer = undefined;
  }
}
