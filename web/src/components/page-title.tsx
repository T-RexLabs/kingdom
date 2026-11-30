import type { ReactNode } from "react";
import { cn } from "@/lib/utils";
import { TitleWash, type WashShape } from "@/theme";

/** A page's title block, as the homepage letters its sections: a small capitals eyebrow, the title in the display
 * face, and an optional description, with the theme's wash of the page's own shape painted behind the eyebrow. Each
 * page keeps its shape, so the washes vary across Kingdom the way they vary across the homepage's sections. */
export function PageTitle({
  eyebrow,
  title,
  wash,
  description,
  className,
}: {
  eyebrow: string;
  title: ReactNode;
  wash: WashShape;
  description?: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("ui-page-title", className)}>
      <TitleWash shape={wash} />
      <p className="ui-eyebrow">{eyebrow}</p>
      <h1 className="text-wrap-anywhere font-display text-4xl leading-tight sm:text-[2.65rem]">{title}</h1>
      {description && <div className="max-w-2xl text-sm leading-relaxed text-foreground-muted">{description}</div>}
    </div>
  );
}
