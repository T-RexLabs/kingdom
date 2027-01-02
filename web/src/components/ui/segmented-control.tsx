import { useRef, type KeyboardEvent } from "react";
import { cn } from "@/lib/utils";

type Option<T extends string> = { value: T; label: string };

/**
 * A row of mutually exclusive choices shown together, such as Full, Limited
 * and Off. It is a radio group: Tab reaches the chosen one, and the arrow keys
 * move and pick.
 */
export function SegmentedControl<T extends string>({
  label,
  labelledBy,
  describedBy,
  value,
  options,
  onChange,
  disabled = false,
  className,
}: {
  /** Names the group when no visible heading does. */
  label?: string;
  labelledBy?: string;
  describedBy?: string;
  value: T;
  options: readonly Option<T>[];
  onChange: (value: T) => void;
  disabled?: boolean;
  className?: string;
}) {
  const buttons = useRef<(HTMLButtonElement | null)[]>([]);
  const pick = (index: number) => {
    const next = options[(index + options.length) % options.length];
    onChange(next.value);
    buttons.current[(index + options.length) % options.length]?.focus();
  };
  const onKeyDown = (event: KeyboardEvent, index: number) => {
    const next = { ArrowRight: index + 1, ArrowDown: index + 1, ArrowLeft: index - 1, ArrowUp: index - 1, Home: 0, End: options.length - 1 }[event.key];
    if (next === undefined) return;
    event.preventDefault();
    pick(next);
  };
  // Tab reaches the chosen option, or the first when none is chosen.
  const reachable = Math.max(0, options.findIndex((option) => option.value === value));
  return (
    <div
      role="radiogroup"
      aria-label={label}
      aria-labelledby={labelledBy}
      aria-describedby={describedBy}
      aria-disabled={disabled || undefined}
      className={cn("ui-segmented grid border border-border-strong bg-background p-[3px]", className)}
      style={{ gridTemplateColumns: `repeat(${options.length}, minmax(0, 1fr))` }}
    >
      {options.map((option, index) => {
        const checked = option.value === value;
        return (
          <button
            key={option.value}
            ref={(element) => {
              buttons.current[index] = element;
            }}
            type="button"
            role="radio"
            aria-checked={checked}
            tabIndex={index === reachable ? 0 : -1}
            disabled={disabled}
            onClick={() => onChange(option.value)}
            onKeyDown={(event) => onKeyDown(event, index)}
            className={cn(
              "min-h-10 px-3 text-sm font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent disabled:cursor-not-allowed disabled:opacity-50",
              checked ? "bg-foreground text-background" : "text-foreground hover:bg-surface-raised",
            )}
          >
            {option.label}
          </button>
        );
      })}
    </div>
  );
}
