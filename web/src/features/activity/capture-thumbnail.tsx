import { useState } from "react";
import { captureImageUrl } from "@/api/hooks-captures";
import type { Capture } from "@/api/hooks-types";
import { captureName } from "./activity-capture-model";
import { CaptureLightbox } from "./capture-lightbox";

/**
 * A screenshot where the agent took it: a small image that opens the full
 * one, with the attempt's other screenshots to step through.
 */
export function CaptureThumbnail({ capture, captures }: { capture: Capture; captures: Capture[] }) {
  const [open, setOpen] = useState(false);
  const name = captureName(capture);
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        aria-label={`Open screenshot of ${name}`}
        className="group ml-4 mb-2 block max-w-[calc(100%-1rem)] overflow-hidden rounded-lg border border-border bg-surface text-left transition-colors hover:border-border-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
      >
        <img
          src={captureImageUrl(capture)}
          alt=""
          loading="lazy"
          width={capture.width}
          height={capture.height}
          className="block h-auto max-h-40 w-auto max-w-full object-contain object-top"
        />
        <span className="flex items-baseline gap-2 border-t border-border px-2.5 py-1.5 text-xs text-foreground-muted">
          <span className="min-w-0 truncate">{name}</span>
          <span className="shrink-0 tabular-nums text-foreground-subtle">
            {capture.width} × {capture.height}
          </span>
        </span>
      </button>
      {open && <CaptureLightbox captures={captures} initial={capture} onClose={() => setOpen(false)} />}
    </>
  );
}
