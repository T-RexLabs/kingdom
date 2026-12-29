import { useCallback, useState } from "react";
import { readStored, writeStored } from "@/lib/stored";
import {
  latestVersion,
  previewSources,
  shownVersion,
  type AgentSource,
  type FrameWidth,
  type LiveAppSource,
  type PreviewSource,
  type ShowcaseSource,
  type ShowcaseVersionView,
} from "./preview-model";

/**
 * Where the pane is: closed, beside the content, or across all of it.
 *
 * Beside the content, the pane opens itself once a scope has something to
 * show, and remembers per scope when the person closes it. As a full-screen
 * sheet (narrow layouts) it opens only when asked, and only for the visit, so
 * a page never opens covered.
 */
export type PaneLayout = "closed" | "docked" | "expanded";

/** The narrowest content and pane that still read well side by side. */
export const MIN_CONTENT_WIDTH = 360;
export const MIN_PANE_WIDTH = 360;

const MIN_FRACTION = 0.28;
const MAX_FRACTION = 0.72;
export const DEFAULT_FRACTION = 0.46;
const FRACTION_KEY = "kingdom:preview:fraction";

type OpenChoice = "open" | "closed";
const CHOICES_KEY = "kingdom:preview:choices";
/** Enough for the runs and sessions someone works between, without storage growing forever. */
export const REMEMBERED_SCOPES = 100;

function clampFraction(value: number): number {
  return Math.min(MAX_FRACTION, Math.max(MIN_FRACTION, value));
}

function readFraction(): number {
  const stored = Number(readStored(() => localStorage, FRACTION_KEY));
  return Number.isFinite(stored) && stored > 0 ? clampFraction(stored) : DEFAULT_FRACTION;
}

/** Remembered choices, least recently made first. */
function readChoices(): [string, OpenChoice][] {
  try {
    const parsed: unknown = JSON.parse(readStored(() => localStorage, CHOICES_KEY) ?? "[]");
    return Array.isArray(parsed)
      ? parsed.filter(
          (entry): entry is [string, OpenChoice] =>
            Array.isArray(entry) && typeof entry[0] === "string" && (entry[1] === "open" || entry[1] === "closed"),
        )
      : [];
  } catch {
    return [];
  }
}

export function readOpenChoice(scopeKey: string): OpenChoice | null {
  return readChoices().find(([scope]) => scope === scopeKey)?.[1] ?? null;
}

/** Remembers the choice as the newest, forgetting the oldest beyond the limit. */
export function rememberOpenChoice(scopeKey: string, choice: OpenChoice) {
  const choices = readChoices().filter(([scope]) => scope !== scopeKey);
  choices.push([scopeKey, choice]);
  writeStored(() => localStorage, CHOICES_KEY, JSON.stringify(choices.slice(-REMEMBERED_SCOPES)));
}

type PerScope<T> = Record<string, T>;
const versionKey = (scopeKey: string, showcaseId: string) => `${scopeKey}\u0000${showcaseId}`;
const newestById = (showcases: ShowcaseSource[]) =>
  Object.fromEntries(showcases.map((showcase) => [showcase.id, latestVersion(showcase).version]));

export type PreviewState = {
  layout: PaneLayout;
  /** Whether the pane sits beside the content; otherwise it is a full-screen sheet. */
  docks: boolean;
  /** The Live App, when the run has one, then the showcases. */
  sources: PreviewSource[];
  selected: PreviewSource | undefined;
  /** The version shown, when a showcase is. */
  version: ShowcaseVersionView | undefined;
  frameWidth: FrameWidth;
  fraction: number;
  /** Showcases with a version published during this visit that the pane hasn't shown yet. */
  unseen: ReadonlySet<string>;
  setOpen(open: boolean): void;
  /** Shows a source: the Live App's id, an agent's browser's or a showcase's. */
  select(sourceId: string): void;
  /** Opens the pane on a source, a showcase at a version if given: what an inline card or a View Browser button does. */
  show(sourceId: string, version?: number): void;
  pickVersion(version: number): void;
  setFrameWidth(width: FrameWidth): void;
  setExpanded(expanded: boolean): void;
  /** Sets the pane's share; pass save false while a drag is still moving. */
  setFraction(fraction: number, save?: boolean): void;
};

