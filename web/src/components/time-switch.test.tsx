import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { builtInThemes, themePackage } from "@/theme/contract";
import { ThemeProvider } from "@/theme/theme-provider";
import { TimeSwitch } from "./time-switch";

const pkg = themePackage({ manifest: builtInThemes.find((theme) => theme.id === "nautilus")!, sourceDigest: "a".repeat(64), resolvedDigest: "b".repeat(64) });
const client = {
  catalog: vi.fn(async () => ({ workspaceID: "workspace", sources: [], items: [{ id: pkg.manifest.id, version: pkg.manifest.version, name: pkg.manifest.name, builtin: true, resolvedDigest: pkg.resolvedDigest }] })),
  revision: vi.fn(async () => pkg),
};

beforeEach(() => {
  localStorage.clear();
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date(2026, 10, 30, 19));
});
afterEach(() => { vi.useRealTimers(); });

it("steps through following the clock, day, dusk, and night, repainting the page and saying what each shows", async () => {
  const user = userEvent.setup();
  const view = render(<ThemeProvider client={client}><TimeSwitch /></ThemeProvider>);
  const root = document.documentElement;
  const steps = [
    ["Time of day: dusk, following your clock. Switch to day", "dusk"],
    ["Time of day: day, pinned. Switch to dusk", "day"],
    ["Time of day: dusk, pinned. Switch to night", "dusk"],
    ["Time of day: night, pinned. Switch to following your clock", "night"],
  ] as const;
  expect(await screen.findByRole("button", { name: steps[0][0] })).toBeInTheDocument();
  expect(root).toHaveAttribute("data-time", "dusk");
  for (const [index, [name, time]] of steps.slice(1).entries()) {
    await user.click(screen.getByRole("button", { name: steps[index][0] }));
    expect(screen.getByRole("button", { name })).toHaveFocus();
    expect(screen.getByRole("status")).toHaveTextContent(name.split(". ")[0]);
    expect(root).toHaveAttribute("data-time", time);
    expect(root.style.getPropertyValue("--theme-canvas")).toBe(pkg.manifest.times[time].tokens.canvas);
  }
  await user.click(screen.getByRole("button", { name: steps[3][0] }));
  expect(screen.getByRole("button", { name: steps[0][0] })).toBeInTheDocument();
  expect(localStorage.getItem("kingdom:time-of-day:v1")).toBe("auto");
  view.unmount();
});

it("fades the page to the time chosen, committing the new time inside the fade", async () => {
  const updates: Array<() => void> = [];
  const start = vi.fn((update: () => void) => {
    updates.push(update);
    return { finished: new Promise<void>(() => {}) } as unknown as ViewTransition;
  });
  Object.defineProperty(document, "startViewTransition", { configurable: true, value: start });
  try {
    const user = userEvent.setup();
    const view = render(<ThemeProvider client={client}><TimeSwitch /></ThemeProvider>);
    const root = document.documentElement;
    await user.click(await screen.findByRole("button", { name: "Time of day: dusk, following your clock. Switch to day" }));
    expect(start).toHaveBeenCalledOnce();
    expect(root).toHaveAttribute("data-time-fade");
    expect(root).toHaveAttribute("data-time", "dusk");
    act(() => updates[0]());
    expect(root).toHaveAttribute("data-time", "day");
    expect(root.style.getPropertyValue("--theme-canvas")).toBe(pkg.manifest.times.day.tokens.canvas);
    expect(screen.getByRole("button", { name: "Time of day: day, pinned. Switch to dusk" })).toBeInTheDocument();
    view.unmount();
  } finally {
    Reflect.deleteProperty(document, "startViewTransition");
    document.documentElement.removeAttribute("data-time-fade");
  }
});
