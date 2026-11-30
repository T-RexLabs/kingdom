import type { ReactNode } from "react";
import { cn } from "@/lib/utils";
import { ThemeArtwork, showsArtwork, useTheme } from "@/theme";

/** A whole page or section with nothing in it yet: the theme's empty picture
 * (or a fallback icon), a Title Case heading, sentence-case text, and an
 * optional next step. Inline notices and list placeholders stay plain text. */
export function EmptyState({
  title,
  heading: Heading = "h2",
  icon,
  action,
  className,
  children,
}: {
  title: string;
  heading?: "h2" | "h3";
  icon?: ReactNode;
  action?: ReactNode;
  className?: string;
  children?: ReactNode;
}) {
  const { theme } = useTheme();
  const picture = showsArtwork(theme) && theme.artwork.empty;
  return (
    <div className={cn("ui-empty-state rounded-xl border border-dashed border-border px-6 py-12 text-center", className)}>
      {picture ? <ThemeArtwork slot="empty" className="mx-auto mb-5 h-20 w-auto" /> : icon}
      <Heading className="font-display text-2xl leading-tight">{title}</Heading>
      {children && <div className="mx-auto mt-2 max-w-md text-sm leading-relaxed text-foreground-muted">{children}</div>}
      {action && <div className="mt-6 flex justify-center">{action}</div>}
    </div>
  );
}
