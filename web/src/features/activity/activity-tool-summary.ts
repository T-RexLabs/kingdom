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
  page_click: "Click on Page",
  page_type: "Type",
  page_press: "Press",
  page_resize: "Resize Page to",
  page_console: "Read Console",
  page_screenshot: "Take Screenshot",
  run_list: "List Runs",
  run_open: "Open Run Page",
  screenshot_view: "View Screenshot",
  todowrite: "Update Tasks",
  todoread: "Read Tasks",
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
  if (name === "todowrite" || name === "todoread") {
    const counts = reportedTaskCounts(name === "todowrite" ? item.inputContent?.preview : item.outputContent?.preview);
    return counts ? `${action} · ${counts.completed} of ${counts.total}` : action;
  }
  // Kingdom names what a screenshot covers in a fixed phrase.
  if (name === "page_screenshot") return screenshotSummaries[item.toolTitle ?? ""] ?? action;
  // The status badge reports a failure, so the summary names only the work.
  if (targeted.has(name)) return item.toolTitle ? `${action} ${item.toolTitle}` : action;
  if (!["read", "write", "edit"].includes(name)) return action;
  const fileName = activityToolFileName(item);
  return fileName ? `${action} ${fileName}` : action;
}

/** The base name of the file a read, write or edit call names. */
export function activityToolFileName(item: ActivityItem): string | undefined {
  return item.toolTitle?.split(/[\\/]/).filter(Boolean).at(-1);
}

/** Completed and total counts from a complete task list preview, when it parses. */
function reportedTaskCounts(preview: string | undefined): { completed: number; total: number } | undefined {
  try {
    const value: unknown = JSON.parse(preview ?? "");
    const tasks = Array.isArray(value) ? value : (value as { todos?: unknown } | null)?.todos;
    if (!Array.isArray(tasks) || tasks.length === 0) return undefined;
    const completed = tasks.filter((task) => (task as { status?: unknown } | null)?.status === "completed").length;
    return { completed, total: tasks.length };
  } catch {
    return undefined;
  }
}
