import { Link } from "@tanstack/react-router";
import { ArrowUpRight, ChevronRight, ExternalLink, Github, Loader2, RefreshCw, Trash2 } from "lucide-react";
import { useId, useRef, useState, type ReactNode } from "react";
import { flushSync } from "react-dom";
import type { components } from "@/api/schema";
import { Button } from "@/components/ui/button";
import { buttonVariants } from "@/components/ui/button-variants";
import { MarkdownBlock } from "@/components/ui/markdown-block";
import { externalSourceFailureGuidance, externalSourceStatusNotice } from "@/features/connections/external-source-status";
import { safeGitHubIssueURL } from "@/features/connections/github-url";
import { cn } from "@/lib/utils";
import { ThemeIcon } from "@/theme";
import { openItemHeadline } from "./open-item-headline";
import { revealInSourceList } from "./source-list-scroll";
import { attentionFor, type SourceAttention } from "./planning-source-attention";
import {
  sourceLabel,
  type ExternalRefreshResult,
  type PlanningExternalSource,
  type PlanningSourceWrites,
} from "./use-planning-source-writes";

type OpenItemOrigin = components["schemas"]["PlanningSessionOpenItemOrigin"];

export function AttentionPill({ kind, children }: { kind: SourceAttention; children: ReactNode }) {
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center whitespace-nowrap rounded-full border px-2 py-0.5 text-[10px] font-medium",
        kind === "unreadable"
          ? "border-status-failed/40 bg-status-failed/10 text-status-failed"
          : "border-accent/30 bg-accent-subtle text-accent",
      )}
    >
      {children}
    </span>
  );
}

/**
 * One source as a single line that opens to its detail. Every kind shares this
 * header so a list of them reads as names, and only an opened row shows the
 * controls that belong to it.
 */
