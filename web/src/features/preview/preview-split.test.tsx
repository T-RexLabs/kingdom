import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { showcasesQueryKey, type ShowcaseListResponse, type ShowcaseScope } from "@/api/hooks";
import { FOCUS_PREVIEW_EVENT } from "@/hooks/use-keyboard-shortcuts";
import { TestThemeProvider } from "@/test/theme-provider";
import { PreviewProvider } from "./preview-provider";
import { PreviewSplit } from "./preview-split";
import { PreviewToggle } from "./preview-toggle";
import { ShowcaseCards } from "./showcase-cards";

// jsdom has no layout: every observed element reports the width a test sets.
let observers: { callback: ResizeObserverCallback; target: Element }[] = [];
const originalResizeObserver = globalThis.ResizeObserver;
function layOut(width: number) {
  act(() => {
    for (const { callback, target } of observers) {
      callback([{ target, contentRect: { width, height: 800 } } as unknown as ResizeObserverEntry], {} as ResizeObserver);
    }
  });
}

const scope: ShowcaseScope = { kind: "run", runId: "run-1" };
function version(n: number, attempt: string) {
  return {
    version: n,
    url: `http://localhost:49231/showcases/shc_${attempt}/${String(n).repeat(64).slice(0, 64)}`,
    sha256: String(n).repeat(64).slice(0, 64),
    size_bytes: 10,
    role: "builder",
    attempt_id: attempt,
    message_id: "msg",
    call_id: `call-${n}`,
    created_at: "2026-12-26T10:00:00Z",
  };
}
const list: ShowcaseListResponse = {
  showcases: [
    { id: "shc_login", title: "Login Flow", created_at: "2026-12-26T10:00:00Z", versions: [version(1, "attempt-1")] },
    { id: "shc_board", title: "Dashboard", created_at: "2026-12-26T10:01:00Z", versions: [version(1, "attempt-1"), version(2, "attempt-2")] },
  ],
};

function renderPage(children: ReactNode = null, showcases: ShowcaseListResponse = list) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(showcasesQueryKey(scope), showcases);
  return render(
    <QueryClientProvider client={client}>
      <TestThemeProvider>
        <PreviewProvider scope={scope}>
          <header>
            <PreviewToggle />
          </header>
          <PreviewSplit>
            <main>
              <button type="button">Page Action</button>
              {children}
            </main>
          </PreviewSplit>
        </PreviewProvider>
      </TestThemeProvider>
    </QueryClientProvider>,
  );
}

const pane = () => document.querySelector("aside[aria-label='Preview']") as HTMLElement;

