import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setCSRFToken } from "@/api/client";
import { TestThemeProvider } from "@/test/theme-provider";
import { PlanningSources } from "./planning-sources";
import { usePlanningSourceWrites, type PlanningExternalSource } from "./use-planning-source-writes";

vi.mock("@/features/connections/external-source-comparison", () => ({
  ExternalSourceComparison: () => <div>Source Comparison</div>,
}));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params, search, ...props }: { children: ReactNode; to: string; params?: Record<string, string>; search?: Record<string, string> }) => (
    <a href={`${to.replace("$runId", params?.runId ?? "")}?${new URLSearchParams(search).toString()}`} {...props}>
      {children}
    </a>
  ),
}));

const source: PlanningExternalSource = {
  link_id: "source-1",
  provider: "github",
  repository: "owner/repo",
  issue_number: 1,
  title: "Plan the release",
  canonical_url: "https://github.com/owner/repo/issues/1",
  used_snapshot_id: "old",
  active_snapshot_id: "old",
  latest_snapshot_id: "latest",
  status: "changed",
};
const quiet = (number: number, title = `Issue ${number}`): PlanningExternalSource => ({
  ...source,
  link_id: `source-${number}`,
  issue_number: number,
  title,
  canonical_url: `https://github.com/owner/repo/issues/${number}`,
  latest_snapshot_id: "old",
  status: "unchanged",
});
const origin = {
  run_id: "run-1",
  run_title: "Travel Expense Policy",
  text: "**Record director approval**\n- Lodging USD 250 per night.",
};

function Band({ sources, origin: from, onChanged }: { sources: PlanningExternalSource[]; origin?: typeof origin; onChanged: () => Promise<unknown> }) {
  const writes = usePlanningSourceWrites("/project", "session-1");
  return <PlanningSources sessionId="session-1" origin={from} sources={sources} writes={writes} attachmentPending={false} onChanged={onChanged} />;
}

function tree(client: QueryClient, sources: PlanningExternalSource[], onChanged: () => Promise<unknown>, from?: typeof origin) {
  return (
    <QueryClientProvider client={client}>
      <TestThemeProvider>
        <Band sources={sources} origin={from} onChanged={onChanged} />
      </TestThemeProvider>
    </QueryClientProvider>
  );
}

function mount(sources: PlanningExternalSource[] = [source], onChanged = vi.fn(async () => undefined), options: { origin?: typeof origin; container?: HTMLElement } = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = render(tree(client, sources, onChanged, options.origin), { container: options.container });
  return { ...view, update: (next: PlanningExternalSource[]) => view.rerender(tree(client, next, onChanged, options.origin)) };
}

const band = () => screen.getByRole("button", { name: /^Sources/ });

