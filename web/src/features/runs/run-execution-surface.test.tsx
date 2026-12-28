import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type {
  RunDetailSummary,
  RunExecution,
  RunNodeAttemptHistoryItem,
  RunNodeExecution,
} from "@/api/hooks";
import { RunExecutionSurface } from "./run-execution-surface";

vi.mock("@/theme", async () => {
  const actual = await vi.importActual<typeof import("@/theme")>("@/theme");
  return {
    ...actual,
    useTheme: () => ({ theme: actual.builtInThemes[3] }),
    useRoleIdentity: (role: string) =>
      actual.roleIdentity(actual.builtInThemes[3], role),
    ThemeIcon: () => <span aria-hidden="true" />,
    RoleIdentity: ({ role }: { role: string }) => (
      <span>{actual.roleIdentity(actual.builtInThemes[3], role).name}</span>
    ),
  };
});

vi.mock("@/components/ui/relative-time", () => ({
  RelativeTime: ({ iso }: { iso: string }) => <span>{iso}</span>,
}));
vi.mock("./run-conversation", () => ({
  RunInstructions: () => <div>Complete dispatched instructions</div>,
  RunFinalResponse: () => <div>Canonical final response</div>,
  RunRuntimeResponse: () => <div>Runtime response</div>,
}));
vi.mock("./timeline-panel", () => ({
  TimelinePanel: () => <div data-testid="timeline-panel" />,
}));
vi.mock("./run-attempt-tasks", () => ({
  RunAttemptTasks: () => null,
}));
vi.mock("./run-execution-activity", () => ({
  RunExecutionActivity: ({ isVisible, isDetailLoading }: { isVisible: boolean; isDetailLoading: boolean }) => (
    <div data-testid="run-execution-activity" data-visible={isVisible} data-loading={isDetailLoading} />
  ),
}));

function execution(overrides: Partial<RunExecution> = {}): RunExecution {
  return {
    attempt_id: "attempt-current",
    node_run_id: "node-current",
    node_id: "implementation",
    attempt: 2,
    agent_id: "agent-1",
    required_role: "builder",
    execution_mode: "provider_backed",
    status: "running",
    queued_at: "2026-03-01T10:00:00Z",
    activity_at: "2026-03-01T10:01:00Z",
    updated_at: "2026-03-01T10:01:00Z",
    stop_retry_available: false,
    ...overrides,
  };
}

const run = {
  run_id: "run-1",
  work_order_id: "work order-1",
  work_order_title: "Phase 9",
  workflow_id: "work-order-v1",
  status: "running",
  display_state: "running",
  plan_state: "approved",
  created_at: "2026-03-01T10:00:00Z",
  updated_at: "2026-03-01T10:01:00Z",
  last_activity_at: "2026-03-01T10:01:00Z",
  autonomous_approvals: true,
  publish_mode: "direct",
  model_selection: { global: { model: "model" }, role_overrides: {} },
  tab_counts: {
    dag_nodes: 1,
    agents: 1,
    activity_events: 1,
    executions: 1,
    messages: 1,
  },
} as RunDetailSummary;

function node(overrides: Partial<RunNodeExecution> = {}): RunNodeExecution {
  return {
    node_id: "implementation",
    required_role: "builder",
    execution_ownership: "provider_backed",
    status: "running",
    attempt_count: 2,
    current_execution: execution(),
    ...overrides,
  };
}

function historyAttempt(
  overrides: Partial<RunNodeAttemptHistoryItem> = {},
): RunNodeAttemptHistoryItem {
  return {
    ...execution({
      attempt_id: "attempt-old",
      node_run_id: "node-old",
      attempt: 1,
      status: "failed",
      failure_text: "provider error",
    }),
    superseded: true,
    failure: {
      code: "llm_rate_limited",
      classification: "retryable",
      category: "provider",
      retryable: true,
      operator_text: "The provider rate limit was reached.",
    },
    retry_relationships: [
      {
        direction: "source",
        phase: "scheduled",
        trigger: "automatic_retry",
        reason_code: "llm_rate_limited",
        source_attempt_id: "attempt-old",
        source_node_run_id: "node-old",
        target_attempt_id: "attempt-current",
        target_node_run_id: "node-current",
        retry_index: 1,
        retry_max: 3,
        scheduled_at: "2026-03-01T10:02:00Z",
        last_updated_at: "2026-03-01T10:02:00Z",
      },
    ],
    token_usage: {
      input_tokens: 10,
      output_tokens: 20,
      total_tokens: 30,
      reasoning_tokens: 4,
      cache_read_tokens: 2,
      cache_write_tokens: 1,
    },
    provider_invocation_id: "inv-old",
    ...overrides,
  };
}

