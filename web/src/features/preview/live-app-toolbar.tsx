import { useState, type FormEvent } from "react";
import { ArrowLeft, ArrowRight, MoreHorizontal, Play, RefreshCw, RotateCcw, Square, Wrench } from "lucide-react";
import type { RunPreview } from "@/api/hooks-types";
import type { PreviewAction } from "@/api/hooks-preview";
import { ActionMenu, type ActionMenuItem } from "@/components/ui/action-menu";
import { fieldClass } from "@/components/ui/field-styles";
import { statusBadgeClass } from "@/lib/status-system";
import { cn } from "@/lib/utils";
import { FrameWidthToggle } from "./preview-frame";
import { previewRuns, type FrameWidth } from "./preview-model";
import { PreviewToolbar, ToolbarIconButton } from "./preview-toolbar";

type PreviewState = RunPreview["state"];

const STATE_LABELS: Record<PreviewState, string> = {
  stopped: "Stopped",
  installing: "Installing",
  starting: "Starting",
  ready: "Ready",
  crashed: "Crashed",
  paused: "Paused",
};

const STATE_TONES: Record<PreviewState, string> = {
  stopped: "cancelled",
  installing: "running",
  starting: "running",
  ready: "succeeded",
  crashed: "failed",
  paused: "cancelled",
};

/** The dev server's state, as a small pill. */
export function PreviewStatePill({ state }: { state: PreviewState }) {
  return (
    <span className={cn("inline-flex h-6 shrink-0 items-center gap-1.5 rounded-md px-2 text-xs font-medium", statusBadgeClass(STATE_TONES[state]))}>
      <span aria-hidden="true" className={cn("h-1.5 w-1.5 rounded-full bg-current", (state === "starting" || state === "installing") && "animate-pulse")} />
      {STATE_LABELS[state]}
    </span>
  );
}

/**
 * The Live App's controls: the server's state and actions, the frame's
 * history, and the address of the page it shows.
 */
export function LiveAppToolbar({
  preview,
  path,
  canGoBack,
  canGoForward,
  framed,
  busy,
  onBack,
  onForward,
  onReload,
  onNavigate,
  onAction,
  frameWidth,
  onFrameWidthChange,
}: {
  preview: RunPreview;
  /** The page the app shows, as the bridge reports it or as last opened. */
  path: string;
  canGoBack: boolean;
  canGoForward: boolean;
  /** Whether the app is on screen, so its page can be reloaded or changed. */
  framed: boolean;
  busy: boolean;
  onBack(): void;
  onForward(): void;
  onReload(): void;
  /** Opens a typed address; returns false when it names another site. */
  onNavigate(input: string): boolean;
  onAction(action: PreviewAction): void;
  frameWidth: FrameWidth;
  onFrameWidthChange?(next: FrameWidth): void;
}) {
  // What is being typed; while no one types, the field follows the app.
  const [draft, setDraft] = useState<string | null>(null);
  const [refused, setRefused] = useState(false);
  const submit = (event: FormEvent) => {
    event.preventDefault();
    const accepted = onNavigate(draft ?? path);
    setRefused(!accepted);
    if (accepted) (document.activeElement as HTMLElement | null)?.blur();
  };
  const running = previewRuns(preview.state);
  const actions: ActionMenuItem[] = running
    ? [
        { id: "restart", label: "Restart", description: "Start the dev server again", icon: <RotateCcw className="h-4 w-4" />, onSelect: () => onAction("restart") },
        { id: "reinstall", label: "Reinstall", description: "Install dependencies again, then start", icon: <Wrench className="h-4 w-4" />, onSelect: () => onAction("reinstall") },
        { id: "stop", label: "Stop", description: "Stop the dev server", icon: <Square className="h-4 w-4" />, onSelect: () => onAction("stop") },
      ]
    : [
        { id: "start", label: "Start", description: "Start the dev server", icon: <Play className="h-4 w-4" />, onSelect: () => onAction("start") },
        { id: "reinstall", label: "Reinstall", description: "Install dependencies again, then start", icon: <Wrench className="h-4 w-4" />, onSelect: () => onAction("reinstall") },
      ];
  return (
    <PreviewToolbar>
      <PreviewStatePill state={preview.state} />
      <div className="flex shrink-0 items-center">
        <ToolbarIconButton label="Back" onClick={onBack} disabled={!framed || !canGoBack}>
          <ArrowLeft aria-hidden="true" className="h-4 w-4" />
        </ToolbarIconButton>
        <ToolbarIconButton label="Forward" onClick={onForward} disabled={!framed || !canGoForward}>
          <ArrowRight aria-hidden="true" className="h-4 w-4" />
        </ToolbarIconButton>
        <ToolbarIconButton label="Reload page" onClick={onReload} disabled={!framed}>
          <RefreshCw aria-hidden="true" className="h-4 w-4" />
        </ToolbarIconButton>
      </div>
      <form onSubmit={submit} className="min-w-24 flex-1">
        <input
          aria-label="Page address"
          aria-invalid={refused || undefined}
          title={refused ? "Only this preview's pages open here" : undefined}
          value={draft ?? path}
          disabled={!framed}
          spellCheck={false}
          autoComplete="off"
          onFocus={() => setDraft(path)}
          onBlur={() => {
            setDraft(null);
            setRefused(false);
          }}
          onChange={(event) => {
            setDraft(event.target.value);
            setRefused(false);
          }}
          className={cn(fieldClass, "h-8 px-2.5 py-1 font-mono text-xs disabled:opacity-60", refused && "border-status-failed")}
        />
      </form>
      {onFrameWidthChange && <FrameWidthToggle value={frameWidth} onChange={onFrameWidthChange} />}
      <ActionMenu
        label="Server actions"
        triggerContent={<MoreHorizontal aria-hidden="true" className="h-4 w-4" />}
        triggerClassName={cn(
          "inline-flex min-h-8 min-w-8 shrink-0 items-center justify-center rounded-md p-1.5 text-foreground-muted hover:bg-surface-raised hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent",
          busy && "pointer-events-none opacity-50",
        )}
        items={actions}
      />
    </PreviewToolbar>
  );
}
