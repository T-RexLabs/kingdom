import {availableActivityContent} from "@/features/activity/activity-test-helpers";
import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { runQueryKeys } from "@/api/hooks-runs";
import { applyRunStreamEvent } from "./use-run-event-stream";
import { liveRunActivityQueryKey, type LiveRunActivityBuffer } from "./run-live-activity";
import { liveTimelineQueryKey } from "./run-live-timeline";
import type { ActivityItem } from "@/features/activity/activity-view";
import type { TimelineEvent } from "@/api/hooks-types";

function sseEvent(id: string, data: Record<string, unknown>) {
  return { id, type: "message", data: JSON.stringify(data) };
}

describe("applyRunStreamEvent activity routing", () => {
  it("routes attempt.activity into the per-attempt buffer and never onto the timeline", () => {
    const qc = new QueryClient();
    const applied = applyRunStreamEvent(
      qc,
      "run-1",
      sseEvent("evt-1", {
        event_type: "attempt.activity",
        event_id: "evt-1",
        run_event_seq: 5,
        attempt_seq: 3,
        created_at: "2026-06-14T10:00:00Z",
        attempt_id: "run-1:node-a:1",
        kind: "kingdom.reasoning", sequence:5, input:{availability:"not_provided"},output:{availability:"not_provided"},message:{availability:"not_provided"},
        activity_id: "part-1",
        label: "Thinking",
        reasoning:availableActivityContent("Considering the layout"),
      }),
    );

    expect(applied).toBe(true);
    const buffer = qc.getQueryData<LiveRunActivityBuffer>(liveRunActivityQueryKey("run-1")) ?? {};
    const items = buffer["run-1:node-a:1"] as ActivityItem[] | undefined;
    expect(items).toHaveLength(1);
    expect(items?.[0]).toMatchObject({ id: "part-1", kind: "thinking", detail: "Considering the layout" });
    // Must not pollute the coarse timeline.
    expect(qc.getQueryData(liveTimelineQueryKey("run-1"))).toBeUndefined();
  });

  it("keeps non-activity events on the timeline and out of the activity buffer", () => {
    const qc = new QueryClient();
    applyRunStreamEvent(
      qc,
      "run-1",
      sseEvent("evt-2", {
        event_type: "attempt.started",
        event_id: "evt-2",
        run_event_seq: 6,
        attempt_seq: 1,
        created_at: "2026-06-14T10:01:00Z",
        node_run_id: "nr-1",
      }),
    );

    expect(qc.getQueryData(liveRunActivityQueryKey("run-1"))).toBeUndefined();
    const timeline = qc.getQueryData<TimelineEvent[]>(liveTimelineQueryKey("run-1")) ?? [];
    expect(timeline).toHaveLength(1);
    expect(timeline[0].event_id).toBe("evt-2");
  });

  it("refetches the run's showcases when a showcase publish completes, and only then", () => {
    const qc = new QueryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const tool = (id: string, name: string, status: string) =>
      sseEvent(id, {
        event_type: "attempt.activity",
        event_id: id,
        created_at: "2026-06-14T10:00:00Z",
        attempt_id: "run-1:node-a:1",
        kind: "kingdom.tool", sequence: 7, activity_id: `part-${id}`, label: "Published Mockup",
        tool_call_id: "call-1", tool_name: name, tool_status: status,
        input: { availability: "not_provided" }, output: { availability: "not_provided" },
        reasoning: { availability: "not_provided" }, message: { availability: "not_provided" },
      });
    const showcaseRefetches = () =>
      invalidate.mock.calls.filter(([filters]) => JSON.stringify(filters?.queryKey) === JSON.stringify(runQueryKeys.showcases("run-1"))).length;

    applyRunStreamEvent(qc, "run-1", tool("evt-running", "showcase_publish", "running"));
    applyRunStreamEvent(qc, "run-1", tool("evt-read", "read", "completed"));
    expect(showcaseRefetches()).toBe(0);
    applyRunStreamEvent(qc, "run-1", tool("evt-done", "showcase_publish", "completed"));
    expect(showcaseRefetches()).toBe(1);
  });

  it("refetches the run's network hosts when a command or page call ends, and only then", () => {
    const qc = new QueryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const tool = (id: string, name: string, status: string) =>
      sseEvent(id, {
        event_type: "attempt.activity",
        event_id: id,
        created_at: "2026-06-14T10:00:00Z",
        attempt_id: "run-1:node-a:1",
        kind: "kingdom.tool", sequence: 7, activity_id: `part-${id}`, label: "npm install",
        tool_call_id: "call-1", tool_name: name, tool_status: status,
        input: { availability: "not_provided" }, output: { availability: "not_provided" },
        reasoning: { availability: "not_provided" }, message: { availability: "not_provided" },
      });
    const networkRefetches = () =>
      invalidate.mock.calls.filter(([filters]) => JSON.stringify(filters?.queryKey) === JSON.stringify(runQueryKeys.network("run-1"))).length;

    applyRunStreamEvent(qc, "run-1", tool("evt-running", "shell", "running"));
    applyRunStreamEvent(qc, "run-1", tool("evt-read", "read", "completed"));
    expect(networkRefetches()).toBe(0);
    applyRunStreamEvent(qc, "run-1", tool("evt-done", "shell", "completed"));
    applyRunStreamEvent(qc, "run-1", tool("evt-failed", "shell", "failed"));
    applyRunStreamEvent(qc, "run-1", tool("evt-error", "shell", "error"));
    applyRunStreamEvent(qc, "run-1", tool("evt-page", "page_open", "failed"));
    expect(networkRefetches()).toBe(4);
  });
});
