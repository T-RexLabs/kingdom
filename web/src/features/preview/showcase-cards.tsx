import { ChevronRight, Presentation } from "lucide-react";
import { cn } from "@/lib/utils";
import { useRoleIdentity } from "@/theme";
import { useAnchoredShowcases, usePreview, type AnchoredShowcase } from "./preview-context";
import type { ShowcaseAnchor } from "./preview-model";

/**
 * The showcases one run attempt or planner turn published, inline where it
 * happened. Each card stands for the version published there and opens it in
 * the pane.
 */
export function ShowcaseCards({ anchor, className }: { anchor: ShowcaseAnchor | null; className?: string }) {
  const showcases = useAnchoredShowcases(anchor);
  if (!showcases.length) return null;
  return (
    <ul aria-label="Showcases" className={cn("space-y-2", className)}>
      {showcases.map((anchored) => (
        <li key={anchored.showcase.id}>
          <ShowcaseCard {...anchored} />
        </li>
      ))}
    </ul>
  );
}

function ShowcaseCard({ showcase, version }: AnchoredShowcase) {
  const preview = usePreview();
  const identity = useRoleIdentity(version.role);
  const shown =
    preview.layout !== "closed" && preview.selected?.id === showcase.id && preview.version?.version === version.version;
  return (
    <button
      type="button"
      onClick={() => preview.show(showcase.id, version.version)}
      aria-current={shown || undefined}
      className={cn(
        "group flex w-full max-w-sm items-center gap-3 rounded-lg border bg-surface px-3 py-2.5 text-left transition-colors hover:border-border-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent",
        shown ? "border-ornament" : "border-border",
      )}
    >
      <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md bg-accent-subtle text-accent">
        <Presentation aria-hidden="true" className="h-4 w-4" />
      </span>
      <span className="min-w-0 flex-1">
        <span className="line-clamp-2 text-sm font-medium text-foreground">{showcase.title}</span>
        <span className="block truncate text-xs text-foreground-muted">
          {showcase.versions.length > 1 ? `Version ${version.version} · ` : ""}
          {identity.name}
        </span>
      </span>
      <ChevronRight aria-hidden="true" className="h-4 w-4 shrink-0 text-foreground-subtle transition-colors group-hover:text-foreground" />
    </button>
  );
}