export function usePreviewState({
  scopeKey,
  live,
  lookedAt,
  agents,
  showcases,
  loaded,
  splitWidth,
}: {
  /** What the showcases belong to, such as `run:<id>`. */
  scopeKey: string;
  /** The scope's own Live App: a run whose folder declares a preview. It opens the pane by itself. */
  live: LiveAppSource | null;
  /** The Live Apps of the runs the planner opened. Starting one is always someone's own choice. */
  lookedAt: LiveAppSource[];
  /** The pages the run's agents, or the planner, have open. */
  agents: AgentSource[];
  showcases: ShowcaseSource[];
  /** Whether the list has loaded, so what it holds now counts as already seen. */
  loaded: boolean;
  /** The width the split has to share, or null before it is first measured. */
  splitWidth: number | null;
}): PreviewState {
  // Keyed by scope, so moving between runs in one page instance starts from that run's own state.
  const [choices, setChoices] = useState<PerScope<OpenChoice>>({});
  const [sheetScope, setSheetScope] = useState<string | null>(null);
  const [expandedScope, setExpandedScope] = useState<string | null>(null);
  const [selectedIds, setSelectedIds] = useState<PerScope<string>>({});
  // The agent's browser last picked, kept to say it closed once its page is gone.
  const [heldAgents, setHeldAgents] = useState<PerScope<AgentSource>>({});
  const [pickedVersions, setPickedVersions] = useState<Record<string, number>>({});
  const [frameWidths, setFrameWidths] = useState<PerScope<FrameWidth>>({});
  const [seen, setSeen] = useState<PerScope<Record<string, number>>>({});
  const [fraction, setFractionState] = useState(readFraction);

  // Until the split is measured it is unknown whether the pane would dock or
  // cover the page, so it stays closed rather than flash open in the wrong place.
  const docks = splitWidth !== null && splitWidth >= MIN_CONTENT_WIDTH + MIN_PANE_WIDTH;
  const choice = choices[scopeKey] ?? readOpenChoice(scopeKey);
  const selectedId = selectedIds[scopeKey];
  const held = heldAgents[scopeKey];
  const heldClosed = held && held.id === selectedId && !agents.some((agent) => agent.id === held.id);
  const sources = previewSources(live ? [live, ...lookedAt] : lookedAt, heldClosed ? [...agents, { ...held, closed: true }] : agents, showcases);
  // Only the scope's own Live App and showcases open the pane by themselves:
  // watching an agent keeps its browser running, and a Live App the planner
  // opened may start its run's server, so those are always someone's own choice.
  const opensItself = live !== null || showcases.length > 0;
  // Until something is picked, the Live App, or else the newest showcase. An
  // agent's browser is shown only once picked, even after a reload.
  const selected =
    sources.find((source) => source.id === selectedId) ??
    (live ? sources[0] : [...sources].reverse().find((source) => source.kind === "showcase"));
  const open =
    splitWidth !== null &&
    selected !== undefined &&
    (docks ? choice === "open" || (choice !== "closed" && opensItself) : sheetScope === scopeKey);
  const layout: PaneLayout = !open ? "closed" : docks && expandedScope === scopeKey ? "expanded" : "docked";

  const version =
    selected?.kind === "showcase" ? shownVersion(selected, pickedVersions[versionKey(scopeKey, selected.id)]) : undefined;

  // Adjusting state while rendering, guarded so each runs once per change:
  // - What the list holds when it first loads was there before this visit.
  // - The showcase on screen is held, so a newer one never takes over.
  // - What the pane shows has been seen.
  const scopeSeen = seen[scopeKey];
  if (loaded && !scopeSeen) {
    setSeen((previous) => ({ ...previous, [scopeKey]: newestById(showcases) }));
  }
  if (open && selected && selectedId !== selected.id) {
    setSelectedIds((previous) => ({ ...previous, [scopeKey]: selected.id }));
  }
  if (open && selected?.kind === "showcase" && scopeSeen && (scopeSeen[selected.id] ?? 0) < latestVersion(selected).version) {
    setSeen((previous) => ({
      ...previous,
      [scopeKey]: { ...previous[scopeKey], [selected.id]: latestVersion(selected).version },
    }));
  }
  const unseen = new Set(
    scopeSeen
      ? showcases.filter((showcase) => latestVersion(showcase).version > (scopeSeen[showcase.id] ?? 0)).map((showcase) => showcase.id)
      : [],
  );

  // Opening the pane with nothing picked, as in a planner chat whose only
  // sources are those it never picks by itself, shows the first one.
  const firstId = sources[0]?.id;
  const setOpen = useCallback(
    (next: boolean) => {
      if (!next) {
        setExpandedScope(null);
        setSheetScope(null);
      }
      if (next && !selected && firstId) setSelectedIds((previous) => ({ ...previous, [scopeKey]: firstId }));
      if (!docks) {
        if (next) setSheetScope(scopeKey);
        return;
      }
      const nextChoice: OpenChoice = next ? "open" : "closed";
      rememberOpenChoice(scopeKey, nextChoice);
      setChoices((previous) => ({ ...previous, [scopeKey]: nextChoice }));
    },
    [docks, scopeKey, selected, firstId],
  );

  const select = useCallback(
    (sourceId: string) => {
      const agent = agents.find((source) => source.id === sourceId);
      if (agent) setHeldAgents((previous) => ({ ...previous, [scopeKey]: agent }));
      setSelectedIds((previous) => ({ ...previous, [scopeKey]: sourceId }));
    },
    [agents, scopeKey],
  );

  // Picking the newest goes back to following new versions as they arrive.
  const pick = useCallback(
    (showcase: ShowcaseSource, version: number) => {
      const key = versionKey(scopeKey, showcase.id);
      setPickedVersions((previous) => {
        const picked = { ...previous };
        if (version === latestVersion(showcase).version) delete picked[key];
        else picked[key] = version;
        return picked;
      });
    },
    [scopeKey],
  );

  const pickVersion = useCallback(
    (version: number) => {
      if (selected?.kind === "showcase") pick(selected, version);
    },
    [pick, selected],
  );

  const show = useCallback(
    (sourceId: string, version?: number) => {
      const showcase = showcases.find((item) => item.id === sourceId);
      if (showcase && version !== undefined) pick(showcase, version);
      select(sourceId);
      setOpen(true);
    },
    [pick, select, setOpen, showcases],
  );

  const setFrameWidth = useCallback(
    (width: FrameWidth) => setFrameWidths((previous) => ({ ...previous, [scopeKey]: width })),
    [scopeKey],
  );

  const setExpanded = useCallback(
    (next: boolean) => setExpandedScope(next ? scopeKey : null),
    [scopeKey],
  );

  const setFraction = useCallback((next: number, save = true) => {
    const clamped = clampFraction(next);
    if (save) writeStored(() => localStorage, FRACTION_KEY, String(clamped));
    setFractionState(clamped);
  }, []);

  return {
    layout,
    docks,
    sources,
    selected,
    version,
    // A phone sheet has no width switch: the page simply fills it.
    frameWidth: docks ? (frameWidths[scopeKey] ?? "desktop") : "desktop",
    fraction,
    unseen,
    setOpen,
    select,
    show,
    pickVersion,
    setFrameWidth,
    setExpanded,
    setFraction,
  };
}
