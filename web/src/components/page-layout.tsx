import type { ReactNode, Ref } from "react";
import { cn } from "@/lib/utils";
import { useTheme } from "@/theme";
import { SeaStrip } from "./sea-strip";
import { TimeSwitch } from "./time-switch";

/** The bar at the top of every page: the page's own label or controls, then the time of day switch at its far end. At
 * Ludicrous the sea strip runs under it. */
export function PageHeader({ children, className }: { children: ReactNode; className?: string }) {
  const { theme, time } = useTheme();
  return <><header className={cn("ui-page-header flex h-12 shrink-0 items-center gap-3 sm:h-[76px] border-b border-border px-page", className)}>
    <div className="flex min-w-0 flex-1 items-center">{children}</div>
    <TimeSwitch />
  </header>{theme.surfaces.ornamentation === "ludicrous" && <SeaStrip time={time} playable />}</>;
}

/**
 * The one scroll viewport of a page.
 *
 * `relative` is load-bearing, not decoration. A scroll viewport only clips the
 * descendants it is a containing block for, so an absolutely positioned
 * descendant whose nearest positioned ancestor sits *above* this element
 * escapes the clip entirely and grows the document's scroll height instead —
 * which is how a second, page-level scrollbar appears next to this one. The
 * `sr-only` utility is exactly such a descendant: it is `position: absolute`,
 * so every visually hidden label inside a page would otherwise leak out.
 * `isolate` makes the page its own layer, so a title's wash (z-index -1) sits
 * under everything on the page instead of over the cards that follow it.
 */
export function PageContent({ children, className, ref }: { children: ReactNode; className?: string; ref?: Ref<HTMLDivElement> }) {
  return <div ref={ref} className={cn("ui-page-content relative isolate min-h-0 flex-1 overflow-auto px-page py-4", className)}>{children}</div>;
}
