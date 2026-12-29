import { captureImageUrl } from "@/api/hooks-captures";
import type { Capture } from "@/api/hooks-types";
import { captureName } from "./activity-capture-model";

/**
 * A screenshot where the agent took it: the top of the image in a fixed
 * frame, so a tall page reads like one, that opens it full size.
 */
export function CaptureThumbnail({ capture, onOpen }: { capture: Capture; onOpen: () => void }) {
  const name = captureName(capture);
  return (
    <button
      type="button"
      onClick={onOpen}
      aria-label={`Open screenshot of ${name}`}
      className="group mb-2 ml-4 block w-[min(20rem,calc(100%-1rem))] overflow-hidden rounded-lg border border-border bg-surface text-left transition-colors hover:border-border-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
    >
      <img src={captureImageUrl(capture)} alt="" loading="lazy" className="block h-40 w-full bg-background object-cover object-top" />
      <span className="flex items-baseline gap-2 border-t border-border px-2.5 py-1.5 text-xs text-foreground-muted">
        <span className="min-w-0 truncate">{name}</span>
        <span className="ml-auto shrink-0 tabular-nums text-foreground-subtle">
          {capture.width} × {capture.height}
        </span>
      </span>
    </button>
  );
}
