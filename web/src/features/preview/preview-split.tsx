import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from "react";
import { OVERLAY_Z_INDEX } from "@/lib/overlay-system";
import { useElementSize } from "@/lib/use-element-size";
import { useInertOutside } from "@/lib/use-inert-outside";
import { cn } from "@/lib/utils";
import { usePreview } from "./preview-context";
import { PreviewPane } from "./preview-pane";
import { DEFAULT_FRACTION, MIN_CONTENT_WIDTH, MIN_PANE_WIDTH } from "./preview-state";

const KEYBOARD_STEP = 0.02;

/**
 * Lays a page's content out beside its Preview pane.
 *
 * The pane is one element for its whole life: closing, expanding, or moving
 * between docked and sheet layouts changes its classes, never its place in
 * the tree, so a loaded frame never reloads.
 */
export function PreviewSplit({ className, children }: { className?: string; children: ReactNode }) {
  const preview = usePreview();
  const { layout, docks, fraction, showcases, reportSplitWidth } = preview;
  const [measure, size] = useElementSize<HTMLDivElement>();
  const [resizing, setResizing] = useState(false);
  useEffect(() => {
    if (size.width) reportSplitWidth(size.width);
  }, [size.width, reportSplitWidth]);

  const open = layout !== "closed";
  const expanded = layout === "expanded";
  const sheet = open && !docks;
  const [pane, setPane] = useState<HTMLElement | null>(null);
  useInertOutside(pane, sheet);
  // A sheet covers the page, so focus moves into it.
  useEffect(() => {
    if (sheet) pane?.querySelector<HTMLElement>("button, a[href]")?.focus();
  }, [sheet, pane]);

  return (
    <div ref={measure} className={cn("relative flex min-h-0 min-w-0 flex-1", className)}>
      <div hidden={expanded} className="flex min-h-0 min-w-0 flex-1 flex-col">{children}</div>
      {showcases.length > 0 && (
        <>
          {layout === "docked" && docks && (
            <ResizeHandle fraction={fraction} splitWidth={size.width} onResize={preview.setFraction} onResizingChange={setResizing} />
          )}
          <aside
            ref={setPane}
            id={preview.paneId}
            aria-label="Preview"
            aria-modal={sheet || undefined}
            role={sheet ? "dialog" : undefined}
            hidden={!open}
            className={cn(
              "flex min-h-0 min-w-0 flex-col bg-background",
              !docks && "fixed inset-0",
              docks && !expanded && "shrink-0",
              expanded && "flex-1",
              resizing && "[&_iframe]:pointer-events-none",
            )}
            style={
              !docks
                ? { zIndex: OVERLAY_Z_INDEX.sheet }
                : expanded
                  ? undefined
                  : { width: `clamp(${MIN_PANE_WIDTH}px, ${fraction * 100}%, calc(100% - ${MIN_CONTENT_WIDTH}px))` }
            }
            onKeyDown={(event) => {
              if (event.key !== "Escape" || event.defaultPrevented) return;
              if (expanded) {
                event.preventDefault();
                preview.setExpanded(false);
              } else if (sheet) {
                event.preventDefault();
                preview.setOpen(false);
              }
            }}
          >
            <PreviewPane />
          </aside>
        </>
      )}
    </div>
  );
}

function ResizeHandle({
  fraction,
  splitWidth,
  onResize,
  onResizingChange,
}: {
  fraction: number;
  splitWidth: number;
  onResize(fraction: number, save?: boolean): void;
  onResizingChange(resizing: boolean): void;
}) {
  const handleRef = useRef<HTMLDivElement>(null);
  const fractionAt = (clientX: number) => {
    const split = handleRef.current?.parentElement?.getBoundingClientRect();
    return split ? (split.right - clientX) / split.width : fraction;
  };
  const onPointerDown = (event: PointerEvent<HTMLDivElement>) => {
    if (event.button !== 0) return;
    event.preventDefault();
    event.currentTarget.setPointerCapture(event.pointerId);
    onResizingChange(true);
  };
  const onPointerMove = (event: PointerEvent<HTMLDivElement>) => {
    // Remembered once the drag ends, not on every move.
    if (event.currentTarget.hasPointerCapture(event.pointerId)) onResize(fractionAt(event.clientX), false);
  };
  const endResize = (event: PointerEvent<HTMLDivElement>) => {
    if (!event.currentTarget.hasPointerCapture(event.pointerId)) return;
    event.currentTarget.releasePointerCapture(event.pointerId);
    onResize(fractionAt(event.clientX));
    onResizingChange(false);
  };
  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const next =
      event.key === "ArrowLeft"
        ? fraction + KEYBOARD_STEP
        : event.key === "ArrowRight"
          ? fraction - KEYBOARD_STEP
          : event.key === "Home"
            ? 1
            : event.key === "End"
              ? 0
              : null;
    if (next === null) return;
    event.preventDefault();
    onResize(next);
  };
  // What the clamp in the pane's width actually allows, so assistive technology hears the real share.
  const shown = splitWidth
    ? Math.min(Math.max(fraction * splitWidth, MIN_PANE_WIDTH), splitWidth - MIN_CONTENT_WIDTH) / splitWidth
    : fraction;
  return (
    <div
      ref={handleRef}
      role="separator"
      aria-orientation="vertical"
      aria-label="Resize preview"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(shown * 100)}
      tabIndex={0}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={endResize}
      onPointerCancel={endResize}
      onDoubleClick={() => onResize(DEFAULT_FRACTION)}
      onKeyDown={onKeyDown}
      className="group relative z-10 -mx-1.5 w-3 shrink-0 cursor-col-resize touch-none outline-none"
    >
      <span
        aria-hidden="true"
        className="absolute inset-y-0 left-1/2 w-px -translate-x-1/2 bg-border transition-colors group-hover:bg-accent/60 group-focus-visible:w-0.5 group-focus-visible:bg-accent group-active:bg-accent"
      />
    </div>
  );
}
