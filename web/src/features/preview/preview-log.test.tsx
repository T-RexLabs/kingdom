import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { PreviewLog } from "./preview-log";

function sizeLog(log: HTMLElement, scrollHeight: number) {
  Object.defineProperty(log, "scrollHeight", { configurable: true, value: scrollHeight });
  Object.defineProperty(log, "clientHeight", { configurable: true, value: 100 });
}

describe("PreviewLog", () => {
  it("follows new output, and keeps its place once scrolled up", () => {
    const { rerender } = render(<PreviewLog lines={["one"]} />);
    const log = screen.getByRole("log", { name: "Preview Output" });
    sizeLog(log, 500);
    rerender(<PreviewLog lines={["one", "two"]} />);
    expect(log.scrollTop).toBe(500);

    log.scrollTop = 120;
    log.dispatchEvent(new Event("scroll"));
    sizeLog(log, 600);
    rerender(<PreviewLog lines={["one", "two", "three"]} />);
    expect(log.scrollTop).toBe(120);

    log.scrollTop = 500;
    log.dispatchEvent(new Event("scroll"));
    sizeLog(log, 700);
    rerender(<PreviewLog lines={["one", "two", "three", "four"]} />);
    expect(log.scrollTop).toBe(700);
  });

  it("says when there is no output yet", () => {
    render(<PreviewLog lines={[]} />);
    expect(screen.getByText("No output yet.")).toBeTruthy();
  });
});