describe("PreviewSplit", () => {
  beforeEach(() => {
    localStorage.clear();
    observers = [];
    globalThis.ResizeObserver = class {
      private readonly callback: ResizeObserverCallback;
      constructor(callback: ResizeObserverCallback) {
        this.callback = callback;
      }
      observe(target: Element) {
        observers.push({ callback: this.callback, target });
      }
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;
  });
  afterEach(() => {
    globalThis.ResizeObserver = originalResizeObserver;
  });

  it("stays closed until measured, then docks beside the page with a resize handle", () => {
    renderPage();
    expect(pane()).not.toBeVisible();
    layOut(1200);
    expect(pane()).toBeVisible();
    expect(pane()).not.toHaveAttribute("role", "dialog");
    const handle = screen.getByRole("separator", { name: "Resize preview" });
    const before = Number(handle.getAttribute("aria-valuenow"));
    fireEvent.keyDown(handle, { key: "ArrowLeft" });
    expect(Number(handle.getAttribute("aria-valuenow"))).toBeGreaterThan(before);
  });

  it("keeps the same frame element through close, reopen, expand and restore", async () => {
    const user = userEvent.setup();
    renderPage();
    layOut(1200);
    const frame = pane().querySelector("iframe");
    expect(frame).toHaveAttribute("sandbox", "allow-scripts allow-popups");
    expect(frame).toHaveAttribute("referrerpolicy", "no-referrer");
    await user.click(screen.getByRole("button", { name: "Close preview" }));
    expect(pane()).not.toBeVisible();
    await user.click(screen.getByRole("button", { name: "Preview" }));
    await user.click(screen.getByRole("button", { name: "Expand preview" }));
    expect(screen.queryByRole("button", { name: "Page Action" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Restore preview" }));
    expect(pane().querySelector("iframe")).toBe(frame);
  });

  it("marks a mockup the run kept from planning as such", () => {
    const kept = { version: 1, url: "http://localhost:49231/showcases/shc_kept/" + "a".repeat(64), sha256: "a".repeat(64), size_bytes: 10, message_id: "msg", call_id: "call-plan", created_at: "2026-12-26T09:00:00Z", from_planning: true };
    renderPage(null, { showcases: [{ id: "shc_kept", title: "Habit Tracker Mockup", created_at: "2026-12-30T10:00:00Z", versions: [kept] }] });
    layOut(1200);
    expect(within(pane()).getByText(/From Planning/)).toBeInTheDocument();
  });

  it("loads each version in a fresh frame, so switching adds no browser history", async () => {
    const user = userEvent.setup();
    renderPage();
    layOut(1200);
    await user.click(screen.getByRole("button", { name: "Preview Source" }));
    await user.click(screen.getByRole("option", { name: "Dashboard" }));
    const newest = pane().querySelector("iframe");
    expect(newest).toHaveAttribute("title", "Dashboard, version 2");
    await user.click(screen.getByRole("button", { name: "Showcase Version" }));
    await user.click(screen.getByRole("option", { name: "Version 1" }));
    expect(pane().querySelector("iframe")).toHaveAttribute("title", "Dashboard, version 1");
    expect(pane().querySelector("iframe")).not.toBe(newest);
  });

  it("opens as a sheet that holds focus and gives it back on Escape", async () => {
    const user = userEvent.setup();
    renderPage();
    layOut(500);
    expect(pane()).not.toBeVisible();
    const toggle = screen.getByRole("button", { name: "Preview" });
    await user.click(toggle);
    expect(pane()).toHaveAttribute("role", "dialog");
    expect(pane()).toContainElement(document.activeElement as HTMLElement);
    expect(screen.getByRole("main").closest("[inert]")).not.toBeNull();
    expect(screen.queryByRole("group", { name: "Page Width" })).toBeNull();
    await user.keyboard("{Escape}");
    expect(pane()).not.toBeVisible();
    expect(toggle).toHaveFocus();
    expect(screen.getByRole("main").closest("[inert]")).toBeNull();
  });

  it("shows each card where its version was published and opens that version", async () => {
    const user = userEvent.setup();
    renderPage(
      <>
        <section aria-label="First Attempt">
          <ShowcaseCards anchor={{ attemptId: "attempt-1" }} />
        </section>
        <section aria-label="Second Attempt">
          <ShowcaseCards anchor={{ attemptId: "attempt-2" }} />
        </section>
        <section aria-label="Planner Turn">
          <ShowcaseCards anchor={{ sourceRunId: "attempt-1" }} />
        </section>
      </>,
    );
    layOut(1200);
    const first = within(screen.getByRole("region", { name: "First Attempt" }));
    const second = within(screen.getByRole("region", { name: "Second Attempt" }));
    expect(first.getByRole("button", { name: /Login Flow/ })).toBeInTheDocument();
    expect(second.queryByRole("button", { name: /Login Flow/ })).toBeNull();
    expect(screen.getByRole("region", { name: "Planner Turn" })).toBeEmptyDOMElement();

    await user.click(first.getByRole("button", { name: /Dashboard/ }));
    expect(first.getByRole("button", { name: /Dashboard/ })).toHaveTextContent("Version 1");
    expect(pane().querySelector("iframe")).toHaveAttribute("title", "Dashboard, version 1");
    expect(first.getByRole("button", { name: /Dashboard/ })).toHaveAttribute("aria-current", "true");
    expect(second.getByRole("button", { name: /Dashboard/ })).not.toHaveAttribute("aria-current");

    await user.click(second.getByRole("button", { name: /Dashboard/ }));
    expect(pane().querySelector("iframe")).toHaveAttribute("title", "Dashboard, version 2");
    expect(second.getByRole("button", { name: /Dashboard/ })).toHaveAttribute("aria-current", "true");
  });

  it("opens on the Preview shortcut and moves focus into the pane", async () => {
    const user = userEvent.setup();
    renderPage();
    layOut(1200);
    await user.click(screen.getByRole("button", { name: "Close preview" }));
    act(() => {
      window.dispatchEvent(new Event(FOCUS_PREVIEW_EVENT));
    });
    expect(pane()).toBeVisible();
    expect(pane()).toContainElement(document.activeElement as HTMLElement);
  });
});
