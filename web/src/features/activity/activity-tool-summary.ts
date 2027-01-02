import type { ActivityItem } from "./activity-view";

const actions: Record<string, string> = {
  read: "Read",
  write: "Write",
  edit: "Edit",
  patch: "Apply Changes",
  glob: "Find Files",
  grep: "Search",
  shell: "Run Command",
  showcase_publish: "Publish",
  page_open: "Open",
  page_snapshot: "Read Page",
  page_read: "Read Page Text",
  page_click: "Click on Page",
  page_type: "Type",
  page_press: "Press",
  page_resize: "Resize Page to",
  page_console: "Read Console",
  page_screenshot: "Take Screenshot",
  run_list: "List Runs",
  run_open: "Open Run Page",
  screenshot_view: "View Screenshot",
  websearch: "Search the Web",
};

const screenshotSummaries: Record<string, string> = {
  "of the full page": "Take Full-Page Screenshot",
  "of an element": "Take Element Screenshot",
};

/** Tools whose summary names the target Kingdom read, after the action. */
const targeted = new Set(["glob", "grep", "patch", "showcase_publish", "page_open", "run_open", "page_type", "page_press", "page_resize"]);

export type ActivityToolBadge = { label: string; tone: "active" | "muted" | "failed" };

const failureBadges: Record<string, string> = { failed: "Failed", error: "Error", cancelled: "Cancelled" };

/**
 * The status badge for a tool call. A call that never reported an end belongs
 * to work that is still going, unless its attempt or turn has ended: then it
 * was cut off, and the provider will never report its end.
 */
export function activityToolBadge(status: string | undefined, hasEnded: boolean): ActivityToolBadge | undefined {
  if (status === "running" || status === "pending") {
    if (hasEnded) return { label: "Interrupted", tone: "muted" };
    return status === "running" ? { label: "Running", tone: "active" } : undefined;
  }
  const failure = status ? failureBadges[status] : undefined;
  return failure ? { label: failure, tone: "failed" } : undefined;
}

/**
 * Display only a short action and target. The target is the one Kingdom read
 * from the call's whole input; the full input remains in details.
 */
export function activityToolSummary(item: ActivityItem): string {
  if (!item.toolName) return item.label.split(/\r?\n/)[0];
  const name = item.toolName.toLowerCase();
  const action = actions[name] ?? item.toolName;
  // A short command names itself. Kingdom cuts a long or multiline one with an
  // ellipsis, and a cut command stays in the details.
  if (name === "shell" && item.toolTitle && !item.toolTitle.endsWith("…")) return item.toolTitle;
  // Kingdom names what a screenshot covers in a fixed phrase.
  if (name === "page_screenshot") return screenshotSummaries[item.toolTitle ?? ""] ?? action;
  // The status badge reports a failure, so the summary names only the work.
  if (name === "websearch") return item.toolTitle ? `${action} for ${item.toolTitle}` : action;
  if (targeted.has(name)) return item.toolTitle ? `${action} ${item.toolTitle}` : action;
  if (!["read", "write", "edit"].includes(name)) return action;
  const fileName = activityToolFileName(item);
  return fileName ? `${action} ${fileName}` : action;
}

/** The base name of the file a read, write or edit call names. */
export function activityToolFileName(item: ActivityItem): string | undefined {
  return item.toolTitle?.split(/[\\/]/).filter(Boolean).at(-1);
}
