import { useCallback, useEffect, useState } from "react";

/** What the preview's bridge reports about the page the app shows. */
export type BridgeReport = { path: string; canGoBack: boolean; canGoForward: boolean };

/** What the pane asks of the bridge; navigate takes a path on the preview's origin. */
export type BridgeAction = "back" | "forward" | "reload" | "navigate";

const SOURCE = "kingdom-preview";
const MAX_PATH = 2048;

/**
 * A message from the bridge in frame, sent from the preview's origin. The
 * app's own code can post the same, so what it says is only ever shown, never
 * followed.
 */
export function readBridgeReport(event: MessageEvent, frame: HTMLIFrameElement | null, origin: string): BridgeReport | null {
  if (!frame || event.origin !== origin || event.source !== frame.contentWindow) return null;
  const data: unknown = event.data;
  if (typeof data !== "object" || data === null || (data as { source?: unknown }).source !== SOURCE) return null;
  const { path, canGoBack, canGoForward } = data as Record<string, unknown>;
  if (typeof path !== "string" || !path.startsWith("/")) return null;
  return { path: path.slice(0, MAX_PATH), canGoBack: canGoBack === true, canGoForward: canGoForward === true };
}

/**
 * Follows the bridge of the app in frame: the page it shows and whether it
 * can go back or forward. Null until the bridge reports, which it never does
 * for an app whose policy blocks it.
 */
export function usePreviewBridge(frame: HTMLIFrameElement | null, origin: string) {
  // A report belongs to the frame that sent it; a new frame starts with none.
  const [latest, setLatest] = useState<{ frame: HTMLIFrameElement; report: BridgeReport } | null>(null);
  const report = latest && latest.frame === frame ? latest.report : null;
  useEffect(() => {
    if (!frame) return;
    const onMessage = (event: MessageEvent) => {
      const next = readBridgeReport(event, frame, origin);
      if (next) setLatest({ frame, report: next });
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [frame, origin]);
  const send = useCallback(
    (action: BridgeAction, path?: string) =>
      frame?.contentWindow?.postMessage({ source: SOURCE, action, ...(path ? { path } : {}) }, origin),
    [frame, origin],
  );
  return { report, send };
}

/**
 * The path a typed address names on the preview's origin, or null for an
 * address elsewhere: the pane shows only the preview.
 */
export function previewPath(input: string, origin: string): string | null {
  const text = input.trim();
  if (!text) return "/";
  try {
    const url = new URL(text.startsWith("/") || /^[a-z][a-z0-9+.-]*:/i.test(text) ? text : `/${text}`, origin);
    return url.origin === origin ? url.pathname + url.search + url.hash : null;
  } catch {
    return null;
  }
}
