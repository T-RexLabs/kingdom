import { Link } from "@tanstack/react-router";
import { ArrowUpRight } from "lucide-react";
import type { components } from "@/api/schema";
import { buttonVariants } from "@/components/ui/button-variants";
import { MarkdownBlock } from "@/components/ui/markdown-block";
import { ExternalSourceStrip } from "@/features/connections/external-source-strip";

/** The run Open Item a planning session follows up, with the way back to it. */
export function PlanningOpenItemOrigin({ origin }: { origin: components["schemas"]["PlanningSessionOpenItemOrigin"] }) {
  return (
    <ExternalSourceStrip
      label="Open Item this session follows up"
      identity={<>From Run · {origin.run_title}</>}
      actions={
        <Link
          to="/runs/$runId"
          params={{ runId: origin.run_id }}
          search={{ tab: "open_items" }}
          className={buttonVariants({ variant: "ghost", size: "sm" })}
        >
          <ArrowUpRight className="h-3 w-3" aria-hidden="true" />
          Open Run
        </Link>
      }
    >
      <MarkdownBlock content={origin.text} className="text-xs leading-5 text-foreground-muted" />
    </ExternalSourceStrip>
  );
}
