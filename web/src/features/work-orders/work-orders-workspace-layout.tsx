import { useState } from "react";
import { Link, Outlet, useParams, useRouterState } from "@tanstack/react-router";
import { PanelLeft, ArrowLeft } from "lucide-react";
import { PageContent, PageHeader } from "@/components/page-layout";
import { Button } from "@/components/ui/button";
import { buttonVariants } from "@/components/ui/button-variants";
import { Modal } from "@/components/ui/modal-shell";
import { PlanningSessionCaptures } from "@/features/activity/activity-captures";
import { PlanningSessionNetwork } from "@/features/activity/activity-network";
import { usePreview } from "@/features/preview/preview-context";
import { PreviewProvider } from "@/features/preview/preview-provider";
import { PreviewSplit } from "@/features/preview/preview-split";
import { cn } from "@/lib/utils";
import { useThemeCopy } from "@/theme";
import { PlanningSessionList } from "./planning-session-list";

export function WorkOrdersWorkspaceLayout() {
  const sessionId = useParams({ strict: false, select: (params) => params.sessionId });
  return (
    <PreviewProvider scope={sessionId ? { kind: "planning", sessionId } : null}>
      <PlanningSessionCaptures sessionId={sessionId ?? null}>
        <PlanningSessionNetwork sessionId={sessionId ?? null}>
          <PlanningWorkspace />
        </PlanningSessionNetwork>
      </PlanningSessionCaptures>
    </PreviewProvider>
  );
}

function PlanningWorkspace() {
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  const creating = pathname.startsWith("/work-orders/new");
  const [sessionsOpen, setSessionsOpen] = useState(false);
  const workName = useThemeCopy("workOrder.singular");
  const preview = usePreview();
  // The pane shares the list's and the conversation's width, and a docked
  // Preview takes the list's place; the list stays a dialog away.
  const listMadeWay = preview.layout !== "closed" && preview.docks;
  return <div className="flex h-full min-h-0 flex-col">
    <PageHeader className="shrink-0">
      <div className="flex w-full items-center justify-between gap-3">
        {creating ? <Link to="/work-orders/planning" className="inline-flex items-center gap-2 text-sm text-foreground-muted hover:text-foreground"><ArrowLeft className="h-4 w-4" />Planning</Link> : <h1 className="text-sm font-medium text-foreground-muted">Planning</h1>}
        {!creating && <div className="flex items-center gap-2">
          <Button variant="ghost" size="sm" className={cn(!listMadeWay && "lg:hidden")} onClick={() => setSessionsOpen(true)}><PanelLeft className="h-4 w-4" />Sessions</Button>
          <Link to="/work-orders/new" className={buttonVariants({ variant: "outline", size: "sm" })}>New {workName}</Link>
        </div>}
      </div>
    </PageHeader>
    {creating ? <PageContent className="py-8 sm:py-10"><Outlet /></PageContent> : <PreviewSplit><div className={cn("grid min-h-0 flex-1 grid-cols-1", !listMadeWay && "lg:grid-cols-[248px_minmax(0,1fr)] xl:grid-cols-[272px_minmax(0,1fr)]")}>
      <aside hidden={listMadeWay} className="ui-session-sidebar hidden min-h-0 border-r border-border bg-surface/30 pt-5 lg:block"><PlanningSessionList /></aside>
      <main className="min-h-0 min-w-0"><Outlet /></main>
    </div></PreviewSplit>}
    <Modal open={sessionsOpen} onClose={() => setSessionsOpen(false)} title="Planning Sessions" size="sm"><div className="h-[min(65vh,40rem)]"><PlanningSessionList onSelect={() => setSessionsOpen(false)} /></div></Modal>
  </div>;
}