function SourceRow({
  label,
  icon,
  identity,
  summary,
  trailing,
  defaultOpen = false,
  children,
}: {
  label: string;
  icon: ReactNode;
  identity: ReactNode;
  summary: string;
  trailing?: ReactNode;
  defaultOpen?: boolean;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(defaultOpen);
  const bodyID = useId();
  const sectionRef = useRef<HTMLElement>(null);
  const toggle = () => {
    // Opening a row near the bottom of the list scrolls it into view, or it would look as if nothing happened.
    flushSync(() => setOpen(!open));
    if (!open) revealInSourceList(sectionRef.current);
  };
  return (
    <section ref={sectionRef} aria-label={label}>
      <div className="flex min-w-0 items-center gap-2 px-3 py-1">
        <button
          type="button"
          aria-expanded={open}
          aria-controls={bodyID}
          onClick={toggle}
          className="flex min-h-7 min-w-0 flex-1 items-center gap-2 text-left"
        >
          <ChevronRight
            aria-hidden="true"
            className={cn("h-3.5 w-3.5 shrink-0 text-foreground-muted transition-transform motion-reduce:transition-none", open && "rotate-90")}
          />
          {icon}
          <span className="min-w-0 truncate font-medium text-foreground sm:max-w-[45%] sm:shrink-0">{identity}</span>
          <span className="hidden min-w-0 truncate text-foreground-muted sm:block">{summary}</span>
        </button>
        {trailing ? <div className="flex shrink-0 items-center gap-1">{trailing}</div> : null}
      </div>
      {/* Hidden rather than unmounted, so a refresh or a removal in progress keeps its state while the row is closed. */}
      <div id={bodyID} hidden={!open} className="space-y-1.5 pb-2 pl-[2.625rem] pr-3">
        {children}
      </div>
    </section>
  );
}

export function RunSourceRow({ origin }: { origin: OpenItemOrigin }) {
  const headline = openItemHeadline(origin.text);
  return (
    <SourceRow
      label="Open Item this session follows up"
      icon={<ThemeIcon slot="nav.runs" size={14} className="shrink-0 text-accent" />}
      identity={<>From Run · {origin.run_title}</>}
      summary={headline}
      defaultOpen
      trailing={
        <Link
          to="/runs/$runId"
          params={{ runId: origin.run_id }}
          search={{ tab: "open_items" }}
          aria-label="Open Run"
          className={buttonVariants({ variant: "ghost", size: "sm" })}
        >
          <ArrowUpRight className="h-3 w-3" aria-hidden="true" />
          <span className="hidden sm:inline">Open Run</span>
        </Link>
      }
    >
      <MarkdownBlock content={origin.text} className="text-xs leading-5 text-foreground-muted" />
    </SourceRow>
  );
}

export function GitHubSourceRow({
  source,
  writes,
  recoveryPending,
  onReviewUpdate,
  onChanged,
}: {
  source: PlanningExternalSource;
  writes: PlanningSourceWrites;
  recoveryPending: boolean;
  onReviewUpdate: () => void;
  onChanged: () => Promise<unknown>;
}) {
  const [busy, setBusy] = useState<"refresh" | "detach" | "">("");
  const [error, setError] = useState("");
  const [confirmingRemoval, setConfirmingRemoval] = useState(false);
  const [refreshResult, setRefreshResult] = useState<ExternalRefreshResult>();
  const activeSnapshotID = source.active_snapshot_id ?? source.used_snapshot_id;
  const latestSnapshotID = refreshResult?.link?.latest_snapshot_id ?? source.latest_snapshot_id;
  const sourceStatus = refreshResult?.outcome ?? source.status;
  const updateAvailable = latestSnapshotID !== activeSnapshotID;
  const failureGuidance = externalSourceFailureGuidance(sourceStatus);
  const sourceURL = safeGitHubIssueURL(source.canonical_url, source.repository, source.issue_number);
  const label = sourceLabel(source);
  const attention = attentionFor(sourceStatus, updateAvailable);

  // The status is a label from Kingdom's status vocabulary, so it is rendered as
  // one rather than folded into a sentence. A live refresh result speaks for
  // itself and replaces it, and a source with nothing to report says nothing.
  const statusText = refreshResult?.message ?? externalSourceStatusNotice(sourceStatus, updateAvailable);

  const run = async (action: "refresh" | "detach", failure: string) => {
    setBusy(action);
    setError("");
    try {
      const result = await writes.mutate(action, source);
      if (action === "refresh" && "outcome" in result) setRefreshResult(result);
      await onChanged();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : failure);
    } finally {
      setBusy("");
    }
  };

  return (
    <SourceRow
      label={`Linked GitHub source ${label}`}
      icon={<Github aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-accent" />}
      identity={label}
      summary={source.title}
      trailing={attention ? <AttentionPill kind={attention}>{attention === "unreadable" ? "Unreadable" : "Update"}</AttentionPill> : null}
    >
      {/* The header drops the title at phone width, so the opened row says it. */}
      <p className="text-xs text-foreground sm:hidden">{source.title}</p>
      <div className="flex min-w-0 flex-wrap items-center gap-1">
        {sourceURL ? (
          <a href={sourceURL} target="_blank" rel="noopener noreferrer" className={buttonVariants({ variant: "ghost", size: "sm" })}>
            <ExternalLink className="h-3 w-3" aria-hidden="true" />
            Open on GitHub
          </a>
        ) : null}
        <Button
          type="button"
          variant="ghost"
          size="sm"
          aria-label={`Check for Updates to ${label}`}
          disabled={busy !== "" || recoveryPending}
          onClick={() => void run("refresh", "Could not refresh GitHub source")}
        >
          {busy === "refresh" ? <Loader2 className="h-3 w-3 animate-spin" /> : <RefreshCw className="h-3 w-3" />}
          Check for Updates
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          aria-label={`Remove ${label}`}
          disabled={busy !== "" || recoveryPending || confirmingRemoval}
          onClick={() => setConfirmingRemoval(true)}
        >
          <Trash2 className="h-3 w-3" />
          Remove
        </Button>
        {/* Review preserves the active snapshot until adoption succeeds. */}
        {updateAvailable ? (
          <Button type="button" size="sm" variant="outline" disabled={busy !== "" || recoveryPending} onClick={onReviewUpdate}>
            Review Update
          </Button>
        ) : null}
      </div>
      {statusText ? (
        <p className={cn("text-xs", failureGuidance ? "text-status-failed" : updateAvailable ? "text-accent" : "text-foreground-muted")}>{statusText}</p>
      ) : null}
      {/* Confirmation is the two buttons. The labels name the target for anyone
          who cannot see which row is asking. */}
      {confirmingRemoval ? (
        <div className="flex justify-end gap-2 rounded-md border border-border bg-surface-raised/40 px-2 py-1.5">
          <Button
            type="button"
            size="sm"
            variant="ghost"
            aria-label={`Keep ${label}`}
            disabled={busy !== "" || recoveryPending}
            onClick={() => setConfirmingRemoval(false)}
          >
            Cancel
          </Button>
          <Button
            type="button"
            size="sm"
            variant="destructive"
            aria-label={`Confirm removing ${label}`}
            disabled={busy !== "" || recoveryPending}
            onClick={() => void run("detach", "Could not remove the GitHub source")}
          >
            {busy === "detach" ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : null}
            Remove
          </Button>
        </div>
      ) : null}
      {error ? (
        <p role="alert" className="text-xs text-status-failed">
          {error}
        </p>
      ) : null}
      {failureGuidance && !refreshResult ? (
        <p role="status" className="text-xs text-status-failed">
          {failureGuidance}
        </p>
      ) : null}
      {/* Rate-limit timing is not a detail either: the person still has to know when retrying is worth it. */}
      {refreshResult?.retry_at ? (
        <p className="text-xs text-foreground-muted">Retry after {new Date(refreshResult.retry_at).toLocaleString()}.</p>
      ) : null}
    </SourceRow>
  );
}
