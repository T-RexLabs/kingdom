import { useId } from "react";
import { Presentation } from "lucide-react";
import { PopoverListbox } from "@/components/ui/popover-listbox";
import { SelectTriggerContent } from "@/components/ui/select-trigger";
import { cn } from "@/lib/utils";
import type { ShowcaseSource } from "./preview-model";
import { UnseenDot } from "./preview-toolbar";

/** Chooses which showcase the pane shows; new versions not yet seen are marked. */
export function PreviewSourcePicker({
  showcases,
  selected,
  unseen,
  onSelect,
}: {
  showcases: ShowcaseSource[];
  selected: ShowcaseSource;
  unseen: ReadonlySet<string>;
  onSelect(showcaseId: string): void;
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
          <Presentation aria-hidden="true" className="h-4 w-4 shrink-0 text-foreground-muted" />
          <SelectTriggerContent>{selected.title}</SelectTriggerContent>
        </>
      }
      items={showcases.map((showcase) => ({ id: showcase.id, label: showcase.title }))}
      selectedId={selected.id}
      onSelect={onSelect}
      renderItem={(item, { selected: isSelected }) => (
        <span className="flex min-w-0 flex-1 items-center gap-2.5">
          <span className={cn("min-w-0 flex-1 truncate", isSelected && "font-medium")}>{item.label}</span>
          {unseen.has(item.id) && <UnseenDot />}
        </span>
      )}
    />
  );
}
