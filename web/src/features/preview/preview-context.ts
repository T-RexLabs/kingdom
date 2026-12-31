import { createContext, useContext } from "react";
import { agentSourceId, versionPublishedAt, type ShowcaseAnchor, type ShowcaseSource, type ShowcaseVersionView } from "./preview-model";
import type { PreviewState } from "./preview-state";

export type PreviewContextValue = PreviewState & {
  /** DOM id of the pane, for the controls that open it. */
  paneId: string;
  /** The run whose Live App the pane can show, or null on a planning page. */
  runId: string | null;
  showcases: ShowcaseSource[];
  /** Refetches the browser pages the pane lists: the run's, or those of the runs a planner chat opened. */
  refreshBrowsers(): void;
  /** The split reports the width it shares, which decides whether the pane can dock. */
  reportSplitWidth(width: number): void;
};

export const PreviewContext = createContext<PreviewContextValue | null>(null);

export function usePreview(): PreviewContextValue {
  const preview = useContext(PreviewContext);
  if (!preview) throw new Error("usePreview must be used within PreviewProvider");
  return preview;
}

/**
 * Opens the pane on an agent's browser, or nothing where the page has no
 * Preview or the agent has no page open.
 */
export function useAgentBrowser(attemptId: string, open: boolean): (() => void) | undefined {
  const preview = useContext(PreviewContext);
  if (!preview || !open) return undefined;
  return () => preview.show(agentSourceId({ kind: "attempt", id: attemptId }));
}

export type AnchoredShowcase = { showcase: ShowcaseSource; version: ShowcaseVersionView };

/**
 * The showcases published at one run attempt or planner turn, each with the
 * version published there, for its inline cards. Empty where the page has no
 * Preview, so shared conversation components stay usable on their own.
 */
export function useAnchoredShowcases(anchor: ShowcaseAnchor | null): AnchoredShowcase[] {
  const preview = useContext(PreviewContext);
  if (!preview || !anchor) return [];
  return preview.showcases.flatMap((showcase) => {
    const version = versionPublishedAt(showcase, anchor);
    return version ? [{ showcase, version }] : [];
  });
}
