import { useState } from "react";
import type { AgentPointer } from "@/api/hooks-browser";

/** The slowest and quickest glide, and how much each page pixel adds. */
const GLIDE_MIN_MS = 80;
const GLIDE_MAX_MS = 400;
const GLIDE_MS_PER_PIXEL = 0.5;

/**
 * The agent's cursor, drawn over its page's frames where it acts: a stemless
 * arrowhead, so it never looks like your own. It glides to the element, then
 * a ripple marks a click and an outline the element, and the arrow fades once
 * the agent has been still a few seconds, as the page may have moved on.
 * Nothing is added to the page itself. Only transform and opacity animate; with reduced motion the
 * cursor jumps, and only the outline shows, as a fade.
 */
export function AgentCursor({
  pointer,
  page,
  size,
}: {
  pointer?: AgentPointer;
  /** The page's viewport, in CSS pixels. */
  page: { width: number; height: number };
  /** The frame as shown, in screen pixels. */
  size: { width: number; height: number };
}) {
  const [arrival, setArrival] = useState<{ seq: number; x: number; y: number; glide: number } | null>(null);
  if (!pointer || page.width <= 0 || page.height <= 0) return null;
  const x = pointer.x + pointer.width / 2;
  const y = pointer.y + pointer.height / 2;
  // The glide lasts longer the farther the cursor goes, set once per action;
  // the first action places the cursor without one.
  let current = arrival;
  if (current?.seq !== pointer.seq) {
    const distance = current ? Math.hypot(x - current.x, y - current.y) : 0;
    const glide = current ? Math.min(GLIDE_MAX_MS, Math.max(GLIDE_MIN_MS, distance * GLIDE_MS_PER_PIXEL)) : 0;
    current = { seq: pointer.seq, x, y, glide };
    setArrival(current);
  }
  const glide = current.glide;
  const sx = size.width / page.width;
  const sy = size.height / page.height;
  return (
    <div aria-hidden="true" data-testid="agent-cursor" className="pointer-events-none absolute inset-0 overflow-hidden">
      <div
        key={`outline-${pointer.seq}`}
        data-testid="agent-cursor-outline"
        className="agent-outline absolute left-0 top-0 rounded-md border-2 border-ornament"
        style={{
          width: pointer.width * sx,
          height: pointer.height * sy,
          transform: `translate(${pointer.x * sx}px, ${pointer.y * sy}px)`,
          animationDelay: `${glide}ms`,
        }}
      />
      {pointer.action === "click" && (
        <div
          key={`ripple-${pointer.seq}`}
          data-testid="agent-cursor-ripple"
          className="agent-ripple absolute h-8 w-8 rounded-full border-2 border-ornament"
          style={{ left: x * sx, top: y * sy, animationDelay: `${glide}ms` }}
        />
      )}
      <div
        data-testid="agent-cursor-arrow"
        className="absolute left-0 top-0"
        style={{
          transform: `translate(${x * sx}px, ${y * sy}px)`,
          transition: `transform ${glide}ms cubic-bezier(0.5, 0, 0.3, 1)`,
        }}
      >
        {/* Keyed by the action, so each one restarts the fade without moving the glide. */}
        <svg key={`arrow-${pointer.seq}`} width="22" height="22" viewBox="0 0 22 22" className="agent-arrow -ml-0.5 -mt-0.5 block drop-shadow-md">
          <path d="M2 2 L19 8.6 L11 11 L8.6 19 Z" className="fill-foreground stroke-background" strokeWidth="1.2" strokeLinejoin="round" />
        </svg>
      </div>
    </div>
  );
}
