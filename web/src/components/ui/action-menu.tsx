import { useListNavigation, useInteractions } from "@floating-ui/react";
import { useRef, useState, type ReactNode } from "react";
import { usePopoverFloating, usePopoverOpenState } from "@/lib/use-popover-floating";
import { cn } from "@/lib/utils";
import { PopoverSurface } from "./popover-surface";

export type ActionMenuItem = {
  id: string;
  label: string;
  icon?: ReactNode;
  /** Says what the action does, under its label. */
  description?: string;
  disabled?: boolean;
  onSelect(): void;
};

/**
 * A button that opens a short list of actions. Arrow keys move between them,
 * Enter runs one, and Escape closes the list and returns focus to the button.
 */
export function ActionMenu({
  label,
  triggerClassName,
  triggerContent,
  items,
}: {
  /** Names the button for assistive technology. */
  label: string;
  triggerClassName?: string;
  triggerContent: ReactNode;
  items: ActionMenuItem[];
}) {
  const { open, handleOpenChange: setOpen } = usePopoverOpenState();
  const [activeIndex, setActiveIndex] = useState<number | null>(null);
  const itemRefs = useRef<(HTMLElement | null)[]>([]);
  const { context, setReference, setPanel, modalOwned, panelStyle, baseInteractions } = usePopoverFloating({
    open,
    onOpenChange: setOpen,
    role: "menu",
    placement: "bottom-end",
    allowFlip: true,
    minWidth: 200,
  });
  const navigation = useListNavigation(context, {
    listRef: itemRefs,
    activeIndex,
    onNavigate: setActiveIndex,
    loop: true,
    disabledIndices: items.flatMap((item, index) => (item.disabled ? [index] : [])),
  });
  const { getReferenceProps, getFloatingProps, getItemProps } = useInteractions([...baseInteractions, navigation]);
  return (
    <>
      <button ref={setReference} type="button" aria-label={label} title={label} className={triggerClassName} {...getReferenceProps()}>
        {triggerContent}
      </button>
      {open && (
        <PopoverSurface
          context={context}
          panelRef={setPanel}
          style={panelStyle}
          modalOwned={modalOwned}
          floatingProps={getFloatingProps()}
          className="py-1"
        >
          {items.map((item, index) => (
            <button
              key={item.id}
              ref={(node) => {
                itemRefs.current[index] = node;
              }}
              type="button"
              role="menuitem"
              disabled={item.disabled}
              tabIndex={activeIndex === index ? 0 : -1}
              className={cn(
                "flex w-full items-start gap-2.5 px-3 py-2 text-left text-sm text-foreground outline-none",
                "hover:bg-surface-raised focus-visible:bg-surface-raised disabled:cursor-not-allowed disabled:opacity-50",
              )}
              {...getItemProps({
                onClick() {
                  setOpen(false);
                  item.onSelect();
                },
              })}
            >
              {item.icon && <span className="mt-0.5 shrink-0 text-foreground-muted">{item.icon}</span>}
              <span className="flex min-w-0 flex-col">
                <span className="font-medium">{item.label}</span>
                {item.description && <span className="text-xs text-foreground-muted">{item.description}</span>}
              </span>
            </button>
          ))}
        </PopoverSurface>
      )}
    </>
  );
}
