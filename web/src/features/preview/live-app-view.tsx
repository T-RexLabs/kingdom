import { useEffect, useRef, useState, type ReactNode } from "react";
import { Play, RotateCcw, Wrench } from "lucide-react";
import { useRunPreview, useRunPreviewAction, useRunPreviewEvents, type PreviewAction } from "@/api/hooks-preview";
import type { RunPreview } from "@/api/hooks-types";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { usePageVisible } from "@/lib/use-page-visible";
import { LiveAppToolbar } from "./live-app-toolbar";
import { usePreview } from "./preview-context";
import { FramedViewport } from "./preview-frame";
import { previewRuns, type FrameWidth } from "./preview-model";
import { PreviewLog } from "./preview-log";
import { previewPath, usePreviewBridge } from "./use-preview-bridge";

/** The frame the run's app loads in: its own origin, which reaches nothing of Kingdom's. */
function LiveAppFrame({ src, frameRef }: { src: string; frameRef(node: HTMLIFrameElement | null): void }) {
  return (
    <iframe
      ref={frameRef}
      src={src}
      title="Live App"
      sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-modals"
      referrerPolicy="no-referrer"
      className="block h-full w-full border-0"
    />
  );
}

function sentence(text: string) {
  const trimmed = text.trim().replace(/\.$/, "");
  return trimmed ? `${trimmed[0].toUpperCase()}${trimmed.slice(1)}.` : "";
}

/**
 * The run's Live App: the dev server's app, live in the pane once it answers,
 * or its state and output until then. Showing it makes this page a viewer,
 * so a paused preview starts again by itself.
 */
export function LiveAppView({
  runId,
  header,
  frameWidth,
  onFrameWidthChange,
}: {
  runId: string;
  /** The pane's header, given where Open in New Tab leads now. */
  header(newTabHref: string | undefined): ReactNode;
  frameWidth: FrameWidth;
  onFrameWidthChange?(next: FrameWidth): void;
}) {
  const { layout } = usePreview();
  const visible = usePageVisible() && layout !== "closed";
  const preview = useRunPreview(runId).data;
  const following = useRunPreviewEvents(runId, visible);
  const action = useRunPreviewAction(runId, following);

  const origin = preview?.url ? new URL(preview.url).origin : "";
  const [frame, setFrame] = useState<HTMLIFrameElement | null>(null);
  const { report, send } = usePreviewBridge(frame, origin);
  // Where the frame was last sent; the bridge says where the app went since.
  const [openedPath, setOpenedPath] = useState("/");
  const [frameKey, setFrameKey] = useState(0);
  const path = report?.path ?? openedPath;
  const ready = preview?.state === "ready" && Boolean(origin);

  // A restart reopens the page that was shown, not the app's start.
  const [wasReady, setWasReady] = useState(ready);
  if (wasReady !== ready) {
    setWasReady(ready);
    if (!ready) setOpenedPath(path);
  }

  // A paused preview was running and paused only because no one looked:
  // showing it again starts it, once per pause.
  const resumed = useRef(false);
  const state = preview?.state;
  const { mutate } = action;
  useEffect(() => {
    if (state !== "paused") {
      resumed.current = false;
      return;
    }
    if (visible && !resumed.current) {
      resumed.current = true;
      mutate("start");
    }
  }, [mutate, state, visible]);

  const run = (next: PreviewAction) => action.mutate(next);
  // A typed address opens in the same frame, so Back returns from it: through
  // the bridge, or by the frame's address where the app blocks the bridge.
  const navigate = (input: string) => {
    const next = previewPath(input, origin);
    if (next === null) return false;
    if (report) send("navigate", next);
    else setOpenedPath(next);
    return true;
  };
  const reload = () => {
    if (report) send("reload");
    else setFrameKey((key) => key + 1);
  };

  if (!preview) {
    return (
      <>
        {header(undefined)}
        <div className="flex flex-1 items-center justify-center">
          <Spinner className="h-5 w-5" />
        </div>
      </>
    );
  }
  const actionError = action.error instanceof Error ? sentence(action.error.message) : null;
  return (
    <>
      {header(ready ? origin + path : undefined)}
      <div className="flex min-h-0 flex-1 flex-col">
        <LiveAppToolbar
          preview={preview}
          path={path}
          canGoBack={Boolean(report?.canGoBack)}
          canGoForward={Boolean(report?.canGoForward)}
          framed={ready}
          busy={action.isPending}
          onBack={() => send("back")}
          onForward={() => send("forward")}
          onReload={reload}
          onNavigate={navigate}
          onAction={run}
          frameWidth={frameWidth}
          onFrameWidthChange={onFrameWidthChange}
        />
        {ready ? (
          <FramedViewport width={frameWidth}>
            <LiveAppFrame key={frameKey} src={origin + openedPath} frameRef={setFrame} />
          </FramedViewport>
        ) : (
          <LiveAppStatus preview={preview} busy={action.isPending} error={actionError} onAction={run} />
        )}
      </div>
    </>
  );
}

