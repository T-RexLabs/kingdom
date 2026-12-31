import { useLayoutEffect, useRef } from "react";
import { cn } from "@/lib/utils";

/** How close to the end counts as following the output. */
const FOLLOW_SLACK = 24;

/**
 * The server's output as it comes. It keeps the newest line in view unless
 * the person scrolled up to read, and follows again once they scroll back
 * down.
 */
export function PreviewLog({ lines, className }: { lines: readonly string[]; className?: string }) {
  const viewport = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  useLayoutEffect(() => {
    const node = viewport.current;
    if (node && following.current) node.scrollTop = node.scrollHeight;
  }, [lines]);
  return (
    <div
      ref={viewport}
      role="log"
      aria-label="Preview Output"
      tabIndex={0}
      onScroll={(event) => {
        const node = event.currentTarget;
        following.current = node.scrollHeight - node.scrollTop - node.clientHeight <= FOLLOW_SLACK;
      }}
      className={cn(
        "min-h-0 overflow-auto rounded-md border border-border bg-surface-raised/50 px-3 py-2 font-mono text-xs leading-5 text-foreground-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent",
        className,
      )}
    >
      {lines.length === 0 ? (
        <p className="text-foreground-subtle">No output yet.</p>
      ) : (
        lines.map((line, index) => (
          <div key={index} className="whitespace-pre-wrap break-words">
            {line || "\u00a0"}
          </div>
        ))
      )}
    </div>
  );
}
