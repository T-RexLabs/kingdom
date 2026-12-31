import { useCallback, useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { useShowcases, type ShowcaseScope } from "@/api/hooks";
import { useQueryClient } from "@tanstack/react-query";
import { usePlanningSessionRuns, useRunBrowser } from "@/api/hooks-browser";
import { invalidateRunQuerySurfaces } from "@/api/hooks-runs";
import { plannerKeys } from "@/features/work-orders/planner-query-keys";
import type { AgentPage } from "@/api/hooks-types";
import { useRunPreview } from "@/api/hooks-preview";
import { roleIdentity, useTheme } from "@/theme";
import { FOCUS_PREVIEW_EVENT } from "@/hooks/use-keyboard-shortcuts";
import { PreviewContext, type PreviewContextValue } from "./preview-context";
import { agentSourceId, liveAppSource, showcaseSources, type AgentSource } from "./preview-model";
import { usePreviewState } from "./preview-state";

const FOCUSABLE = "button:not([disabled]), a[href], [tabindex]:not([tabindex='-1'])";

/**
 * Owns one page's Preview: a run's Live App and the showcases of its run or
 * planning session, which one is shown, and where the pane sits. It may stay mounted while the
 * scope changes, as the planning workspace does between sessions. The header toggle, inline
 * cards and the pane itself all read from it.
 */
export function PreviewProvider({ scope, children }: { scope: ShowcaseScope | null; children: ReactNode }) {
  const paneId = useId();
  // A page without a run or session, such as the planning list, has nothing to show.
  const scopeKey = !scope ? "" : scope.kind === "run" ? `run:${scope.runId}` : `planning:${scope.sessionId}`;
  const query = useShowcases(scope);
  const showcases = useMemo(() => showcaseSources(query.data), [query.data]);
  // A run whose folder declares a preview has a Live App of its own.
  const runId = scope?.kind === "run" ? scope.runId : null;
  const declared = Boolean(useRunPreview(runId).data?.declared);
  const live = useMemo(() => (runId && declared ? liveAppSource(runId) : null), [runId, declared]);
  // A planner chat offers the Live Apps of the runs its planner opened, and
  // the planner's page while its turn has one.
  const sessionId = scope?.kind === "planning" ? scope.sessionId : null;
  const lookedRuns = usePlanningSessionRuns(sessionId).data?.runs;
  const lookedAt = useMemo(
    () => (lookedRuns ?? []).filter((run) => run.live_app).map((run) => liveAppSource(run.run_id, `${run.work_order_title} Live App`)),
    [lookedRuns],
  );
  // Each agent, or planner, with a page open in the run's browser can be watched.
  const { theme } = useTheme();
  const runPages = useRunBrowser(runId).data?.pages;
  const agents = useMemo<AgentSource[]>(() => {
    const pages: { runId: string; page: AgentPage }[] = runId
      ? (runPages ?? []).map((page) => ({ runId, page }))
      : (lookedRuns ?? []).flatMap((run) => (run.planner_page ? [{ runId: run.run_id, page: run.planner_page }] : []));
    return pages.map(({ runId, page }) => {
      const owner = { kind: page.owner_kind, id: page.owner_id };
      return { kind: "agent", id: agentSourceId(owner), runId, owner, title: `${roleIdentity(theme, page.role).name}'s Browser` };
    });
  }, [runId, runPages, lookedRuns, theme]);
  const [splitWidth, setSplitWidth] = useState<number | null>(null);
  const state = usePreviewState({ scopeKey, live, lookedAt, agents, showcases, loaded: query.isSuccess, splitWidth });
  const { layout, setOpen: setStateOpen, show: showInState } = state;

  // Closing the pane from inside it hands focus back to what opened it (a card
  // or the header toggle) once the page is interactive again: the split's
  // effects, which lift the sheet's inert, have run by then.
  const opener = useRef<HTMLElement | null>(null);
  const restoreFocus = useRef(false);
  const focusPane = useRef(false);
  const pane = useCallback(() => document.getElementById(paneId), [paneId]);
  const rememberOpener = useCallback(() => {
    const active = document.activeElement;
    if (active instanceof HTMLElement && !pane()?.contains(active)) opener.current = active;
  }, [pane]);

  const setOpen = useCallback(
    (open: boolean) => {
      if (open) rememberOpener();
      else if (pane()?.contains(document.activeElement)) restoreFocus.current = true;
      setStateOpen(open);
    },
    [pane, rememberOpener, setStateOpen],
  );
  const show = useCallback(
    (sourceId: string, version?: number) => {
      rememberOpener();
      showInState(sourceId, version);
    },
    [rememberOpener, showInState],
  );

  useEffect(() => {
    if (layout === "closed") {
      if (!restoreFocus.current) return;
      restoreFocus.current = false;
      const target = opener.current?.isConnected
        ? opener.current
        : document.querySelector<HTMLElement>(`[aria-controls="${CSS.escape(paneId)}"]`);
      target?.focus();
      return;
    }
    if (focusPane.current) {
      focusPane.current = false;
      pane()?.querySelector<HTMLElement>(FOCUSABLE)?.focus();
    }
  }, [layout, pane, paneId]);

  // The Preview shortcut opens the pane when it is closed and moves focus into it.
  const hasSources = state.sources.length > 0;
  useEffect(() => {
    if (!hasSources) return;
    const onFocusPreview = () => {
      if (layout === "closed") {
        focusPane.current = true;
        setOpen(true);
      } else {
        pane()?.querySelector<HTMLElement>(FOCUSABLE)?.focus();
      }
    };
    window.addEventListener(FOCUS_PREVIEW_EVENT, onFocusPreview);
    return () => window.removeEventListener(FOCUS_PREVIEW_EVENT, onFocusPreview);
  }, [hasSources, layout, pane, setOpen]);

  const queryClient = useQueryClient();
  const refreshBrowsers = useCallback(() => {
    if (runId) invalidateRunQuerySurfaces(queryClient, runId, ["browser"]);
    if (sessionId) void queryClient.invalidateQueries({ queryKey: plannerKeys.runs(sessionId), exact: true });
  }, [queryClient, runId, sessionId]);
  const value: PreviewContextValue = { ...state, setOpen, show, paneId, runId, showcases, refreshBrowsers, reportSplitWidth: setSplitWidth };
  return <PreviewContext.Provider value={value}>{children}</PreviewContext.Provider>;
}
