import { useCallback } from "react";
import { apiFetch } from "@/api/client";
import type { PlanningSessionDetail } from "@/api/hooks";
import type { components } from "@/api/schema";
import type { OutcomeOperation } from "@/lib/mutation-outcome";
import { usePlanningMutationJournal } from "./use-planning-mutation-journal";

export type PlanningExternalSource = PlanningSessionDetail["external_sources"][number];
export type ExternalRefreshResult = components["schemas"]["ExternalRefreshResult"];
export type SourceAction = "refresh" | "adopt" | "detach";
export type SourceResult =
  | ExternalRefreshResult
  | components["schemas"]["ExternalAdoptionResult"]
  | components["schemas"]["ExternalDetachmentResult"];
type SourceRequest = { action: SourceAction; linkId: string; label: string };

const sourceActionPath: Record<SourceAction, string> = {
  refresh: "refreshes",
  adopt: "adoptions",
  detach: "detachments",
};
const sourceOutcomeOperation: Record<SourceAction, OutcomeOperation> = {
  refresh: "external-source-refresh",
  adopt: "external-source-adopt",
  detach: "external-source-detach",
};

async function sendSourceRequest(request: SourceRequest, key: string): Promise<SourceResult> {
  return apiFetch(`/external-source-links/${encodeURIComponent(request.linkId)}/${sourceActionPath[request.action]}`, {
    method: "POST",
    headers: { "Idempotency-Key": key },
  });
}

export function sourceLabel(source: PlanningExternalSource) {
  return `${source.repository}#${source.issue_number}`;
}

/**
 * Refresh, adopt and detach for a session's linked issues. The session owns an
 * unresolved request even when the row it came from is gone, so attaching
 * another issue waits on it too.
 */
export function usePlanningSourceWrites(workspace: string, sessionId: string) {
  const journal = usePlanningMutationJournal(
    "planning-source-write",
    sendSourceRequest,
    JSON.stringify([workspace, sessionId]),
    (request) => sourceOutcomeOperation[request.action],
  );
  const { mutateAsync } = journal;
  const mutate = useCallback(
    (action: SourceAction, source: PlanningExternalSource) =>
      mutateAsync({ action, linkId: source.link_id, label: sourceLabel(source) }),
    [mutateAsync],
  );
  return { ...journal, mutate };
}

export type PlanningSourceWrites = ReturnType<typeof usePlanningSourceWrites>;
