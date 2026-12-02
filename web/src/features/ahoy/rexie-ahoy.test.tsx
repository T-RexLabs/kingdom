import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TestThemeProvider } from "@/test/theme-provider";
import type { GameOptions, Readout } from "./game";

// The game draws on canvases jsdom doesn't have: this dialog is tested against a stand-in that reports what a real one
// would, and the sound against one that only records what it was asked.
const game = {
  begin: vi.fn(), resume: vi.fn(), stop: vi.fn(), arrive: vi.fn(),
};
let options: GameOptions;
vi.mock("./game", () => ({ startGame: (_: unknown, given: GameOptions) => { options = given; return game; } }));
const sound = { setOn: vi.fn(), cue: vi.fn(), weather: vi.fn(), underwater: vi.fn(), close: vi.fn() };
vi.mock("./sound", () => ({ startSound: () => sound }));
// The passage is tested on its own (passage.test.ts): here the way in opens when a test says, the way out at once.
const fadeAway = vi.fn<(overlay: HTMLElement) => Promise<void>>(async () => {});
let open_: () => void = () => {};
vi.mock("./passage", () => ({
  rowOut: ({ opening }: { opening: () => void }) => new Promise<void>((resolve) => { open_ = () => { opening(); resolve(); }; }),
  fadeAway: (overlay: HTMLElement) => fadeAway(overlay),
}));
let reduced = false;
beforeEach(() => {
  reduced = false;
  vi.spyOn(window, "matchMedia").mockImplementation((query) => ({ matches: reduced && query.includes("reduce"), media: query }) as MediaQueryList);
});

const { default: RexieAhoy } = await import("./rexie-ahoy");

const readout = (r: Partial<Readout>): Readout => ({ state: "ready", gold: 0, leg: 0, ...r });
const report = (r: Partial<Readout>) => act(() => options.show(readout(r)));

function open(onClose = vi.fn()) {
  const { unmount } = render(<TestThemeProvider time="dusk"><RexieAhoy onClose={onClose} /></TestThemeProvider>);
  return { onClose, unmount };
}

beforeEach(() => { localStorage.clear(); vi.clearAllMocks(); });
afterEach(() => { vi.restoreAllMocks(); });
afterEach(() => { localStorage.clear(); });

