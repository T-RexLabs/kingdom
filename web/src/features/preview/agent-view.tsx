import { useCallback, useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useAgentView, type PageOwner } from "@/api/hooks-browser";
import { invalidateRunQuerySurfaces } from "@/api/hooks-runs";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { statusBadgeClass } from "@/lib/status-system";
import { usePageVisible } from "@/lib/use-page-visible";
import { cn } from "@/lib/utils";
import { usePreview } from "./preview-context";
import { PreviewToolbar } from "./preview-toolbar";

const STATE_LABELS = { live: "Live", connecting: "Connecting", closed: "Closed", unavailable: "Unavailable" } as const;

/** The address an agent's page shows, as a path when it can be read as one. */
function pagePath(address: string) {
  try {
    const url = new URL(address);
    return url.pathname + url.search + url.hash;
  } catch {
    return address;
  }
}

/**
 * One agent's page, as the agent sees it, live: what it shows and where it
 * is. It is for watching; the agent alone acts on the page. Watching keeps
 * the run's browser running.
 */
export function AgentView({
  runId,
  owner,
  closed,
  header,
}: {
  runId: string;
  owner: PageOwner;
  /** The page closed while it was watched; it is not watched again. */
  closed: boolean;
  /** The pane's header, given where Open in New Tab leads now. */
  header(newTabHref: string | undefined): ReactNode;
}) {
  const { layout } = usePreview();
  const visible = usePageVisible() && layout !== "closed";
  const queryClient = useQueryClient();
  // A page that closed leaves the pane's list of browsers: the run's, and a
  // planner chat's list of the runs it opened.
  const planner = owner.kind === "planner";
  const onClosed = useCallback(() => {
    invalidateRunQuerySurfaces(queryClient, runId, ["browser"]);
    if (planner) void queryClient.invalidateQueries({ predicate: (query) => query.queryKey[0] === "planning-sessions" && query.queryKey[2] === "runs" });
  }, [queryClient, runId, planner]);
  const who = planner ? "the planner" : "the agent";
  const [attempt, setAttempt] = useState(0);
  const view = useAgentView(runId, owner, visible && !closed, onClosed, attempt);
  const state = closed || view.closed ? "closed" : view.unavailable ? "unavailable" : view.frame && view.connected ? "live" : "connecting";
  return (
    <>
      {header(view.page?.address)}
      <PreviewToolbar>
        <span
          className={cn(
            "inline-flex h-6 shrink-0 items-center gap-1.5 rounded-md px-2 text-xs font-medium",
            statusBadgeClass(state === "live" ? "running" : "cancelled"),
          )}
        >
          <span aria-hidden="true" className={cn("h-1.5 w-1.5 rounded-full bg-current", state === "live" && "motion-safe:animate-pulse")} />
          {STATE_LABELS[state]}
        </span>
        <span className="min-w-0 flex-1 truncate px-1.5 text-sm text-foreground-muted" title={view.page?.address}>
          {view.page ? pagePath(view.page.address) : ""}
        </span>
        {view.page && (
          <span className="hidden shrink-0 text-xs tabular-nums text-foreground-subtle @[24rem]:inline">
            {view.page.width} × {view.page.height}
          </span>
        )}
      </PreviewToolbar>
      <div className="flex min-h-0 flex-1 items-center justify-center overflow-hidden bg-background p-3">
        {state === "closed" ? (
          <p className="max-w-xs text-center text-sm text-foreground-muted">
            {planner ? "The planner closed its page when its turn ended." : "This agent closed its page when its step ended."}
          </p>
        ) : state === "unavailable" ? (
          <div className="flex max-w-xs flex-col items-center gap-3 text-center">
            <p role="alert" className="text-sm text-foreground-muted">
              This page can't be watched right now.
            </p>
            <Button type="button" variant="secondary" onClick={() => setAttempt((count) => count + 1)}>
              Retry
            </Button>
          </div>
        ) : view.frame ? (
          <img
            src={view.frame}
            alt={view.page?.title ? `What ${who} sees: ${view.page.title}` : `What ${who} sees`}
            width={view.frameWidth}
            height={view.frameHeight}
            className="block h-auto max-h-full w-auto max-w-full rounded-md border border-border object-contain shadow-sm"
          />
        ) : (
          <p role="status" className="flex items-center gap-2 text-sm text-foreground-muted">
            <Spinner className="h-4 w-4" />
            Waiting for {who}'s page…
          </p>
        )}
      </div>
    </>
  );
}
