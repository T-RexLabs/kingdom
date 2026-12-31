import type { PropsWithChildren } from "react";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { VirtuosoMockContext } from "react-virtuoso";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { apiFetch } from "@/api/client";
import { ActivityContentReader, ActivityHistory } from "./activity-history";
import { availableActivityContent } from "./activity-test-helpers";
import { mockActivityScrollGeometry } from "./activity-virtual-test-helpers";

vi.mock("@/api/client", () => ({ apiFetch: vi.fn() }));
const fetchMock = vi.mocked(apiFetch);
function wrapper() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return function Wrapper({ children }: PropsWithChildren) {
    return (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
  };
}

describe("full provider content", () => {
  let restoreGeometry: () => void;
  beforeEach(() => {
    fetchMock.mockReset();
    restoreGeometry = mockActivityScrollGeometry();
  });
  afterEach(() => restoreGeometry());
  it("reads immutable content lazily in exact pages without splitting or trimming text", async () => {
    const user = userEvent.setup();
    const text = "\n界😀 exact result\n";
    const content = { ...availableActivityContent(text), preview: "\n界" };
    fetchMock.mockResolvedValueOnce({
      text: "\n界",
      offset: 0,
      byte_length: content.byte_length,
      sha256: content.sha256,
      next_cursor: "page-two",
    });
    render(<ActivityContentReader label="Output" content={content} />, {
      wrapper: wrapper(),
    });
    expect(fetchMock).not.toHaveBeenCalled();
    await user.click(screen.getByText("Output"));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    fetchMock.mockResolvedValueOnce({
      text: "😀 exact result\n",
      offset: 4,
      byte_length: content.byte_length,
      sha256: content.sha256,
    });
    await user.click(
      await screen.findByRole("button", { name: "Load More Content" }),
    );
    await waitFor(() =>
      expect(document.querySelector("pre")?.textContent).toBe(text),
    );
    expect(fetchMock.mock.calls[1][1]?.params?.cursor).toBe("page-two");
  });
  it("distinguishes absent and explicit empty content without fetching either", () => {
    render(
      <>
        <ActivityContentReader
          label="Absent"
          content={{ availability: "not_provided" }}
        />
        <ActivityContentReader
          label="Empty"
          content={availableActivityContent("")}
        />
      </>,
      { wrapper: wrapper() },
    );
    expect(
      screen.getByText("Not supplied by the provider."),
    ).toBeInTheDocument();
    expect(
      screen.getByText("The provider supplied empty content."),
    ).toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });
  it("shows unloaded gaps explicitly and requests their scoped cursor", async () => {
    const user = userEvent.setup();
    const load = vi.fn().mockResolvedValue(undefined);
    render(
      <VirtuosoMockContext.Provider
        value={{ viewportHeight: 260, itemHeight: 52 }}
      >
        <ActivityHistory hasEnded={false}
          scopeKey="operation-a"
          items={[]}
          gaps={[
            {
              after: 0,
              through: 90,
              count: 80,
              cursor: "older",
              direction: "earlier",
            },
          ]}
          isLoadingMore={false}
          loadError={null}
          loadMore={load}
        />
      </VirtuosoMockContext.Provider>,
    );
    expect(
      await screen.findByText("80 earlier events are not loaded."),
    ).toBeInTheDocument();
    expect(screen.queryByText("80 Events Not Loaded")).not.toBeInTheDocument();
    await user.click(
      await screen.findByRole("button", { name: "Load Events" }),
    );
    expect(load).toHaveBeenCalledWith("older");
  });
  it("shows observed provider messages on inspection without expanding technical metadata", async () => {
    const content = availableActivityContent(
      "## Recommendation\nProceed with the page.",
    );
    fetchMock.mockResolvedValue({
      text: content.preview,
      offset: 0,
      byte_length: content.byte_length,
      sha256: content.sha256,
    });
    render(
      <VirtuosoMockContext.Provider
        value={{ viewportHeight: 400, itemHeight: 100 }}
      >
        <ActivityHistory hasEnded={false}
          scopeKey="attempt-message"
          items={[
            {
              id: "p",
              eventId: "e",
              sequence: 1,
              kind: "message",
              label: "Provider Message",
              invocationId: "inv",
              providerPartId: "part",
              messageContent: content,
            },
          ]}
          gaps={[]}
          isLoadingMore={false}
          loadError={null}
          loadMore={vi.fn()}
        />
      </VirtuosoMockContext.Provider>,
      { wrapper: wrapper() },
    );
    await userEvent.click(await screen.findByText("Provider Message"));
    expect(
      await screen.findByRole("heading", { name: "Recommendation" }),
    ).toBeVisible();
    expect(screen.getByText("Proceed with the page.")).toBeVisible();
    expect(screen.getByText("Provider Message")).toBeVisible();
    expect(screen.queryByText("Provider Observation")).not.toBeInTheDocument();
    expect(screen.queryByText(/bytes loaded/)).not.toBeInTheDocument();
    expect(screen.queryByText("inv")).not.toBeInTheDocument();
    expect(screen.queryByText("Event Details")).not.toBeInTheDocument();
    expect(screen.queryByText("Event ID")).not.toBeInTheDocument();
  });

  it("keeps incomplete message content and its continuation visible", async () => {
    const content = {
      ...availableActivityContent("First paragraph.\nSecond paragraph."),
      preview: "First paragraph.",
    };
    fetchMock.mockResolvedValue({
      text: content.preview,
      offset: 0,
      byte_length: content.byte_length,
      sha256: content.sha256,
      next_cursor: "next",
    });
    render(
      <ActivityContentReader
        label="Message"
        presentation="message"
        content={content}
      />,
      { wrapper: wrapper() },
    );
    expect(
      await screen.findByRole("button", { name: "Load More Content" }),
    ).toBeVisible();
    expect(
      screen.getByText(`16 of ${content.byte_length} bytes loaded.`),
    ).toBeVisible();
  });

  it.each(["todowrite", "todoread"])("summarizes the %s task snapshot in one row and keeps the exact list in its details", async (toolName) => {
    const content = availableActivityContent(JSON.stringify({ todos: [
      { content: "Inspect the existing route", status: "completed" },
      { content: "Implement the change", status: "in_progress" },
      { content: "Wait for review", status: "awaiting_review" },
    ] }));
    render(
      <VirtuosoMockContext.Provider value={{ viewportHeight: 400, itemHeight: 100 }}>
        <ActivityHistory hasEnded={false} scopeKey="tasks" items={[{
          id: "t", eventId: "e", sequence: 1, kind: "tool", toolName,
          label: "Tool Call", [toolName === "todowrite" ? "inputContent" : "outputContent"]: content,
        }]} gaps={[]} isLoadingMore={false} loadError={null} loadMore={vi.fn()} />
      </VirtuosoMockContext.Provider>,
      { wrapper: wrapper() },
    );
    const action = toolName === "todowrite" ? "Update Tasks" : "Read Tasks";
    await waitFor(() => expect(screen.getByText(`${action} · 1 of 3`)).toBeVisible());
    // The pinned task list owns the full snapshot; the feed stays one line per update.
    expect(screen.queryByText("Inspect the existing route")).not.toBeInTheDocument();
    await userEvent.click(screen.getByText(`${action} · 1 of 3`));
    await userEvent.click(screen.getByText(toolName === "todowrite" ? "Input" : "Output"));
    await waitFor(() => expect(screen.getByText("Inspect the existing route")).toBeVisible());
    expect(screen.getByText("1 of 3 Completed")).toBeVisible();
    expect(screen.getByText("In Progress")).toBeVisible();
    expect(screen.getByText("awaiting_review")).toBeVisible();
  });

  it("shows running tools quietly, and a tool cut off by the end of its attempt as Interrupted", async () => {
    const activity = (status?: string, hasEnded = false) => (
      <VirtuosoMockContext.Provider
        value={{ viewportHeight: 400, itemHeight: 100 }}
      >
        <ActivityHistory
          scopeKey="active-tool"
          items={[
            {
              id: "t",
              eventId: "e",
              sequence: 1,
              kind: "tool",
              toolName: "shell",
              label: "Tool Call",
              toolStatus: status,
            },
          ]}
          gaps={[]}
          isLoadingMore={false}
          loadError={null}
          loadMore={vi.fn()}
          hasEnded={hasEnded}
        />
      </VirtuosoMockContext.Provider>
    );
    const view = render(activity("running"), { wrapper: wrapper() });
    await waitFor(() =>
      expect(screen.getByLabelText("Tool running")).toBeVisible(),
    );
    view.rerender(activity());
    expect(screen.queryByLabelText("Tool running")).not.toBeInTheDocument();
    view.rerender(activity("running", true));
    expect(screen.getByText("Interrupted")).toBeVisible();
    expect(screen.queryByLabelText("Tool running")).not.toBeInTheDocument();
    view.rerender(activity("pending", true));
    expect(screen.getByText("Interrupted")).toBeVisible();
    view.rerender(activity("completed", true));
    expect(screen.queryByText("Interrupted")).not.toBeInTheDocument();
  });

  it("keeps raw commands out of the conversation until direct tool inspection", async () => {
    const command = "python3 - <<'PY'\nprint('exact command')\nPY";
    const content = availableActivityContent(JSON.stringify({ command }));
    fetchMock.mockResolvedValue({
      text: content.preview,
      offset: 0,
      byte_length: content.byte_length,
      sha256: content.sha256,
    });
    render(
      <VirtuosoMockContext.Provider
        value={{ viewportHeight: 400, itemHeight: 100 }}
      >
        <ActivityHistory hasEnded={false}
          scopeKey="tools"
          items={[
            {
              id: "t",
              eventId: "e",
              sequence: 1,
              kind: "tool",
              toolName: "shell",
              toolTitle: "python3 - <<'PY'…",
              label: command,
              toolStatus: "completed",
              inputContent: content,
            },
          ]}
          gaps={[]}
          isLoadingMore={false}
          loadError={null}
          loadMore={vi.fn()}
        />
      </VirtuosoMockContext.Provider>,
      { wrapper: wrapper() },
    );
    const summary = await screen.findByText("Run Command");
    expect(summary.closest("summary")).not.toHaveTextContent("python3");
    expect(screen.queryByText("completed")).not.toBeInTheDocument();
    expect(document.querySelector("pre")).toBeNull();
    await userEvent.click(summary);
    await userEvent.click(screen.getByText("Input"));
    await waitFor(() =>
      expect(document.querySelector("pre")?.textContent).toBe(content.preview),
    );
    expect(screen.queryByText("Event ID")).not.toBeInTheDocument();
    expect(screen.queryByText("Event Details")).not.toBeInTheDocument();
    expect(screen.queryByText("completed")).not.toBeInTheDocument();
  });

  it("shows provider reasoning as a readable excerpt and expands complete text in one step", async () => {
    const fullText = "I will check the route and then the exact failure.";
    const content = { ...availableActivityContent(fullText), preview: "I will check the route" };
    fetchMock.mockResolvedValue({
      text: fullText,
      offset: 0,
      byte_length: content.byte_length,
      sha256: content.sha256,
    });
    render(
      <VirtuosoMockContext.Provider
        value={{ viewportHeight: 400, itemHeight: 100 }}
      >
        <ActivityHistory hasEnded={false}
          scopeKey="reasoning"
          items={[
            {
              id: "r",
              eventId: "e",
              sequence: 1,
              kind: "thinking",
              label: "Thinking",
              reasoningContent: content,
            },
          ]}
          gaps={[]}
          isLoadingMore={false}
          loadError={null}
          loadMore={vi.fn()}
        />
      </VirtuosoMockContext.Provider>,
      { wrapper: wrapper() },
    );
    await waitFor(() =>
      expect(screen.getByText(content.preview!)).toBeVisible(),
    );
    expect(fetchMock).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "Read More" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledOnce());
    expect(screen.getByText(fullText)).toBeVisible();
    expect(screen.queryByText("Provider Reasoning")).not.toBeInTheDocument();
  });

  it("keeps planner provider messages as optional inspection instead of a second automatic reply", async () => {
    const content = availableActivityContent("Canonical reply text");
    render(
      <VirtuosoMockContext.Provider
        value={{ viewportHeight: 400, itemHeight: 100 }}
      >
        <ActivityHistory hasEnded={false}
          scopeKey="planner-message"
          items={[
            {
              id: "p",
              eventId: "e",
              sequence: 1,
              kind: "message",
              label: "Provider Message",
              messageContent: content,
            },
          ]}
          gaps={[]}
          isLoadingMore={false}
          loadError={null}
          loadMore={vi.fn()}
        />
      </VirtuosoMockContext.Provider>,
      { wrapper: wrapper() },
    );
    expect(
      (await screen.findByText("Provider Message")).closest("details"),
    ).not.toHaveAttribute("open");
    expect(screen.queryByText("Canonical reply text")).not.toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
