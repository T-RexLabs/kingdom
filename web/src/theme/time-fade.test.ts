import { afterEach, expect, it, vi } from "vitest";
import { fadeTimeChange } from "./time-fade";

const root = document.documentElement;
afterEach(() => {
  vi.restoreAllMocks();
  Reflect.deleteProperty(document, "startViewTransition");
  root.removeAttribute("data-time-fade");
});

/** A view transition that runs its update on the next tick and finishes (or fails) when told to. */
function fakeViewTransitions() {
  const ends: Array<() => void> = [];
  const fails: Array<(reason: Error) => void> = [];
  const start = vi.fn((update: () => void) => {
    let end!: () => void, fail!: (reason: Error) => void;
    const finished = new Promise<void>((resolve, reject) => { end = resolve; fail = reject; });
    ends.push(end);
    fails.push(fail);
    const updated = Promise.resolve().then(update);
    return { finished, updateCallbackDone: updated, ready: updated, skipTransition: vi.fn() } as unknown as ViewTransition;
  });
  Object.defineProperty(document, "startViewTransition", { configurable: true, value: start });
  return { start, ends, fails };
}

it("changes at once where the browser has no view transitions", () => {
  const commit = vi.fn();
  fadeTimeChange(commit);
  expect(commit).toHaveBeenCalledOnce();
  expect(root).not.toHaveAttribute("data-time-fade");
});

it("changes at once in a hidden tab, with nothing to see", () => {
  const { start } = fakeViewTransitions();
  vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
  const commit = vi.fn();
  fadeTimeChange(commit);
  expect(commit).toHaveBeenCalledOnce();
  expect(start).not.toHaveBeenCalled();
});

it("fades to the new time, marking the page until the last of several fades ends", async () => {
  const { start, ends } = fakeViewTransitions();
  const first = vi.fn(), second = vi.fn();
  fadeTimeChange(first);
  fadeTimeChange(second);
  expect(start).toHaveBeenCalledTimes(2);
  expect(root).toHaveAttribute("data-time-fade");
  await vi.waitFor(() => expect(second).toHaveBeenCalledOnce());
  expect(first).toHaveBeenCalledOnce();
  ends[0]();
  await Promise.resolve();
  expect(root).toHaveAttribute("data-time-fade");
  ends[1]();
  await vi.waitFor(() => expect(root).not.toHaveAttribute("data-time-fade"));
});

it("clears the mark when a fade fails, without an unhandled rejection", async () => {
  const { fails } = fakeViewTransitions();
  const unhandled = vi.fn();
  process.on("unhandledRejection", unhandled);
  try {
    const commit = vi.fn();
    fadeTimeChange(commit);
    fails[0](new Error("The transition was skipped."));
    await vi.waitFor(() => expect(root).not.toHaveAttribute("data-time-fade"));
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(unhandled).not.toHaveBeenCalled();
  } finally {
    process.off("unhandledRejection", unhandled);
  }
});
