import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { RunPreview } from "@/api/hooks-types";
import { LiveAppView } from "./live-app-view";

const preview = vi.hoisted(() => ({ current: undefined as RunPreview | undefined }));
const mutate = vi.hoisted(() => vi.fn());
const action = vi.hoisted(() => ({ error: null as Error | null }));

vi.mock("@/api/hooks-preview", () => ({
  useRunPreview: () => ({ data: preview.current }),
  useRunPreviewEvents: () => true,
  useRunPreviewAction: () => ({ mutate, isPending: false, error: action.error }),
}));
vi.mock("./preview-context", () => ({ usePreview: () => ({ layout: "docked" }) }));

function show(state: RunPreview["state"], error: Error | null = null) {
  preview.current = { declared: true, state, output: [], url: "http://localhost:62269/" };
  action.error = error;
  return render(<LiveAppView runId="run_1" header={() => null} frameWidth="desktop" />);
}

describe("LiveAppView", () => {
  beforeEach(() => mutate.mockReset());

  it("starts a paused preview once when shown", () => {
    const view = show("paused");
    expect(mutate).toHaveBeenCalledExactlyOnceWith("start");
    view.rerender(<LiveAppView runId="run_1" header={() => null} frameWidth="desktop" />);
    expect(mutate).toHaveBeenCalledOnce();
    expect(screen.getByRole("heading", { name: "Resuming" })).toBeTruthy();
  });

  it("offers Start Preview when resuming failed, instead of waiting forever", () => {
    show("paused", new Error("the run's folder has no kingdom.yaml that declares a preview"));
    expect(screen.queryByRole("heading", { name: "Resuming" })).toBeNull();
    expect(screen.getByRole("button", { name: "Start Preview" })).toBeTruthy();
    expect(screen.getByRole("alert").textContent).toBe("The run's folder has no kingdom.yaml that declares a preview.");
  });

  it("frames the app on its own origin once it answers", () => {
    show("ready");
    const frame = screen.getByTitle("Live App");
    expect(frame.getAttribute("src")).toBe("http://localhost:62269/");
    expect(frame.getAttribute("sandbox")).toBe("allow-scripts allow-same-origin allow-forms allow-popups allow-modals");
  });
});
