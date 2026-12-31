import type { ReactNode } from "react";
import { Monitor, Smartphone, Tablet } from "lucide-react";
import { Button } from "@/components/ui/button";
import { selectedFill } from "@/components/ui/selection";
import { useElementSize } from "@/lib/use-element-size";
import { cn } from "@/lib/utils";
import { FRAME_WIDTHS, type FrameWidth } from "./preview-model";

const WIDTH_CHOICES: { id: FrameWidth; label: string; icon: ReactNode }[] = [
  { id: "desktop", label: "Desktop", icon: <Monitor aria-hidden="true" className="h-3.5 w-3.5" /> },
  { id: "tablet", label: "Tablet", icon: <Tablet aria-hidden="true" className="h-3.5 w-3.5" /> },
  { id: "mobile", label: "Mobile", icon: <Smartphone aria-hidden="true" className="h-3.5 w-3.5" /> },
];

/** Below this width (30rem) the pane offers no width choice. */
const NARROW_PANE = 480;

/**
 * Desktop, Tablet or Mobile: the width a page renders at. A pane too narrow
 * for the choice to matter leaves it out; the page then fills the pane.
 */
export function FrameWidthToggle({ value, onChange }: { value: FrameWidth; onChange(next: FrameWidth): void }) {
  return (
    <div role="group" aria-label="Page Width" className="hidden shrink-0 items-center gap-0.5 rounded-md border border-border bg-background p-0.5 @[30rem]:flex">
      {WIDTH_CHOICES.map((choice) => (
        <Button
          key={choice.id}
          type="button"
          variant="ghost"
          size="icon"
          aria-label={choice.label}
          title={choice.label}
          aria-pressed={value === choice.id}
          onClick={() => onChange(choice.id)}
          className={cn("min-h-7 min-w-7 p-1.5", value === choice.id && selectedFill)}
        >
          {choice.icon}
        </Button>
      ))}
    </div>
  );
}

/**
 * A page an agent wrote, framed. Scripts run, but the page lives in an opaque
 * origin: it reaches nothing of Kingdom's and sends no referrer. The content
 * listener sends the same sandbox itself, so the page is held the same way
 * when it opens in a tab of its own.
 */
export function PreviewFrame({ url, title }: { url: string; title: string }) {
  return (
    <iframe
      src={url}
      title={title}
      sandbox="allow-scripts allow-popups"
      referrerPolicy="no-referrer"
      className="block h-full w-full border-0"
    />
  );
}

/**
 * Renders a page at a true CSS width and scales it down to fit when there is
 * less room, so a Tablet layout is the real tablet layout, only smaller.
 */
export function FramedViewport({ width, children }: { width: FrameWidth; children: ReactNode }) {
  const [measure, area] = useElementSize<HTMLDivElement>();
  // As narrow as the pane that hides the width choice, the page fills it.
  const target = area.width && area.width < NARROW_PANE ? null : FRAME_WIDTHS[width];
  const scale = target && area.width ? Math.min(1, area.width / target) : 1;
  // Before the first measurement the frame simply fills the area.
  const frameWidth = target ?? (area.width || "100%");
  const frameHeight = area.height ? area.height / scale : "100%";
  return (
    <div ref={measure} className={cn("relative min-h-0 flex-1 overflow-hidden", target && "bg-surface-raised/40")}>
      <div
        className={cn("absolute left-1/2 top-0 origin-top bg-white", target && "border-x border-border shadow-sm")}
        style={{ width: frameWidth, height: frameHeight, transform: `translateX(-50%) scale(${scale})` }}
      >
        {children}
      </div>
      {target && scale < 1 && (
        <span className="pointer-events-none absolute bottom-2 right-2 rounded-md bg-surface/90 px-2 py-0.5 text-xs text-foreground-muted shadow-sm">
          {target} px · {Math.round(scale * 100)}%
        </span>
      )}
    </div>
  );
}