async function startAction(user: ReturnType<typeof userEvent.setup>, action: string) {
  await user.click(band());
  await user.click(screen.getByRole("button", { name: /owner\/repo#1/ }));
  if (action === "refresh") await user.click(screen.getByRole("button", { name: "Check for Updates to owner/repo#1" }));
  if (action === "detach") {
    await user.click(screen.getByRole("button", { name: "Remove owner/repo#1" }));
    await user.click(screen.getByRole("button", { name: "Confirm removing owner/repo#1" }));
  }
  if (action === "adopt") {
    await user.click(screen.getByRole("button", { name: "Review Update" }));
    await user.click(screen.getByRole("button", { name: "Adopt Update" }));
  }
}

beforeEach(() => {
  sessionStorage.clear();
  localStorage.clear();
  setCSRFToken("token", "binding-original");
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  setCSRFToken("");
});

describe("PlanningSources", () => {
  it("shows nothing when the session has no sources", () => {
    const { container } = mount([]);
    expect(container).toBeEmptyDOMElement();
  });

  it("starts folded to one line that names two sources, counts the rest and sums what needs attention", () => {
    mount([source, { ...quiet(2), latest_snapshot_id: "newer" }, quiet(3), quiet(4)], undefined, { origin });
    expect(band()).toHaveAttribute("aria-expanded", "false");
    expect(band()).toHaveTextContent("Sources5Record director approvalrepo#1+3");
    expect(within(band()).getByText("2 Updates")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Open Item this session follows up", hidden: true })).not.toBeVisible();
  });

  it("puts an unreadable issue ahead of updates", () => {
    mount([source, { ...quiet(2), status: "deleted" }]);
    expect(within(band()).getByText("1 Unreadable")).toBeInTheDocument();
    expect(within(band()).queryByText(/Update/)).not.toBeInTheDocument();
  });

  it("remembers the fold for the session, and reads as folded when storage is unavailable", async () => {
    const user = userEvent.setup();
    const first = mount();
    await user.click(band());
    first.unmount();
    const second = mount();
    expect(band()).toHaveAttribute("aria-expanded", "true");
    second.unmount();

    const getItem = Storage.prototype.getItem;
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(function (this: Storage, key: string) {
      if (key.startsWith("kingdom.planning-sources-open.")) throw new Error("blocked");
      return getItem.call(this, key);
    });
    mount();
    expect(band()).toHaveAttribute("aria-expanded", "false");
  });

  it("lists the Open Item first, open with its way back to the run, then issues as one line each", async () => {
    const user = userEvent.setup();
    mount([source], undefined, { origin });
    await user.click(band());
    const item = screen.getByRole("region", { name: "Open Item this session follows up" });
    expect(within(item).getByRole("link", { name: "Open Run" })).toHaveAttribute("href", "/runs/run-1?tab=open_items");
    expect(within(item).getByText("Lodging USD 250 per night.")).toBeVisible();
    const issue = screen.getByRole("region", { name: "Linked GitHub source owner/repo#1" });
    expect(item.compareDocumentPosition(issue) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(issue).getAllByText("Plan the release")).toHaveLength(2);
    expect(within(issue).getByText("Update")).toBeInTheDocument();
    expect(within(issue).getByRole("button", { name: "Remove owner/repo#1", hidden: true })).not.toBeVisible();
    await user.click(within(issue).getByRole("button", { name: /owner\/repo#1/ }));
    expect(within(issue).getByRole("button", { name: "Remove owner/repo#1" })).toBeVisible();
  });

  it("offers Review Update only on the issue that has one, and asks before removing", async () => {
    const user = userEvent.setup();
    mount([source, quiet(2)]);
    await user.click(band());
    const changed = screen.getByRole("region", { name: "Linked GitHub source owner/repo#1" });
    const current = screen.getByRole("region", { name: "Linked GitHub source owner/repo#2" });
    await user.click(within(changed).getByRole("button", { name: /owner\/repo#1/ }));
    await user.click(within(current).getByRole("button", { name: /owner\/repo#2/ }));
    expect(within(changed).getByRole("button", { name: "Review Update" })).toBeVisible();
    expect(within(current).queryByRole("button", { name: "Review Update" })).not.toBeInTheDocument();
    // At phone width the header drops the title, so the opened row says it.
    expect(within(current).getAllByText("Issue 2")).toHaveLength(2);
    await user.click(within(current).getByRole("button", { name: "Remove owner/repo#2" }));
    expect(within(current).getByRole("button", { name: "Keep owner/repo#2" })).toBeVisible();
    expect(within(current).getByRole("button", { name: "Confirm removing owner/repo#2" })).toBeVisible();
  });

  it("says when a rate-limited check is worth retrying", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(JSON.stringify({ outcome: "rate_limited", snapshot_created: false, message: "GitHub rate limited the refresh.", retry_at: "2026-12-25T12:00:00Z" }), { status: 200 })),
    );
    const user = userEvent.setup();
    mount([quiet(1)]);
    await startAction(user, "refresh");
    expect(await screen.findByText("GitHub rate limited the refresh.")).toBeVisible();
    expect(screen.getByText(/^Retry after /)).toBeVisible();
  });

  it("keeps a row's work when Show Fewer hides it", async () => {
    const user = userEvent.setup();
    mount([quiet(1), quiet(2), quiet(3), quiet(4), quiet(5)]);
    await user.click(band());
    await user.click(screen.getByRole("button", { name: "Show 1 More" }));
    const last = screen.getByRole("region", { name: "Linked GitHub source owner/repo#5" });
    await user.click(within(last).getByRole("button", { name: /owner\/repo#5/ }));
    await user.click(within(last).getByRole("button", { name: "Remove owner/repo#5" }));
    await user.click(screen.getByRole("button", { name: "Show Fewer" }));
    await user.click(screen.getByRole("button", { name: "Show 1 More" }));
    expect(within(last).getByRole("button", { name: "Confirm removing owner/repo#5" })).toBeVisible();
  });

  it("shows four rows, then the rest on request inside a list that scrolls instead of growing", async () => {
    const user = userEvent.setup();
    mount([quiet(1), quiet(2), quiet(3), quiet(4)], undefined, { origin });
    await user.click(band());
    expect(screen.getAllByRole("region", { name: /Linked GitHub source|Open Item/ })).toHaveLength(4);
    await user.click(screen.getByRole("button", { name: "Show 1 More" }));
    const rows = screen.getAllByRole("region", { name: /Linked GitHub source|Open Item/ });
    expect(rows).toHaveLength(5);
    // The rows share one scroll container with a capped height, so the band stops growing.
    const list = rows[4].parentElement!.parentElement!;
    expect(rows.every((row) => row.parentElement!.parentElement === list)).toBe(true);
    expect(list).toHaveClass("max-h-44", "overflow-y-auto");
    expect(screen.getByRole("button", { name: "Show Fewer" })).toBeInTheDocument();
  });
});

describe("PlanningSources recovery", () => {
  it.each(["refresh", "detach"])("keeps exact %s recovery in view even when the band is folded", async (action) => {
    const fetchMock = vi
      .fn()
      .mockRejectedValueOnce(new TypeError("Connection lost"))
      .mockResolvedValueOnce(new Response(JSON.stringify({ status: "resolved" }), { status: 201 }));
    vi.stubGlobal("fetch", fetchMock);
    const user = userEvent.setup();
    mount();
    await startAction(user, action);
    await user.click(band());
    expect(band()).toHaveAttribute("aria-expanded", "false");
    await user.click(await screen.findByRole("button", { name: "Recover Source Request" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    expect(fetchMock.mock.calls[1][0]).toBe(fetchMock.mock.calls[0][0]);
    expect(new Headers(fetchMock.mock.calls[1][1]?.headers).get("Idempotency-Key")).toBe(new Headers(fetchMock.mock.calls[0][1]?.headers).get("Idempotency-Key"));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Recover Source Request" })).not.toBeInTheDocument());
  });

  it("keeps the recovery notice in place when its removal turns out to have taken the last source", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValueOnce(new TypeError("Connection lost")));
    const user = userEvent.setup();
    const view = mount();
    await startAction(user, "detach");
    const recover = await screen.findByRole("button", { name: "Recover Source Request" });
    view.update([]);
    expect(screen.getByRole("button", { name: "Recover Source Request" })).toBe(recover);
    expect(screen.queryByRole("button", { name: /^Sources/ })).not.toBeInTheDocument();
  });

  it("keeps exact adopt recovery reachable inside the review dialog", async () => {
    const fetchMock = vi
      .fn()
      .mockRejectedValueOnce(new TypeError("Connection lost"))
      .mockResolvedValueOnce(new Response(JSON.stringify({ status: "adopted" }), { status: 201 }));
    vi.stubGlobal("fetch", fetchMock);
    const user = userEvent.setup();
    const scene = document.getElementById("scene-root")!;
    mount([source], vi.fn(async () => undefined), { container: scene });
    await startAction(user, "adopt");
    const dialog = screen.getByRole("dialog", { name: "Review Source Update" });
    expect(scene).toHaveAttribute("inert");
    await user.click(await within(dialog).findByRole("button", { name: "Recover Source Request" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    expect(new Headers(fetchMock.mock.calls[1][1]?.headers).get("Idempotency-Key")).toBe(new Headers(fetchMock.mock.calls[0][1]?.headers).get("Idempotency-Key"));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Review Source Update" })).not.toBeInTheDocument());
  });

  it.each(["refresh", "adopt", "detach"])("retains the exact %s request across a fresh mount", async (action) => {
    const sent: { url: string; key: string; body: unknown }[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
        sent.push({ url: String(url), key: new Headers(init?.headers).get("Idempotency-Key") ?? "", body: init?.body });
        if (sent.length === 1) throw new TypeError("Connection lost");
        return new Response(
          JSON.stringify(action === "refresh" ? { outcome: "unchanged", snapshot_created: false } : { status: action === "adopt" ? "adopted" : "detached" }),
          { status: 201 },
        );
      }),
    );
    const user = userEvent.setup();
    const original = mount();
    await startAction(user, action);
    await waitFor(() => expect(sent).toHaveLength(1));
    original.unmount();
    // A detached link may already be absent from canonical source state.
    mount(action === "detach" ? [] : [source]);
    await user.click(screen.getByRole("button", { name: "Recover Source Request" }));
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]).toEqual(sent[0]);
    expect(sent[0].key).toMatch(/^kd1\./);
    await waitFor(() => expect(screen.queryByRole("button", { name: "Recover Source Request" })).not.toBeInTheDocument());
  });

  it.each(["unknown", "pending"])("keeps a source request unresolved after authentication changes when its outcome is %s", async (state) => {
    const fetchMock = vi
      .fn()
      .mockRejectedValueOnce(new TypeError("Connection lost"))
      .mockResolvedValueOnce(new Response(JSON.stringify({ state }), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    const user = userEvent.setup();
    const original = mount();
    await startAction(user, "refresh");
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    original.unmount();
    setCSRFToken("new-token", "binding-replacement");
    const readState = vi.fn(async () => undefined);
    mount([source], readState);
    await user.click(screen.getByRole("button", { name: "Recover Source Request" }));
    expect(await screen.findByText(new RegExp(`original request outcome is ${state}`))).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Refresh Source State" }));
    expect(readState).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(fetchMock.mock.calls[1][0]).toContain("operation=external-source-refresh");
    expect(fetchMock.mock.calls[1][1]?.method ?? "GET").toBe("GET");
    expect(screen.getByRole("button", { name: "Recover Source Request" })).toBeInTheDocument();
  });

  it.each(["refresh", "adopt", "detach"])("recovers the retained %s outcome after renewal without mutating a different source", async (action) => {
    const result = action === "refresh" ? { outcome: "unchanged", snapshot_created: false } : { status: action === "adopt" ? "adopted" : "detached" };
    const fetchMock = vi
      .fn()
      .mockRejectedValueOnce(new TypeError("Connection lost"))
      .mockResolvedValueOnce(new Response(JSON.stringify({ state: "completed", response_status: 201, response_body: result }), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    const user = userEvent.setup();
    const original = mount();
    await startAction(user, action);
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    const key = new Headers(fetchMock.mock.calls[0][1]?.headers).get("Idempotency-Key");
    original.unmount();
    setCSRFToken("new-token", "binding-replacement");
    const onChanged = vi.fn(async () => undefined);
    mount([{ ...source, link_id: "different-source", issue_number: 2 }], onChanged);
    await user.click(screen.getByRole("button", { name: "Recover Source Request" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Recover Source Request" })).not.toBeInTheDocument());
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(fetchMock.mock.calls[1][0]).toBe(`/api/v1/mutation-outcomes/${encodeURIComponent(key!)}?operation=external-source-${action}`);
    expect(fetchMock.mock.calls[1][1]?.method ?? "GET").toBe("GET");
    expect(onChanged).toHaveBeenCalledOnce();
  });
});