/** What the pane shows while the app is not on screen: why, and what can be done. */
function LiveAppStatus({
  preview,
  busy,
  error,
  onAction,
}: {
  preview: RunPreview;
  busy: boolean;
  error: string | null;
  onAction(action: PreviewAction): void;
}) {
  const reason = preview.reason ? sentence(preview.reason) : "";
  // A resume that failed leaves the preview paused; it then waits to be started.
  const resumeFailed = preview.state === "paused" && Boolean(error);
  const working = previewRuns(preview.state) || (preview.state === "paused" && !resumeFailed);
  const startable = preview.state === "stopped" || resumeFailed;
  const copy: Record<RunPreview["state"], { title: string; text: string }> = {
    installing: { title: "Installing Dependencies", text: "The preview's setup is installing what the app needs. Its output appears below." },
    starting: { title: "Starting the Dev Server", text: "The app appears here once the server answers." },
    ready: { title: "Opening the App", text: "" },
    paused: resumeFailed
      ? { title: "Live App", text: "The preview paused while no one viewed it and couldn't start again." }
      : { title: "Resuming", text: "The preview paused while no one viewed it. It starts again now." },
    crashed: { title: "The Dev Server Stopped", text: reason || "It ended on its own." },
    stopped: {
      title: "Live App",
      text: reason ? `Stopped: ${reason[0].toLowerCase()}${reason.slice(1)}` : "Run the app the crew is building, with hot reload, right here.",
    },
  };
  const { title, text } = copy[preview.state];
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-hidden p-5">
      <div className="flex items-start gap-3">
        {working && <Spinner className="mt-0.5 h-4 w-4 shrink-0" />}
        <div className="min-w-0">
          <h3 className="text-sm font-semibold text-foreground">{title}</h3>
          {text && <p className="mt-1 text-sm text-foreground-muted">{text}</p>}
        </div>
      </div>
      {(startable || preview.state === "crashed") && (
        <div className="flex flex-wrap gap-2">
          {startable ? (
            <Button size="sm" disabled={busy} onClick={() => onAction("start")}>
              <Play aria-hidden="true" className="h-3.5 w-3.5" />
              Start Preview
            </Button>
          ) : (
            <Button size="sm" disabled={busy} onClick={() => onAction("restart")}>
              <RotateCcw aria-hidden="true" className="h-3.5 w-3.5" />
              Restart
            </Button>
          )}
          {preview.state === "crashed" && (
            <Button size="sm" variant="secondary" disabled={busy} onClick={() => onAction("reinstall")}>
              <Wrench aria-hidden="true" className="h-3.5 w-3.5" />
              Reinstall
            </Button>
          )}
        </div>
      )}
      {error && (
        <p role="alert" className="text-sm text-status-failed">
          {error}
        </p>
      )}
      {(working || preview.state === "crashed" || preview.output.length > 0) && <PreviewLog lines={preview.output} className="flex-1" />}
    </div>
  );
}
