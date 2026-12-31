import { skipToken, useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { API_BASE, apiFetch, buildAuthHeaders } from "./client";
import { runQueryKeys } from "./hooks-runs";
import type { RunPreview } from "./hooks-types";
import { manualRefetchQueryOptions } from "./query-freshness";
import { subscribeSSE } from "@/lib/sse-stream";
import { newIdempotencyKey } from "@/lib/idempotency";
import { useEffect, useState } from "react";

/** As many output lines as the server keeps for a preview's status. */
export const PREVIEW_OUTPUT_LINES = 400;

/** What can be asked of a run's preview. */
export type PreviewAction = "start" | "stop" | "restart" | "reinstall";

/**
 * A run's live preview: its state, address and latest output. The event
 * stream keeps it current while someone follows it; without one it is
 * fetched when the page opens and when the run's activity suggests it may
 * have changed.
 */
export function useRunPreview(runId: string | null) {
  return useQuery({
    queryKey: runId ? runQueryKeys.preview(runId) : ["runs", "__none__", "preview"],
    queryFn: runId ? () => apiFetch<RunPreview>(`/runs/${runId}/preview`) : skipToken,
    ...manualRefetchQueryOptions,
    refetchOnMount: true,
  });
}

/** Adds output lines to the cached preview, keeping the newest. */
export function appendPreviewOutput(qc: QueryClient, runId: string, lines: readonly string[]) {
  qc.setQueryData<RunPreview>(runQueryKeys.preview(runId), (previous) =>
    previous ? { ...previous, output: [...previous.output, ...lines].slice(-PREVIEW_OUTPUT_LINES) } : previous,
  );
}

/**
 * Follows the run's preview while enabled, which makes this page a viewer:
 * a preview no one follows pauses after a while. Each status replaces the
 * cached preview, and each output line is added to it. Returns whether the
 * stream is open: while it is, it alone keeps the preview current.
 */
export function useRunPreviewEvents(runId: string, enabled: boolean): boolean {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    void subscribeSSE({
      url: `${API_BASE}/runs/${runId}/preview/events`,
      buildHeaders: () => buildAuthHeaders(),
      isTerminalEventType: () => false,
      signal: controller.signal,
      onConnectionChange: (connection) => setOpen(connection.state === "open"),
      onEvent: (event) => {
        try {
          if (event.type === "status") {
            qc.setQueryData<RunPreview>(runQueryKeys.preview(runId), JSON.parse(event.data) as RunPreview);
          } else if (event.type === "output") {
            appendPreviewOutput(qc, runId, [(JSON.parse(event.data) as { line: string }).line]);
          }
          return true;
        } catch {
          return false;
        }
      },
    }).catch(() => {});
    return () => {
      controller.abort();
      setOpen(false);
    };
  }, [enabled, qc, runId]);
  return enabled && open;
}

/**
 * Starts, stops, restarts or reinstalls the run's preview. The answer is the
 * preview when the request ended; an open event stream has already brought
 * that and maybe newer output, so the answer is kept only without one.
 */
export function useRunPreviewAction(runId: string, following: boolean) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (action: PreviewAction) =>
      apiFetch<RunPreview>(`/runs/${runId}/preview/${action}`, {
        method: "POST",
        headers: { "Idempotency-Key": newIdempotencyKey(`run-preview-${action}`) },
      }),
    onSuccess: (preview) => {
      if (!following) qc.setQueryData(runQueryKeys.preview(runId), preview);
    },
  });
}