function renderSurface(
  overrides: Partial<Parameters<typeof RunExecutionSurface>[0]> = {},
) {
  const props: Parameters<typeof RunExecutionSurface>[0] = {
    run,
    nodes: [node()],
    attempts: [historyAttempt()],
    selectedNodeId: "implementation",
    selectedAttemptId: null,
    onSelectStep: vi.fn(),
    onSelectAttempt: vi.fn(),
    onSelectCurrentAttempt: vi.fn(),
    hasMoreAttempts: false,
    onLoadMoreAttempts: vi.fn(),
    isLoadingMoreAttempts: false,
    isHistoryLoading: false,
    detail: null,
    isDetailLoading: false,
    detailErrorMessage: null,
    onRetryDetail: vi.fn(),
    onRetryStop: vi.fn(),
    isStopRetryPending: false,
    stopRetryErrorMessage: null,
    ...overrides,
  };
  const view = render(<RunExecutionSurface {...props} />);
  return { ...props, view };
}

describe("focused execution inspector", () => {
  it("passes async detail readiness and conversation visibility to activity scrolling", async () => {
    const props = renderSurface({ isDetailLoading: true });
    const activity = screen.getByTestId("run-execution-activity");
    expect(activity).toHaveAttribute("data-visible", "true");
    expect(activity).toHaveAttribute("data-loading", "true");
    props.view.rerender(<RunExecutionSurface {...props} isDetailLoading={false} />);
    expect(activity).toHaveAttribute("data-loading", "false");
    await userEvent.click(screen.getByRole("tab", { name: "Instructions" }));
    expect(activity).toHaveAttribute("data-visible", "false");
    await userEvent.click(screen.getByRole("tab", { name: "Conversation" }));
    expect(activity).toHaveAttribute("data-visible", "true");
  });

  it("adds Final Response only for the exact settled attempt and preserves the mounted conversation", async () => {
    const props = renderSurface({
      detail: {
        ...execution(),
        settlement_status: "succeeded",
        output_status: "settled",
        output_text: "The final answer.",
      },
    });
    const conversation = screen.getByTestId("run-execution-activity");
    await userEvent.click(screen.getByRole("tab", { name: "Final Response" }));
    expect(props.onSelectAttempt).toHaveBeenCalledWith("attempt-current");
    expect(
      screen.getByRole("tabpanel", { name: "Final Response" }),
    ).toBeVisible();
    expect(conversation).not.toBeVisible();
    await userEvent.click(screen.getByRole("tab", { name: "Conversation" }));
    expect(screen.getByTestId("run-execution-activity")).toBe(conversation);
    expect(conversation).toBeVisible();
  });

  it("keeps instructions behind a tab and pins the first attempt while preserving the conversation", async () => {
    const props = renderSurface({
      nodes: [node({ attempt_count: 1 })],
      attempts: [],
    });
    expect(
      screen.queryByText("Complete dispatched instructions"),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Attempt Details" }),
    ).not.toBeInTheDocument();
    const conversation = screen.getByTestId("run-execution-activity");
    expect(conversation).toBeVisible();
    await userEvent.click(screen.getByRole("tab", { name: "Instructions" }));
    expect(props.onSelectAttempt).toHaveBeenCalledWith("attempt-current");
    expect(
      screen.getByRole("tabpanel", { name: "Instructions" }),
    ).toBeVisible();
    expect(screen.getByText("Complete dispatched instructions")).toBeVisible();
    expect(conversation).not.toBeVisible();
    await userEvent.click(screen.getByRole("tab", { name: "Conversation" }));
    expect(screen.getByTestId("run-execution-activity")).toBe(conversation);
    expect(conversation).toBeVisible();
  });
  it("follows the latest attempt while the next one has not started, then the new attempt", async () => {
    const latest = historyAttempt({ attempt_id: "attempt-latest", attempt: 2, status: "failed" });
    const props = renderSurface({
      nodes: [node({ status: "pending", attempt_count: 2, current_execution: undefined })],
      attempts: [historyAttempt(), latest],
    });
    const picker = screen.getByRole("button", { name: "Select attempt" });
    expect(picker).toHaveTextContent("Attempt 2 · Failed");
    expect(screen.getByText("Showing attempt 2. The next attempt has not started yet.")).toBeVisible();
    expect(screen.queryByText(/Historical Attempt/)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Return to/ })).not.toBeInTheDocument();
    await userEvent.click(picker);
    expect(screen.queryByRole("option", { name: /Current Step/ })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("option", { name: "Attempt 1 · Failed" }));
    expect(props.onSelectAttempt).toHaveBeenCalledWith("attempt-old");

    props.view.rerender(<RunExecutionSurface {...props} selectedAttemptId="attempt-old" />);
    expect(screen.getByText(/Historical Attempt 1/)).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: "Return to Latest Attempt" }));
    expect(props.onSelectCurrentAttempt).toHaveBeenCalledOnce();

    // Once the next attempt starts, following moves to it.
    props.view.rerender(<RunExecutionSurface {...props} nodes={[node({ attempt_count: 3, current_execution: execution({ attempt: 3 }) })]} />);
    expect(screen.queryByText(/next attempt/)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Select attempt" })).toHaveTextContent("Attempt 3 · Active · Current");
  });
  it("shows a step waiting for the Operator's round decision with its last round's attempt", () => {
    renderSurface({
      nodes: [node({ status: "awaiting_decision", attempt_count: 1, current_execution: undefined })],
    });
    expect(screen.getByText("Showing attempt 1. This step is waiting for your decision at the top of the run.")).toBeVisible();
    expect(screen.getByText("Waiting for You")).toBeVisible();
    expect(screen.queryByText(/next attempt/)).not.toBeInTheDocument();
  });
  it("says the next attempt did not start once the run has ended", () => {
    renderSurface({
      run: { ...run, status: "cancelled" },
      nodes: [node({ status: "cancelled", attempt_count: 1, current_execution: undefined })],
    });
    expect(screen.queryByRole("button", { name: "Select attempt" })).not.toBeInTheDocument();
    expect(screen.getByText("Showing attempt 1. The next attempt did not start.")).toBeVisible();
  });
  it("labels review and validation verdicts as rework while genuine errors remain failed", async () => {
    renderSurface({ attempts: [
      historyAttempt({ failure_code: "execution_review_rework" }),
      historyAttempt({ attempt_id: "validation-rework", attempt: 3, failure_code: "validation_gate_rework" }),
      historyAttempt({ attempt_id: "provider-error", attempt: 4, failure_code: "llm_rate_limited" }),
    ] });
    await userEvent.click(screen.getByRole("button", { name: "Select attempt" }));
    expect(screen.getByRole("option", { name: "Attempt 1 · Rework Requested" })).toBeVisible();
    expect(screen.getByRole("option", { name: "Attempt 3 · Rework Requested" })).toBeVisible();
    expect(screen.getByRole("option", { name: "Attempt 4 · Failed" })).toBeVisible();
  });
  it("keeps historical attempt selection keyboard accessible", async () => {
    const user = userEvent.setup();
    const props = renderSurface();
    const trigger = screen.getByRole("button", { name: "Select attempt" });
    await user.click(trigger);
    await waitFor(() =>
      expect(screen.getByRole("option", { name: /Attempt 2/ })).toHaveFocus(),
    );
    await user.keyboard("{End}{Enter}");
    expect(props.onSelectAttempt).toHaveBeenCalledWith("attempt-old");
    await waitFor(() => expect(trigger).toHaveFocus());
  });
  it("keeps the selected identity in compact controls and moves routine status prose into details", async () => {
    renderSurface();
    expect(
      screen.getByRole("button", { name: "Select workflow agent or step" }),
    ).toBeVisible();
    expect(
      screen.getByRole("button", { name: "Select attempt" }),
    ).toBeVisible();
    expect(
      screen.queryByRole("heading", { name: /Builder/ }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByText("This step is still running."),
    ).not.toBeInTheDocument();
    expect(screen.queryByText("Execution Details")).not.toBeInTheDocument();
  });
  it("shows one agent selector and an attempt selector only when more than one attempt exists", () => {
    renderSurface({ nodes: [node({ attempt_count: 1 })] });
    expect(
      screen.getByRole("button", { name: "Select workflow agent or step" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Select attempt" }),
    ).not.toBeInTheDocument();
  });
  it("switches to a historical attempt and preserves an explicit return to current", async () => {
    const props = renderSurface({ selectedAttemptId: "attempt-old" });
    expect(
      screen.getByRole("button", { name: "Select attempt" }),
    ).toHaveTextContent(/Attempt 1|Selected Attempt/);
    expect(
      screen.getByText(/Historical Attempt 1.*Superseded/),
    ).toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("button", { name: "Return to Current Attempt" }),
    );
    expect(props.onSelectCurrentAttempt).toHaveBeenCalledOnce();
  });
  it("never presents current evidence as a missing historical attempt", () => {
    renderSurface({ attempts: [], selectedAttemptId: "attempt-old" });
    expect(
      screen.getByRole("button", { name: "Select attempt" }),
    ).toHaveTextContent(/Attempt 1|Selected Attempt/);
    expect(screen.getByText("Selected Attempt")).toBeInTheDocument();
    expect(
      screen.queryByText("This step is still running."),
    ).not.toBeInTheDocument();
  });
  it("offers Try Stopping Again only for the current paused attempt", async () => {
    const props = renderSurface({
      nodes: [
        node({
          current_execution: execution({
            status: "paused",
            stop_retry_available: true,
          }),
        }),
      ],
    });
    await userEvent.click(screen.getByRole("button", { name: "Try Stopping Again" }));
    expect(props.onRetryStop).toHaveBeenCalledWith("attempt-current");
  });
  it("preserves failure/recovery evidence and exposes paged attempt history", async () => {
    const props = renderSurface({
      hasMoreAttempts: true,
      nodes: [
        node({
          recovery: {
            phase: "scheduled",
            trigger: "automatic_retry",
            reason_code: "llm_rate_limited",
            source_attempt_id: "attempt-current",
            source_node_run_id: "node-current",
            retry_index: 1,
            retry_max: 3,
            scheduled_at: "2026-03-01T10:02:00Z",
            last_updated_at: "2026-03-01T10:02:00Z",
          },
        }),
      ],
    });
    expect(
      screen.getByText("Automatic Recovery · Automatic retry 1 of 3"),
    ).toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("button", { name: "Load Older Attempts" }),
    );
    expect(props.onLoadMoreAttempts).toHaveBeenCalledOnce();
  });
  it("shows a failure Kingdom didn't retry with its reason on its own line", () => {
    renderSurface({
      nodes: [
        node({
          status: "failed",
          failure: {
            code: "llm_content_filtered",
            classification: "conditional_limited",
            category: "provider",
            retryable: true,
            operator_text: "Provider blocked the response",
          },
          current_execution: execution({ status: "failed", not_retried: "changed_something" }),
        }),
      ],
    });
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Provider blocked the response");
    expect(
      screen.getByText("Kingdom didn't retry it because the step had already changed files or run a command."),
    ).toBeInTheDocument();
    expect(alert).toHaveTextContent("Required Action: Rerun this step to start over. If the provider flags it again, start a new run with a reworded Work Order or another model.");
    expect(screen.queryByText(/Retries Exhausted/)).not.toBeInTheDocument();
  });
  it("shows why a step failed once its retries ran out", () => {
    renderSurface({
      nodes: [
        node({
          status: "failed",
          failure: {
            code: "llm_content_filtered",
            classification: "conditional_limited",
            category: "provider",
            retryable: true,
            operator_text: "Invalid prompt: your prompt was flagged as potentially violating our usage policy.",
          },
          recovery: { phase: "exhausted", trigger: "automatic_retry", reason_code: "llm_content_filtered", source_attempt_id: "a", source_node_run_id: "n", retry_index: 1, retry_max: 1, scheduled_at: "2026-03-01T10:00:00Z", last_updated_at: "2026-03-01T10:00:00Z" },
          current_execution: execution({ status: "failed" }),
        }),
      ],
    });
    expect(screen.getByText("Blocked by Content Policy")).toBeInTheDocument();
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Invalid prompt: your prompt was flagged as potentially violating our usage policy.");
    expect(alert).toHaveTextContent("Automatic Recovery · Automatic retry 1 of 1");
    expect(alert).toHaveTextContent("Required Action: Rerun this step to start over. If the provider flags it again, start a new run with a reworded Work Order or another model.");
  });
  it("keeps the exact historical settled attempt selected without another details action", () => {
    renderSurface({
      selectedAttemptId: "attempt-old",
      detail: {
        ...execution({
          attempt_id: "attempt-old",
          attempt: 1,
          status: "succeeded",
        }),
        settlement_status: "succeeded",
        output_status: "settled",
        output_text: "Historical answer",
      },
    });
    expect(
      screen.queryByRole("button", { name: "Attempt Details" }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Select attempt" }),
    ).toHaveTextContent(/Attempt 1|Selected Attempt/);
  });
});
