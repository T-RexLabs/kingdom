import { createContext, use } from "react";
import type { Capture } from "@/api/hooks-types";
import type { ActivityItem } from "./activity-view";

/**
 * The screenshots one run attempt took, oldest first, and how to open one
 * full size. The open screenshot lives above the activity rows, which a long
 * list unmounts as it scrolls.
 */
export const ActivityCapturesContext = createContext<{ captures: Capture[]; open: (capture: Capture) => void }>({ captures: [], open: () => {} });

/**
 * The screenshot a page_screenshot row took, and how to open it full size,
 * or nothing for any other row or before it is listed.
 */
export function useActivityCapture(item: ActivityItem): { capture: Capture; open: () => void } | undefined {
  const { captures, open } = use(ActivityCapturesContext);
  if (item.toolName !== "page_screenshot" || !item.toolCallId) return undefined;
  const capture = captures.find((candidate) => candidate.call_id === item.toolCallId);
  return capture ? { capture, open: () => open(capture) } : undefined;
}

/** A screenshot call that finished, whose capture is now listed. */
export function isScreenshotTaken(item: ActivityItem): boolean {
  return item.kind === "tool" && item.toolName === "page_screenshot" && item.toolStatus === "completed";
}

/** A page call that finished, which may have opened or moved its agent's or the planner's page. */
export function isPageCallFinished(item: ActivityItem): boolean {
  const name = item.toolName ?? "";
  return item.kind === "tool" && (name.startsWith("page_") || name === "run_open") && item.toolStatus === "completed";
}

/** What a screenshot shows, for people: its page's title, or else its path. */
export function captureName(capture: Capture): string {
  if (capture.title.trim()) return capture.title.trim();
  try {
    const address = new URL(capture.address);
    return address.pathname + address.search;
  } catch {
    return capture.address;
  }
}
