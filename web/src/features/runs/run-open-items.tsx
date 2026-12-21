import type { RunDetailSummary } from "@/api/hooks";
import { MarkdownBlock } from "@/components/ui/markdown-block";
import { roleIdentity, useTheme } from "@/theme";

type RunOpenItems = RunDetailSummary["open_items"];

const listFormat = new Intl.ListFormat("en", { style: "long", type: "conjunction" });

/**
 * What the run left for a person to approve, confirm, or decide. Open Items
 * never block a run; each names the steps that raised it, as the workflow
 * names them.
 */
export function RunOpenItems({ openItems }: { openItems: RunOpenItems }) {
  const { theme } = useTheme();
  return (
    <section aria-label="Open Items" className="space-y-4">
      <p className="text-sm text-foreground-muted">
        {openItems.summarized
          ? "These need a person to approve, confirm, or decide. The run didn't wait for them."
          : "These need a person to approve, confirm, or decide. The run didn't wait for them. Shown as each step raised them."}
      </p>
      <ol className="divide-y divide-border rounded-lg border border-border bg-surface">
        {openItems.items.map((item, index) => (
          <li key={index} className="space-y-2 px-4 py-4 sm:px-5">
            <MarkdownBlock content={item.text} className="text-[15px] leading-7 text-foreground" />
            <p className="text-xs text-foreground-muted">
              Raised by{" "}
              {listFormat.format(
                [...new Set(item.raised_by.map((source) => roleIdentity(theme, source.required_role).name))],
              )}
            </p>
          </li>
        ))}
      </ol>
    </section>
  );
}
