import { ChevronRight, Github } from "lucide-react";
import { useId, useRef, useState, type ReactNode } from "react";
import { flushSync } from "react-dom";
import type { components } from "@/api/schema";
import { Button } from "@/components/ui/button";
import { readStored, writeStored } from "@/lib/stored";
import { cn } from "@/lib/utils";
import { ThemeIcon } from "@/theme";
import { openItemHeadline } from "./open-item-headline";
import { sourceAttention } from "./planning-source-attention";
import { AttentionPill, GitHubSourceRow, RunSourceRow } from "./planning-source-rows";
import { PlanningSourceUpdateReview } from "./planning-source-update-review";
import { revealInSourceList, SOURCE_LIST_ATTRIBUTE } from "./source-list-scroll";
import type { PlanningExternalSource, PlanningSourceWrites } from "./use-planning-source-writes";

type OpenItemOrigin = components["schemas"]["PlanningSessionOpenItemOrigin"];

const PEEK_LIMIT = 2;
const ROW_LIMIT = 4;

const foldKey = (sessionId: string) => `kingdom.planning-sources-open.${sessionId}`;

/**
 * Everything the planner reads besides the conversation: the run Open Item the
 * session follows up and its linked GitHub issues. It folds to one line so it
 * costs the chat no room until someone wants it, and the line still names the
 * sources and anything that needs attention.
 */
export function PlanningSources({
  sessionId,
  origin,
  sources,
  writes,
  attachmentPending,
  onChanged,
}: {
  sessionId: string;
  origin?: OpenItemOrigin;
  sources: PlanningExternalSource[];
  writes: PlanningSourceWrites;
  attachmentPending: boolean;
  onChanged: () => Promise<unknown>;
}) {
  const [open, setOpenState] = useState(() => readStored(() => localStorage, foldKey(sessionId)) === "open");
  const [showAll, setShowAll] = useState(false);
  const [reviewing, setReviewing] = useState<PlanningExternalSource>();
  const listID = useId();
  const listRef = useRef<HTMLDivElement>(null);
  const setOpen = (next: boolean) => {
    setOpenState(next);
    writeStored(() => localStorage, foldKey(sessionId), next ? "open" : "folded");
  };

  const recoveryPending = attachmentPending || writes.hasPendingRecovery;
  const recoveryNotice = writes.pendingRequest ? <SourceRequestRecovery writes={writes} onChanged={onChanged} onResolved={() => setReviewing(undefined)} /> : null;
  const count = (origin ? 1 : 0) + sources.length;
  if (count === 0 && !recoveryNotice) return null;

  const unreadable = sources.filter((source) => sourceAttention(source) === "unreadable").length;
  const updates = sources.filter((source) => sourceAttention(source) === "update").length;
  const peek: { key: string; icon: ReactNode; name: string }[] = [
    ...(origin ? [{ key: "run", icon: <ThemeIcon slot="nav.runs" size={12} className="shrink-0" />, name: openItemHeadline(origin.text) }] : []),
    ...sources.map((source) => ({
      key: source.link_id,
      icon: <Github aria-hidden="true" className="h-3 w-3 shrink-0" />,
      name: `${source.repository.split("/").pop()}#${source.issue_number}`,
    })),
  ];
  const rows: { key: string; row: ReactNode }[] = [
    ...(origin ? [{ key: "run", row: <RunSourceRow origin={origin} /> }] : []),
    ...sources.map((source) => ({
      key: source.link_id,
      row: (
        <GitHubSourceRow
          source={source}
          writes={writes}
          recoveryPending={recoveryPending}
          onReviewUpdate={() => setReviewing(source)}
          onChanged={onChanged}
        />
      ),
    })),
  ];
  const hiddenRows = showAll ? 0 : Math.max(0, rows.length - ROW_LIMIT);
  const toggleShowAll = () => {
    const revealing = !showAll;
    // Showing more scrolls the first revealed row into view inside the list; showing fewer returns to the top.
    flushSync(() => setShowAll(revealing));
    const list = listRef.current;
    if (!list) return;
    if (revealing) revealInSourceList(list.children[ROW_LIMIT]);
    else list.scrollTop = 0;
  };

  // The recovery notice keeps one place in the tree whether or not sources remain, so a request that resolves by
  // removing the last source doesn't remount it and drop focus or its progress.
  return (
    <section aria-label="Sources" className={cn("min-w-0 text-xs", count > 0 && "rounded-lg border border-accent/25 bg-accent/5")}>
      {count > 0 ? (
        <button
          type="button"
          aria-expanded={open}
          aria-controls={listID}
          onClick={() => setOpen(!open)}
          className="flex min-h-9 w-full min-w-0 items-center gap-2 px-3 py-1.5 text-left"
        >
          <ChevronRight aria-hidden="true" className={cn("h-3.5 w-3.5 shrink-0 text-foreground-muted transition-transform motion-reduce:transition-none", open && "rotate-90")} />
          <span className="font-medium text-foreground">Sources</span>
          <span className="rounded-full bg-accent/10 px-1.5 text-[10px] font-medium tabular-nums text-foreground-muted">{count}</span>
          {/* The peek repeats what the open list shows, so it is only there while folded. */}
          <span aria-hidden={open} className={cn("flex min-w-0 flex-1 items-center gap-3 overflow-hidden text-foreground-muted", open && "invisible")}>
            {peek.slice(0, PEEK_LIMIT).map((item, index) => (
              <span key={item.key} className={cn("min-w-0 items-center gap-1", index === 0 ? "flex" : "hidden sm:flex")}>
                {item.icon}
                <span className="truncate">{item.name}</span>
              </span>
            ))}
            {peek.length > PEEK_LIMIT ? <span className="hidden shrink-0 sm:inline">+{peek.length - PEEK_LIMIT}</span> : null}
          </span>
          {unreadable > 0 ? (
            <AttentionPill kind="unreadable">{unreadable} Unreadable</AttentionPill>
          ) : updates > 0 ? (
            <AttentionPill kind="update">
              {updates} {updates === 1 ? "Update" : "Updates"}
            </AttentionPill>
          ) : null}
        </button>
      ) : null}
      {/* An unresolved request is never folded away: nothing else about sources can change until it is resolved. */}
      {!reviewing && recoveryNotice ? <div className={cn(count > 0 && "px-3 pb-2")}>{recoveryNotice}</div> : null}
      <div id={listID} hidden={!open || count === 0} className="border-t border-accent/15">
        {/* The list scrolls inside the band past about four rows, so showing more or opening a row never pushes the
            chat off the page. Rows past the limit are hidden rather than unmounted, so a row busy with a check or a
            removal keeps its state. */}
        <div ref={listRef} {...{ [SOURCE_LIST_ATTRIBUTE]: "" }} className="relative max-h-44 divide-y divide-accent/15 overflow-y-auto overscroll-contain">
          {rows.map(({ key, row }, index) => (
            <div key={key} hidden={index >= rows.length - hiddenRows}>
              {row}
            </div>
          ))}
        </div>
        {rows.length > ROW_LIMIT ? (
          <div className="border-t border-accent/15 px-3 py-1">
            <Button type="button" variant="ghost" size="sm" onClick={toggleShowAll}>
              {showAll ? "Show Fewer" : `Show ${hiddenRows} More`}
            </Button>
          </div>
        ) : null}
      </div>
      {reviewing ? (
        <PlanningSourceUpdateReview
          recoveryNotice={recoveryNotice}
          source={reviewing}
          writes={writes}
          onClose={() => setReviewing(undefined)}
          onAdopted={async () => {
            setReviewing(undefined);
            await onChanged();
          }}
        />
      ) : null}
    </section>
  );
}

