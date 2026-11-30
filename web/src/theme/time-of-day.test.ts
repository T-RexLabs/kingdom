import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { nextChoice, nextPeriodStart, readTimeChoice, timeAt, TimeOfDayClock } from "./time-of-day";

const at = (hour: number, minute = 0) => new Date(2026, 10, 30, hour, minute);

describe("time of day", () => {
  it.each([[0, "night"], [4, "night"], [5, "dusk"], [6, "dusk"], [7, "day"], [17, "day"], [18, "dusk"], [20, "dusk"], [21, "night"], [23, "night"]] as const)("is %i o'clock: %s", (hour, time) => {
    expect(timeAt(at(hour, 30))).toBe(time);
  });
  it("finds the next period's start, across midnight too", () => {
    expect(nextPeriodStart(at(6, 59))).toEqual(at(7));
    expect(nextPeriodStart(at(7))).toEqual(at(18));
    expect(nextPeriodStart(at(21, 5))).toEqual(new Date(2026, 11, 1, 5));
    expect(nextPeriodStart(at(2))).toEqual(at(5));
  });
  it("steps from following the clock through each time and back", () => {
    expect(["auto", "day", "dusk", "night"].map((choice) => nextChoice(choice as never))).toEqual(["day", "dusk", "night", "auto"]);
  });
});

describe("the clock", () => {
  beforeEach(() => { localStorage.clear(); vi.useFakeTimers(); });
  afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); });

  it("follows the clock across a period's start, waking only then", () => {
    vi.setSystemTime(at(17, 59));
    const clock = new TimeOfDayClock();
    const seen: string[] = [];
    const stop = clock.subscribe(() => seen.push(clock.getSnapshot().time));
    expect(clock.getSnapshot()).toEqual({ choice: "auto", time: "day" });
    expect(vi.getTimerCount()).toBe(1);
    vi.advanceTimersByTime(60_000);
    expect(seen).toEqual(["dusk"]);
    stop();
    expect(vi.getTimerCount()).toBe(0);
  });
  it("holds a pinned time, remembers it, and stops waking", () => {
    vi.setSystemTime(at(12));
    const clock = new TimeOfDayClock();
    const changes = vi.fn();
    const stop = clock.subscribe(changes);
    clock.choose("night");
    expect(clock.getSnapshot()).toEqual({ choice: "night", time: "night" });
    changes.mockClear();
    vi.advanceTimersByTime(24 * 3600_000);
    expect(changes).not.toHaveBeenCalled();
    expect(new TimeOfDayClock().getSnapshot().choice).toBe("night");
    clock.choose("auto");
    expect(clock.getSnapshot()).toEqual({ choice: "auto", time: "day" });
    stop();
  });
  it("looks at the clock again when the page is shown after the computer slept", () => {
    vi.setSystemTime(at(15));
    const clock = new TimeOfDayClock();
    const stop = clock.subscribe(() => {});
    vi.setSystemTime(at(20));
    expect(clock.getSnapshot().time).toBe("day");
    document.dispatchEvent(new Event("visibilitychange"));
    expect(clock.getSnapshot().time).toBe("dusk");
    stop();
  });
  it("follows a choice made in another tab", () => {
    vi.setSystemTime(at(12));
    const clock = new TimeOfDayClock();
    const stop = clock.subscribe(() => {});
    localStorage.setItem("kingdom:time-of-day:v1", "dusk");
    window.dispatchEvent(new StorageEvent("storage", { key: "kingdom:time-of-day:v1" }));
    expect(clock.getSnapshot().time).toBe("dusk");
    stop();
  });
  it("follows the clock when the browser can't remember, and still holds a pin for the visit", () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("blocked"); });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("blocked"); });
    vi.setSystemTime(at(22));
    expect(readTimeChoice()).toBe("auto");
    const clock = new TimeOfDayClock();
    expect(clock.getSnapshot().time).toBe("night");
    clock.choose("day");
    expect(clock.getSnapshot().time).toBe("day");
  });
  it("ignores an unknown stored choice", () => {
    localStorage.setItem("kingdom:time-of-day:v1", "noon");
    expect(readTimeChoice()).toBe("auto");
  });
});
