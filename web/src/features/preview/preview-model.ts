import type { ShowcaseListResponse } from "@/api/hooks";
import type { PageOwner } from "@/api/hooks-browser";
import type { ActivityItem } from "@/features/activity/activity-view";

/** The tool agents publish showcases with. */
const SHOWCASE_PUBLISH_TOOL = "showcase_publish";

/** The role the planner chat speaks as; planning versions name no run role. */
const PLANNER_ROLE = "planning-assistant";

export type ShowcaseVersionView = {
  version: number;
  url: string;
  createdAt: string;
  /** The role that published this version, the planner's for a planning session or a copy kept from it. */
  role: string;
  /** The run attempt that published it; absent for a planning session. */
  attemptId?: string;
  /** The planning turn that published it; absent for a run. */
  sourceRunId?: string;
  /** Set on a run's copy of a mockup from the planning session its Work Order came from. */
  fromPlanning?: true;
};

/** One titled page an agent published, oldest version first. */
export type ShowcaseSource = {
  id: string;
  title: string;
  versions: ShowcaseVersionView[];
};

/** Where cards for a showcase belong: the run attempt, the planner turn or the role that published it. */
export type ShowcaseAnchor = { attemptId: string } | { sourceRunId: string } | { role: string };

/** A run's app, served live by its dev server. */
export type LiveAppSource = { kind: "live"; id: string; title: string; runId: string };

/** A run's Live App, as the pane lists it: the run's own page names it Live App, the planner chat by the run. */
export function liveAppSource(runId: string, title = "Live App"): LiveAppSource {
  return { kind: "live", id: `live:${runId}`, title, runId };
}

/**
 * One agent's or the planner's page in the run's browser, watched live. A page that closed
 * while someone watched it stays as closed until they pick another source.
 */
export type AgentSource = { kind: "agent"; id: string; title: string; runId: string; owner: PageOwner; closed?: boolean };

/** The pane's id for the browser page of an agent or the planner. */
export function agentSourceId(owner: PageOwner) {
  return `agent:${owner.kind}:${owner.id}`;
}

/** What the pane can show: the run's Live App, an agent's browser, or a showcase. */
export type PreviewSource = LiveAppSource | AgentSource | ({ kind: "showcase" } & ShowcaseSource);

/**
 * The pane's sources: the Live Apps first (the run's own, or the runs the
 * planner opened), then the agents' or the planner's browsers, then the
 * showcases.
 */
export function previewSources(lives: LiveAppSource[], agents: AgentSource[], showcases: ShowcaseSource[]): PreviewSource[] {
  return [...lives, ...agents, ...showcases.map((showcase) => ({ kind: "showcase" as const, ...showcase }))];
}

export type FrameWidth = "desktop" | "tablet" | "mobile";

/** Whether a run's dev server runs or is being started, so it can be restarted or stopped. */
export function previewRuns(state: "stopped" | "installing" | "starting" | "ready" | "crashed" | "paused") {
  return state === "ready" || state === "starting" || state === "installing";
}

/** The CSS width each frame width renders at; Desktop fills the pane. */
export const FRAME_WIDTHS: Record<FrameWidth, number | null> = {
  desktop: null,
  tablet: 768,
  mobile: 390,
};

export function showcaseSources(list: ShowcaseListResponse | undefined): ShowcaseSource[] {
  return (list?.showcases ?? []).map((showcase) => ({
    id: showcase.id,
    title: showcase.title,
    versions: showcase.versions.map((version) => ({
      version: version.version,
      url: version.url,
      createdAt: version.created_at,
      role: version.role ?? PLANNER_ROLE,
      ...(version.attempt_id ? { attemptId: version.attempt_id } : {}),
      ...(version.source_run_id ? { sourceRunId: version.source_run_id } : {}),
      ...(version.from_planning ? { fromPlanning: true as const } : {}),
    })),
  }));
}

export function latestVersion(source: ShowcaseSource): ShowcaseVersionView {
  return source.versions[source.versions.length - 1];
}

/** The version picked, or the newest when none was or the picked one is gone. */
export function shownVersion(source: ShowcaseSource, picked: number | undefined): ShowcaseVersionView {
  return source.versions.find((version) => version.version === picked) ?? latestVersion(source);
}

/** The newest version of the showcase published at the anchor, if any was. */
export function versionPublishedAt(source: ShowcaseSource, anchor: ShowcaseAnchor): ShowcaseVersionView | undefined {
  const published = source.versions.filter((version) =>
    "attemptId" in anchor
      ? version.attemptId === anchor.attemptId
      : "sourceRunId" in anchor
        ? version.sourceRunId === anchor.sourceRunId
        : version.role === anchor.role,
  );
  return published[published.length - 1];
}

/** Whether an activity item is a finished tool call, which may have written the run's kingdom.yaml. */
export function mayDeclarePreview(item: ActivityItem): boolean {
  return item.kind === "tool" && item.toolStatus === "completed";
}

/** Whether an activity item is a showcase publish that succeeded, so a new version exists. */
export function isShowcasePublished(item: ActivityItem): boolean {
  return item.kind === "tool" && item.toolName === SHOWCASE_PUBLISH_TOOL && item.toolStatus === "completed";
}