describe("Rexie Ahoy", () => {
  it("opens as a dialog at Kingdom's time of day, and rows out from its first card once the sea is in", async () => {
    open();
    expect(screen.getByRole("dialog", { name: "Rexie Ahoy" })).toBeInTheDocument();
    expect(options.time).toBe("dusk");
    expect(screen.getByRole("button", { name: "Row Out" })).toBeDisabled();
    report({ state: "ready" });
    const row = screen.getByRole("button", { name: "Row Out" });
    await waitFor(() => expect(row).toHaveFocus());
    await userEvent.click(row);
    expect(game.begin).toHaveBeenCalledOnce();
  });

  it("says it's readying the boat, then says so if the sea couldn't load, with the way back", async () => {
    const { onClose } = open();
    expect(screen.getByRole("status")).toHaveTextContent("Readying the boat…");
    report({ state: "failed" });
    expect(screen.getByRole("alert")).toHaveTextContent("The sea couldn't be loaded.");
    expect(screen.queryByRole("button", { name: "Row Out" })).toBeNull();
    const back = screen.getAllByRole("button", { name: "Back to Port" })[0];
    await waitFor(() => expect(back).toHaveFocus());
    await userEvent.click(back);
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce());
  });

  it("shows the run's gold and leg while it's on, and focuses the stage so a key is a dive", async () => {
    open();
    report({ state: "playing", gold: 12, leg: 2 });
    expect(screen.getByText("12")).toBeInTheDocument();
    expect(screen.getByRole("list", { name: "The Mission" }).querySelector("[data-on]")).toHaveTextContent("Review");
    await waitFor(() => expect(document.querySelector(".ahoy-stage")).toHaveFocus());
    act(() => { options.flash("Leg 3: Review"); options.say("Leg 3 of 5: Review."); });
    expect(document.querySelector(".ahoy-banner")).toHaveTextContent("Leg 3: Review");
    expect(screen.getByText("Leg 3 of 5: Review.")).toHaveAttribute("aria-live", "polite");
  });

  it("carries on from its pause card", async () => {
    open();
    report({ state: "paused" });
    await userEvent.click(screen.getByRole("button", { name: "Carry On" }));
    expect(game.resume).toHaveBeenCalledOnce();
  });

  it("ends a run with what wrecked him and keeps the best haul in this browser", async () => {
    open();
    report({ state: "playing", gold: 9 });
    report({ state: "over", gold: 9, wreck: "school" });
    expect(screen.getByRole("heading", { name: "Schooled" })).toBeInTheDocument();
    expect(screen.getByText("Lost on the first leg, with 9 gold.")).toBeInTheDocument();
    expect(screen.getByText("Your first haul.")).toBeInTheDocument();
    expect(localStorage.getItem("kingdom:ahoy:best")).toBe("9");
    report({ state: "playing", gold: 0 });
    report({ state: "over", gold: 4, leg: 3, wreck: "mine" });
    expect(screen.getByText("Made it to Validate, with 4 gold.")).toBeInTheDocument();
    expect(screen.getByText("Your best is 9.")).toBeInTheDocument();
    report({ state: "playing", gold: 0 });
    report({ state: "over", gold: 30, leg: 5, wreck: "kraken" });
    expect(screen.getByText("Mission complete, with 30 gold.")).toBeInTheDocument();
    expect(screen.getByText("A new best (the last was 9).")).toBeInTheDocument();
    expect(localStorage.getItem("kingdom:ahoy:best")).toBe("30");
    await userEvent.click(screen.getByRole("button", { name: "Row Again" }));
    expect(game.begin).toHaveBeenCalledOnce();
  });

  it("is silent until sound is turned on, and remembers the choice", async () => {
    open();
    const toggle = screen.getByRole("button", { name: "Sound" });
    expect(toggle).toHaveAttribute("aria-pressed", "false");
    expect(sound.setOn).toHaveBeenLastCalledWith(false);
    expect(options.hear).toBe(sound);
    await userEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-pressed", "true");
    expect(sound.setOn).toHaveBeenLastCalledWith(true);
    expect(localStorage.getItem("kingdom:ahoy:sound")).toBe("on");
  });

  it("fades the game away on Back to Port, then closes", async () => {
    const { onClose } = open();
    await userEvent.click(screen.getAllByRole("button", { name: "Back to Port" })[0]);
    expect(fadeAway).toHaveBeenCalledWith(document.querySelector(".ui-modal-overlay"));
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce());
    // Once is enough: Escape on the way out doesn't start another.
    await userEvent.keyboard("{Escape}");
    expect(fadeAway).toHaveBeenCalledOnce();
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("closes at once with reduced motion", async () => {
    reduced = true;
    const { onClose } = open();
    await userEvent.keyboard("{Escape}");
    expect(onClose).toHaveBeenCalledOnce();
    expect(fadeAway).not.toHaveBeenCalled();
  });

  it("stops the game and closes its sound when it goes", async () => {
    open().unmount();
    expect(game.stop).toHaveBeenCalledOnce();
    await waitFor(() => expect(sound.close).toHaveBeenCalledOnce());
  });

  it("brings Rexie in from the strip it was opened from, and says when the game covers the page", async () => {
    // He rows in from the game's edge as it opens; until then the game shows nothing.
    const strip = document.createElement("div"), onShown = vi.fn();
    document.body.append(strip);
    render(<TestThemeProvider><RexieAhoy from={{ current: strip }} onShown={onShown} onClose={vi.fn()} /></TestThemeProvider>);
    expect(options.away).toBe(true);
    await waitFor(() => expect(document.querySelector(".ahoy-arriving")).not.toBeNull());
    expect(onShown).not.toHaveBeenCalled();
    await act(async () => open_());
    expect(onShown).toHaveBeenCalledOnce();
    expect(game.arrive).toHaveBeenCalledOnce();
    expect(document.querySelector(".ahoy-arriving")).toBeNull();
  });
});
