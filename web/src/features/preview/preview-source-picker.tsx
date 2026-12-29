import { useId } from "react";
import { AppWindow, MonitorPlay, Presentation } from "lucide-react";
import { PopoverListbox } from "@/components/ui/popover-listbox";
import { SelectTriggerContent } from "@/components/ui/select-trigger";
import { cn } from "@/lib/utils";
import type { PreviewSource } from "./preview-model";
import { UnseenDot } from "./preview-toolbar";

function SourceIcon({ source }: { source: PreviewSource }) {
  const Icon = source.kind === "live" ? AppWindow : source.kind === "agent" ? MonitorPlay : Presentation;
  return <Icon aria-hidden="true" className="h-4 w-4 shrink-0 text-foreground-muted" />;
}

/** Chooses what the pane shows: the Live App or a showcase, whose new versions not yet seen are marked. */
export function PreviewSourcePicker({
  sources,
  selected,
  unseen,
  onSelect,
}: {
  sources: PreviewSource[];
  selected: PreviewSource;
  unseen: ReadonlySet<string>;
  onSelect(sourceId: string): void;
}) {
  const triggerId = useId();
  return (
    <PopoverListbox
      triggerId={triggerId}
      triggerRole="button"
      triggerAriaLabel="Preview Source"
      triggerClassName="group flex h-9 min-w-0 max-w-full items-center gap-2 rounded-md px-2 text-sm font-medium text-foreground hover:bg-surface-raised focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
      triggerContent={
        <>
          <SourceIcon source={selected} />
          <SelectTriggerContent>{selected.title}</SelectTriggerContent>
        </>
      }
      items={sources.map((source) => ({ id: source.id, label: source.title }))}
      selectedId={selected.id}
      onSelect={onSelect}
      renderItem={(item, { selected: isSelected }) => {
        const source = sources.find((candidate) => candidate.id === item.id);
        return (
          <span className="flex min-w-0 flex-1 items-center gap-2.5">
            {source && <SourceIcon source={source} />}
            <span className={cn("min-w-0 flex-1 truncate", isSelected && "font-medium")}>{item.label}</span>
            {unseen.has(item.id) && <UnseenDot />}
          </span>
        );
      }}
    />
  );
}
