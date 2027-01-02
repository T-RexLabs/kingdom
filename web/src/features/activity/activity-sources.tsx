import { useState } from "react";
import { ChevronDown, ExternalLink, Search } from "lucide-react";
import type { ActivitySources as Sources } from "./activity-sources-model";

const chipClass =
  "ui-source-chip inline-flex max-w-[14rem] items-center gap-1 rounded-full border border-border/40 bg-background/10 px-2.5 py-1 text-[11px] text-foreground-subtle/85";

// ActivitySources shows the web pages agents opened and the searches they
// made, as chips. A short handful reads cleanly inline; 5+ collapse behind a
// disclosure so a long research burst stays compact.
export function ActivitySources({ sources }: { sources: Sources }) {
  const [open, setOpen] = useState(false);
  const count = sources.pages.length + sources.searches.length;
  if (count === 0) {
    return null;
  }
  const groups = (
    <div className="space-y-2.5">
      <SourceGroup title="Pages Opened">
        {sources.pages.map((page) => (
          <a
            key={page.id}
            href={page.url}
            target="_blank"
            rel="noreferrer"
            title={page.url}
            className={`${chipClass} transition-colors hover:border-accent/40 hover:text-foreground`}
          >
            <ExternalLink className="h-3 w-3 shrink-0 opacity-70" aria-hidden />
            <span className="truncate">{page.label}</span>
          </a>
        ))}
      </SourceGroup>
      <SourceGroup title="Searches">
        {sources.searches.map((search) => (
          <span key={search.id} title={search.query} className={chipClass}>
            <Search className="h-3 w-3 shrink-0 opacity-70" aria-hidden />
            <span className="truncate">{search.query}</span>
          </span>
        ))}
      </SourceGroup>
    </div>
  );
  if (count >= 5) {
    return (
      <ActivityDisclosure title="Sources" count={count} open={open} onToggle={() => setOpen((current) => !current)}>
        {groups}
      </ActivityDisclosure>
    );
  }
  return (
    <div className="space-y-2">
      <span className="block text-[11px] font-medium text-foreground-subtle/82">Sources</span>
      {groups}
    </div>
  );
}

/** A titled row of chips, left out when it has none. */
function SourceGroup({ title, children }: { title: string; children: React.ReactNode[] }) {
  if (children.length === 0) return null;
  return (
    <div className="space-y-1.5">
      <span className="block text-[11px] text-foreground-subtle/70">{title}</span>
      <div className="flex flex-wrap items-center gap-1.5">{children}</div>
    </div>
  );
}

function ActivityDisclosure({
  title,
  count,
  open,
  onToggle,
  children,
}: {
  title: string;
  count: number | string;
  open: boolean;
  onToggle: () => void;
  children: React.ReactNode;
}) {
  return (
    <div className="ui-inset-panel overflow-hidden rounded-xl border border-border/35 bg-background/6">
      <button
        type="button"
        onClick={onToggle}
        className="flex w-full items-center justify-between gap-3 px-3 py-2 text-left text-[11px] font-medium text-foreground-subtle/82 transition-colors hover:text-foreground-subtle"
        aria-expanded={open}
      >
        <span>{title}</span>
        <span className="flex items-center gap-2">
          <span>{count}</span>
          <ChevronDown
            className={`h-3.5 w-3.5 transition-transform ${open ? "rotate-180" : ""}`}
          />
        </span>
      </button>
      {open ? (
        <div className="border-t border-border/35 p-3">{children}</div>
      ) : null}
    </div>
  );
}