function SourceRequestRecovery({
  writes,
  onChanged,
  onResolved,
}: {
  writes: PlanningSourceWrites;
  onChanged: () => Promise<unknown>;
  onResolved: () => void;
}) {
  const [resolving, setResolving] = useState(false);
  const [error, setError] = useState("");
  const request = writes.pendingRequest;
  if (!request) return null;
  const resolve = async (work: () => Promise<unknown>, failure: string, resolved: boolean) => {
    setResolving(true);
    setError("");
    try {
      await work();
      if (resolved) onResolved();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : failure);
    } finally {
      setResolving(false);
    }
  };
  return (
    <div role="status" className="space-y-2 rounded-lg border border-status-warning/30 bg-status-warning/5 p-3 text-xs">
      <p>
        The {request.action} request for {request.label} has an unresolved outcome. Resolve this exact request before changing linked sources.
      </p>
      {writes.recoveryBlocked && <p>The authentication binding changed. Reading current source state does not retry or resolve the original request.</p>}
      <details>
        <summary className="cursor-pointer font-medium">Request Details</summary>
        <p className="mt-2 break-all">{writes.pendingKey}</p>
        <p className="mt-1 break-all">Source ID: {request.linkId}</p>
      </details>
      <div className="flex flex-wrap gap-2">
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={resolving}
          onClick={() =>
            void resolve(
              async () => {
                await writes.retry();
                await onChanged();
              },
              "The source request could not be resolved.",
              true,
            )
          }
        >
          Recover Source Request
        </Button>
        <Button type="button" variant="ghost" size="sm" disabled={resolving} onClick={() => void resolve(onChanged, "Source state could not be loaded.", false)}>
          Refresh Source State
        </Button>
      </div>
      {error && (
        <p role="alert" className="text-status-failed">
          {error}
        </p>
      )}
    </div>
  );
}
