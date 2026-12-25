import { useQueryClient } from "@tanstack/react-query";
import { useId } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { Loader2, MessagesSquare } from "lucide-react";
import type { RunDetailSummary } from "@/api/hooks";
import { Button } from "@/components/ui/button";
import { buttonVariants } from "@/components/ui/button-variants";
import { MarkdownBlock } from "@/components/ui/markdown-block";
import { useCreatePlanningSessionNavigation } from "@/features/work-orders/use-create-planning-session-navigation";
import { roleIdentity, useTheme } from "@/theme";

type RunOpenItems = RunDetailSummary["open_items"];
type RunOpenItem = RunOpenItems["items"][number];

const listFormat = new Intl.ListFormat("en", { style: "long", type: "conjunction" });

/**
 * What the run left for a person to approve, confirm, or decide. Open Items
 * never block a run; each names the steps that raised it, as the workflow
 * names them, and can be taken into Planning.
 */
export function RunOpenItems({ runId, openItems }: { runId: string; openItems: RunOpenItems }) {
  const { theme } = useTheme();
  return (
    <section aria-label="Open Items" className="space-y-4">
      <p className="text-sm text-foreground-muted">
        {openItems.summarized
          ? "These need a person to approve, confirm, or decide. The run didn't wait for them."
          : "These need a person to approve, confirm, or decide. The run didn't wait for them. Shown as each step raised them."}
      </p>
      <ol className="divide-y divide-border rounded-lg border border-border bg-surface">
        {openItems.items.map((item, index) => (
          <OpenItem key={index} runId={runId} item={item} raisedBy={listFormat.format(
            [...new Set(item.raised_by.map((source) => roleIdentity(theme, source.required_role).name))],
          )} />
        ))}
      </ol>
    </section>
  );
}

function OpenItem({ runId, item, raisedBy }: { runId: string; item: RunOpenItem; raisedBy: string }) {
  const textId = useId();
  return (
    <li className="space-y-2 px-4 py-4 sm:px-5">
      <div id={textId}>
        <MarkdownBlock content={item.text} className="text-[15px] leading-7 text-foreground" />
      </div>
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
        <p className="text-xs text-foreground-muted">Raised by {raisedBy}</p>
        <OpenItemPlanning runId={runId} item={item} describedBy={textId} />
      </div>
    </li>
  );
}

/**
 * Continues the item's planning session, or starts one that knows the run's
 * Work Order and the item.
 */
function OpenItemPlanning({ runId, item, describedBy }: { runId: string; item: RunOpenItem; describedBy: string }) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const createSession = useCreatePlanningSessionNavigation(JSON.stringify(["open-item", runId, item.text]));

  if (item.planning_session_id) {
    return (
      <Link
        to="/work-orders/planning/$sessionId"
        params={{ sessionId: item.planning_session_id }}
        aria-describedby={describedBy}
        className={buttonVariants({ variant: "outline", size: "sm" })}
      >
        <MessagesSquare className="h-3.5 w-3.5" aria-hidden="true" />
        Continue in Planning
      </Link>
    );
  }

  const discuss = async () => {
    try {
      // An unresolved earlier request is confirmed rather than sent again, so
      // one click never leaves two sessions behind.
      const session = createSession.hasRecovery
        ? await createSession.retryRecovery()
        : await createSession.mutateAsync({ open_item: { run_id: runId, text: item.text } });
      // The run offers this session from now on, without waiting for a refetch.
      queryClient.setQueryData<RunDetailSummary>(["runs", runId], (run) => run && {
        ...run,
        open_items: {
          ...run.open_items,
          items: run.open_items.items.map((other) => other.text === item.text ? { ...other, planning_session_id: session.planning_session_id } : other),
        },
      });
      await navigate({ to: "/work-orders/planning/$sessionId", params: { sessionId: session.planning_session_id } });
    } catch {
      // Shown below the button. The run's items may have changed since they
      // were read, so read them again.
      void queryClient.invalidateQueries({ queryKey: ["runs", runId], exact: true });
    }
  };

  return (
    <div className="flex flex-col items-end gap-1">
      <Button type="button" variant="outline" size="sm" aria-describedby={describedBy} onClick={() => void discuss()} disabled={createSession.isPending}>
        {createSession.isPending ? (
          <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
        ) : (
          <MessagesSquare className="h-3.5 w-3.5" aria-hidden="true" />
        )}
        {createSession.isPending ? "Starting..." : "Discuss in Planning"}
      </Button>
      {createSession.error ? (
        <p role="alert" className="text-xs text-status-failed">
          {createSession.error.message || "Couldn't start a planning session."}
        </p>
      ) : null}
    </div>
  );
}
