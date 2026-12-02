import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { act, useEffect } from "react";
import { intersectAllObservers } from "@/test/setup";
import { SeaStrip } from "./sea-strip";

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
  const { SeaStrip: Fresh } = await import("./sea-strip");
  render(<Fresh time="day" playable />);
  await userEvent.click(screen.getByRole("button", { name: "Play Rexie Ahoy" }));
  expect(await screen.findByText(/The game couldn't be loaded/)).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
});
