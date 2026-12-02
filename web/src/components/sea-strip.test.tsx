import { render as renderInto, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { act, useEffect, type ReactElement } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { intersectAllObservers } from "@/test/setup";
import { TestThemeProvider } from "@/test/theme-provider";
import { scene } from "@/ludicrous/sea/scene";
import type { ShipWork } from "@/ludicrous/sea/work";
import { SeaStrip } from "./sea-strip";

const render = (ui: ReactElement) => renderInto(<QueryClientProvider client={new QueryClient()}><TestThemeProvider>{ui}</TestThemeProvider></QueryClientProvider>);

// The crew's work is read on its own (features/runs/use-ship-work); here, only that Rexie shows it.
let work: ShipWork = "resting";
vi.mock("@/features/runs/use-ship-work", () => ({ useShipWork: () => work }));
// The workspace's snapshot, for the bottle's message.
vi.mock("@/api/client", async (original) => ({
  ...(await original<typeof import("@/api/client")>()),
  apiFetch: vi.fn(async () => ({ all_time_run_count: 3, window_minutes: 1440, overview: { succeeded_runs: 0, review_rework_rate: 0 }, recent_runs: [] })),
}));
beforeEach(() => {
  work = "resting";
  localStorage.clear();
  sessionStorage.clear();
});
afterEach(() => vi.restoreAllMocks());

// The game itself is tested on its own (features/ahoy); here, only that the strip opens and closes it.
vi.mock("@/features/ahoy/rexie-ahoy", () => ({
  default: function Game({ onShown, onClose }: { onShown: () => void; onClose: () => void }) {
    useEffect(() => onShown(), [onShown]);
    return <div role="dialog" aria-label="Rexie Ahoy"><button type="button" onClick={onClose}>Back to Port</button></div>;
  },
}));

it("is the button that opens Rexie Ahoy under a page header, and holds still while the game covers it", async () => {
  render(<SeaStrip time="day" playable />);
  const play = screen.getByRole("button", { name: "Play Rexie Ahoy" });
  const strip = document.querySelector(".sea-strip")!;
  expect(strip).toHaveAttribute("aria-hidden", "true");
  act(() => intersectAllObservers());
  expect(strip).toHaveAttribute("data-moving");
  await userEvent.click(play);
  expect(await screen.findByRole("dialog", { name: "Rexie Ahoy" })).toBeInTheDocument();
  await waitFor(() => expect(strip).not.toHaveAttribute("data-moving"));
  await userEvent.click(screen.getByRole("button", { name: "Back to Port" }));
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(strip).toHaveAttribute("data-moving");
});

it("is only decoration in a preview", () => {
  render(<SeaStrip time="night" held />);
  expect(screen.queryByRole("button")).not.toBeInTheDocument();
  expect(document.querySelector(".sea-strip")).toHaveAttribute("data-time", "night");
});

it("says so when the game can't be loaded, rather than failing the page", async () => {
  vi.resetModules();
  vi.doMock("@/features/ahoy/rexie-ahoy", () => { throw new Error("Failed to fetch dynamically imported module"); });
  // Fresh modules all round, so the providers are the ones the fresh strip reads.
  const [{ SeaStrip: Fresh }, { TestThemeProvider: Theme }, { QueryClient: Client, QueryClientProvider: Queries }] = await Promise.all([
    import("./sea-strip"), import("@/test/theme-provider"), import("@tanstack/react-query"),
  ]);
  renderInto(<Queries client={new Client()}><Theme><Fresh time="day" playable /></Theme></Queries>);
  await userEvent.click(screen.getByRole("button", { name: "Play Rexie Ahoy" }));
  expect(await screen.findByText(/The game couldn't be loaded/)).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
});

it("shows the crew's work in Rexie, and only a playable strip does", () => {
  work = "waiting";
  const { unmount } = render(<SeaStrip time="day" playable />);
  expect(document.querySelector(".sea-strip")).toHaveAttribute("data-work", "waiting");
  unmount();
  // A preview's Rexie rests.
  render(<SeaStrip time="day" />);
  expect(document.querySelector(".sea-strip")).toHaveAttribute("data-work", "resting");
});

it("opens Rexie Ahoy when \"ahoy\" is typed", async () => {
  render(<SeaStrip time="day" playable />);
  await userEvent.keyboard("ahoy");
  expect(await screen.findByRole("dialog", { name: "Rexie Ahoy" })).toBeInTheDocument();
});

/** A playable strip, moved on until its first bottle is well afloat. */
function floatBottle() {
  vi.spyOn(Math, "random").mockReturnValue(0);
  const frames: FrameRequestCallback[] = [];
  vi.spyOn(window, "requestAnimationFrame").mockImplementation((cb) => frames.push(cb));
  render(<SeaStrip time="day" playable />);
  expect(screen.queryByRole("button", { name: "Open the message in the bottle" })).not.toBeInTheDocument();
  act(() => intersectAllObservers());
  act(() => {
    for (let t = 0; t < (scene.bottle.first[0] + scene.bottle.rise * 2) * 1000; t += 40) frames.at(-1)!(t);
  });
  return screen.getByRole("button", { name: "Open the message in the bottle" });
}

it("now and then floats a message in a bottle, which opens over the strip and not the game", async () => {
  await userEvent.click(floatBottle());
  // Its Close button takes the focus, and a screen reader hears the line with it.
  const close = await screen.findByRole("button", { name: "Close" });
  expect(close).toHaveFocus();
  expect(close).toHaveAccessibleDescription("Rexie wrote this. He can't read. Please don't tell him.");
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  // Escape rolls it up, and the focus goes back to the strip.
  await userEvent.keyboard("{Escape}");
  expect(document.querySelector(".sea-bottle-note")).toBeNull();
  expect(screen.getByRole("button", { name: "Play Rexie Ahoy" })).toHaveFocus();
});

it("rolls the message up when the game opens", async () => {
  await userEvent.click(floatBottle());
  expect(await screen.findByRole("button", { name: "Close" })).toHaveFocus();
  await userEvent.keyboard("ahoy");
  expect(await screen.findByRole("dialog", { name: "Rexie Ahoy" })).toBeInTheDocument();
  expect(document.querySelector(".sea-bottle-note")).toBeNull();
});
