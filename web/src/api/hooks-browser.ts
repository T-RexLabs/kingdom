import { skipToken, useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { subscribeSSE } from "@/lib/sse-stream";
import { API_BASE, apiFetch, buildAuthHeaders } from "./client";
import { runQueryKeys } from "./hooks-runs";
import { plannerKeys } from "@/features/work-orders/planner-query-keys";
import type { AgentPage, PlanningRunViewList, RunBrowser } from "./hooks-types";
import { manualRefetchQueryOptions } from "./query-freshness";

/**
 * A run's agent browser: its install and the pages its agents have open. The
 * run's stream refetches it when a page call finishes or an attempt changes,
 * and an Agent View that closes refetches it too, so it is never polled.
 */
export function useRunBrowser(runId: string | null) {
  return useQuery({
    queryKey: runId ? runQueryKeys.browser(runId) : ["runs", "__none__", "browser"],
    queryFn: runId ? () => apiFetch<RunBrowser>(`/runs/${runId}/browser`) : skipToken,
    ...manualRefetchQueryOptions,
    refetchOnMount: true,
  });
}

/**
 * The runs a planning session's planner opened, each with whether it has a
 * Live App and the planner's page in it, or none without a session. The
 * planner's stream refetches the list as it opens and leaves pages.
 */
export function usePlanningSessionRuns(sessionId: string | null) {
  return useQuery({
    queryKey: sessionId ? plannerKeys.runs(sessionId) : plannerKeys.pendingRuns(),
    queryFn: sessionId ? () => apiFetch<PlanningRunViewList>(`/planning-sessions/${sessionId}/runs`) : skipToken,
    ...manualRefetchQueryOptions,
    refetchOnMount: true,
  });
}

/**
 * Where the agent just acted on its page: the element it clicked, typed into
 * or pressed a key on, in the page's CSS pixels. seq tells one action from
 * the next on the same element.
 */
export type AgentPointer = { action: "click" | "type" | "press"; x: number; y: number; width: number; height: number; seq: number };

/** What an Agent View shows: the agent's page, the newest frame of it and where it acts. */
export type AgentViewState = {
  page?: AgentPage;
  pointer?: AgentPointer;
  /** The newest frame, as a data URL. */
  frame?: string;
  frameWidth?: number;
  frameHeight?: number;
  /** The agent's attempt ended, so its page is gone. */
  closed: boolean;
  /** The stream is open. */
  connected: boolean;
  /** The stream gave up reconnecting, as when Kingdom stopped. */
  unavailable: boolean;
};

const EMPTY_VIEW: AgentViewState = { closed: false, connected: false, unavailable: false };

/** Whose page in a run's browser: an agent's attempt, or a planner turn looking at the run. */
export type PageOwner = { kind: AgentPage["owner_kind"]; id: string };

/** Numbers pointers across streams, so a reconnected stream's first action never repeats the last one's. */
let pointerSeq = 0;

/**
 * Watches one agent's or the planner's page while enabled, which keeps the run's browser
 * running. Frames replace each other as they come.
 */
export function useAgentView(runId: string, owner: PageOwner, enabled: boolean, onClosed: () => void, attempt = 0): AgentViewState {
  const [view, setView] = useState<{ key: string; state: AgentViewState }>({ key: "", state: EMPTY_VIEW });
  // A new attempt watches again from the start.
  const { kind, id } = owner;
  const key = `${runId}/${kind}/${id}/${attempt}`;
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    const update = (change: Partial<AgentViewState>) =>
      setView((previous) => ({ key, state: { ...(previous.key === key ? previous.state : EMPTY_VIEW), ...change } }));
    void subscribeSSE({
      url: `${API_BASE}/runs/${runId}/browser/pages/${kind}/${encodeURIComponent(id)}/view`,
      buildHeaders: () => buildAuthHeaders(),
      isTerminalEventType: (type) => type === "closed",
      signal: controller.signal,
      onConnectionChange: (connection) => {
        if (connection.state === "failed") {
          // Perhaps the page closed before it could be watched: the list says.
          update({ connected: false, unavailable: true });
          onClosed();
          return;
        }
        update({ connected: connection.state === "open", ...(connection.state === "open" ? { unavailable: false } : {}) });
      },
      onEvent: (event) => {
        try {
          if (event.type === "page") {
            update({ page: JSON.parse(event.data) as AgentPage });
          } else if (event.type === "pointer") {
            const pointer = JSON.parse(event.data) as Omit<AgentPointer, "seq">;
            pointerSeq += 1;
            update({ pointer: { ...pointer, seq: pointerSeq } });
          } else if (event.type === "frame") {
            const frame = JSON.parse(event.data) as { data: string; width: number; height: number };
            update({ frame: `data:image/jpeg;base64,${frame.data}`, frameWidth: frame.width, frameHeight: frame.height });
          } else if (event.type === "closed") {
            update({ closed: true, connected: false });
            onClosed();
          }
          return true;
        } catch {
          return false;
        }
      },
    }).catch(() => {});
    return () => controller.abort();
  }, [enabled, key, kind, id, runId, onClosed]);
  return view.key === key ? view.state : EMPTY_VIEW;
}
