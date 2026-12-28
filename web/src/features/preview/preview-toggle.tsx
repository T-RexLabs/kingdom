import { useContext } from "react";
import { PanelRight } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { PreviewContext } from "./preview-context";
import { UnseenDot } from "./preview-toolbar";

/**
 * Opens and closes the pane from the page header. Only there when the page has
 * a Preview with something to show: a Live App or a showcase.
 */
export function PreviewToggle({ className }: { className?: string }) {
  const preview = useContext(PreviewContext);
  if (!preview?.sources.length) return null;
  const open = preview.layout !== "closed";
  return (
    <Button
      type="button"
      variant="ghost"
      size="sm"
      aria-expanded={open}
      aria-controls={preview.paneId}
      onClick={() => preview.setOpen(!open)}
      className={cn("relative shrink-0", open && "bg-surface-raised text-foreground", className)}
    >
      <PanelRight aria-hidden="true" className="h-4 w-4" />
      <span className="sr-only sm:not-sr-only">Preview</span>
      {preview.unseen.size > 0 && <UnseenDot className="absolute right-1 top-1 sm:static" />}
    </Button>
  );
}
