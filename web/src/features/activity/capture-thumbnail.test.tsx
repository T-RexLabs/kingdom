import { fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Capture } from "@/api/hooks-types";
import { ActivityCapturesContext, captureName, useActivityCapture } from "./activity-capture-model";
import { CaptureLightbox } from "./capture-lightbox";
import type { ActivityItem } from "./activity-view";
import { CaptureThumbnail } from "./capture-thumbnail";

const capture = (id: string, callId: string, title: string, path = "/"): Capture => ({
  id,
  run_id: "run-1",
  attempt_id: "attempt-1",
  message_id: "msg-1",
  call_id: callId,
  address: `http://localhost:51182${path}`,
  title,
  width: 1280,
  height: 800,
  sha256: "a".repeat(64),
  size_bytes: 1024,
  url: `/runs/run-1/captures/${id}`,
  created_at: "2026-12-29T10:00:00Z",
});

const shots = [capture("cap-1", "call-1", "Home"), capture("cap-2", "call-2", "About"), capture("cap-3", "call-3", "", "/settings?tab=2")];

function Row({ item }: { item: ActivityItem }) {
  const shot = useActivityCapture(item);
  return shot ? <CaptureThumbnail capture={shot.capture} onOpen={shot.open} /> : <p>No Screenshot</p>;
}

const tool = (toolName: string, toolCallId: string): ActivityItem => ({ id: toolCallId, eventId: toolCallId, sequence: 1, kind: "tool", label: toolName, toolName, toolCallId });

describe("screenshots in agent activity", () => {
  it("shows a screenshot call's capture by its call, and nothing for other calls", () => {
    render(
      <ActivityCapturesContext value={{ captures: shots, open: () => {} }}>
        <Row item={tool("page_screenshot", "call-2")} />
        <Row item={tool("page_open", "call-1")} />
        <Row item={tool("page_screenshot", "call-unknown")} />
      </ActivityCapturesContext>,
    );
    const thumbnail = screen.getByRole("button", { name: "Open screenshot of About" });
    expect(within(thumbnail).getByText("1280 × 800")).toBeTruthy();
    expect(thumbnail.querySelector("img")?.getAttribute("src")).toContain("/runs/run-1/captures/cap-2");
    expect(screen.getAllByText("No Screenshot")).toHaveLength(2);
  });

  it("names a screenshot by its page's title, or else its path", () => {
    expect(captureName(shots[0])).toBe("Home");
    expect(captureName(shots[2])).toBe("/settings?tab=2");
  });

  it("opens a row's screenshot through the attempt's provider", () => {
    const opened: Capture[] = [];
    render(
      <ActivityCapturesContext value={{ captures: shots, open: (capture) => opened.push(capture) }}>
        <Row item={tool("page_screenshot", "call-1")} />
      </ActivityCapturesContext>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Open screenshot of Home" }));
    expect(opened.map((capture) => capture.id)).toEqual(["cap-1"]);
  });

  it("shows the full screenshot and steps through the attempt's others with the arrow keys", () => {
    render(<CaptureLightbox captures={shots} initial={shots[1]} onClose={() => {}} />);
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByRole("heading", { name: "About" })).toBeTruthy();
    expect(within(dialog).getByText("2 of 3")).toBeTruthy();
    fireEvent.keyDown(window, { key: "ArrowRight" });
    expect(within(dialog).getByRole("heading", { name: "/settings?tab=2" })).toBeTruthy();
    expect((within(dialog).getByRole("button", { name: "Next Screenshot" }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.keyDown(window, { key: "ArrowLeft" });
    fireEvent.keyDown(window, { key: "ArrowLeft" });
    expect(within(dialog).getByRole("heading", { name: "Home" })).toBeTruthy();
    expect(within(dialog).getByRole("link", { name: "Open in New Tab" }).getAttribute("href")).toContain("/runs/run-1/captures/cap-1");
  });
});
