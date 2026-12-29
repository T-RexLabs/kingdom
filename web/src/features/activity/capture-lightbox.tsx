import { useEffect, useEffectEvent, useState } from "react";
import { ChevronLeft, ChevronRight, ExternalLink } from "lucide-react";
import { captureImageUrl } from "@/api/hooks-captures";
import type { Capture } from "@/api/hooks-types";
import { Button } from "@/components/ui/button";
import { buttonVariants } from "@/components/ui/button-variants";
import { Modal, ModalFooter } from "@/components/ui/modal-shell";
import { RelativeTime } from "@/components/ui/relative-time";
import { captureName } from "./activity-capture-model";

/**
 * A screenshot at full size, scrolled when it is taller than the window, with
 * the attempt's other screenshots one arrow key away.
 */
export function CaptureLightbox({ captures, initial, onClose }: { captures: Capture[]; initial: Capture; onClose: () => void }) {
  const [index, setIndex] = useState(() => Math.max(0, captures.findIndex((capture) => capture.id === initial.id)));
  const capture = captures[index] ?? initial;
  const step = (by: number) => setIndex((current) => Math.min(captures.length - 1, Math.max(0, current + by)));
  const onKey = useEffectEvent((event: KeyboardEvent) => {
    if (event.key === "ArrowLeft") step(-1);
    if (event.key === "ArrowRight") step(1);
  });
  useEffect(() => {
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);
  return (
    <Modal
      open
      onClose={onClose}
      size="xl"
      caption="Screenshot"
      title={captureName(capture)}
      description={
        <>
          {capture.width} × {capture.height} · <RelativeTime iso={capture.created_at} />
        </>
      }
      footer={
        <ModalFooter>
          {captures.length > 1 && (
            <div className="mr-auto flex items-center gap-1">
              <Button type="button" variant="ghost" size="icon" aria-label="Previous screenshot" disabled={index === 0} onClick={() => step(-1)}>
                <ChevronLeft className="h-4 w-4" />
              </Button>
              <span className="min-w-14 text-center text-xs tabular-nums text-foreground-muted">
                {index + 1} of {captures.length}
              </span>
              <Button type="button" variant="ghost" size="icon" aria-label="Next screenshot" disabled={index === captures.length - 1} onClick={() => step(1)}>
                <ChevronRight className="h-4 w-4" />
              </Button>
            </div>
          )}
          <a href={captureImageUrl(capture)} target="_blank" rel="noreferrer" className={buttonVariants({ variant: "secondary" })}>
            <ExternalLink className="h-4 w-4" />
            Open in New Tab
          </a>
        </ModalFooter>
      }
    >
      <img
        key={capture.id}
        src={captureImageUrl(capture)}
        alt={`Screenshot of ${captureName(capture)}`}
        width={capture.width}
        height={capture.height}
        className="mx-auto block h-auto max-w-full rounded-md border border-border"
      />
    </Modal>
  );
}
