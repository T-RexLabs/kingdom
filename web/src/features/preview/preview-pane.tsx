import { ExternalLink, Maximize2, Minimize2, X } from "lucide-react";
import { buttonVariants } from "@/components/ui/button-variants";
import { cn } from "@/lib/utils";
import { AgentBrowserNotice } from "./agent-browser-notice";
import { AgentView } from "./agent-view";
import { LiveAppView } from "./live-app-view";
import { usePreview } from "./preview-context";
import { PreviewSourcePicker } from "./preview-source-picker";
import { ToolbarIconButton } from "./preview-toolbar";
import { ShowcaseView } from "./showcase-view";

/** The pane's content: a header that says what is shown and where the pane sits, and the source below it. */
export function PreviewPane() {
  const preview = usePreview();
  const { sources, selected, version, layout, docks, runId } = preview;
  if (!selected) return null;
  const expanded = layout === "expanded";
  // The browser's install matters for the run whose page is shown, else the page's own run.
  const noticeRunId = selected.kind === "showcase" ? runId : selected.runId;
  const header = (newTabHref: string | undefined) => (
    <>
      <div className="flex h-12 shrink-0 items-center gap-1.5 border-b border-border pl-1.5 pr-2">
        <div className="flex min-w-0 flex-1 items-center">
          <PreviewSourcePicker sources={sources} selected={selected} unseen={preview.unseen} onSelect={preview.select} />
        </div>
        {newTabHref && (
          <a
            href={newTabHref}
            target="_blank"
            rel="noopener noreferrer"
            aria-label="Open in new tab"
            title="Open in new tab"
            className={cn(buttonVariants({ variant: "ghost", size: "icon" }), "min-h-8 min-w-8 shrink-0 p-1.5")}
          >
            <ExternalLink aria-hidden="true" className="h-4 w-4" />
          </a>
        )}
        {docks && (
          <ToolbarIconButton label={expanded ? "Restore preview" : "Expand preview"} onClick={() => preview.setExpanded(!expanded)}>
            {expanded ? <Minimize2 aria-hidden="true" className="h-4 w-4" /> : <Maximize2 aria-hidden="true" className="h-4 w-4" />}
          </ToolbarIconButton>
        )}
        <ToolbarIconButton label="Close preview" onClick={() => preview.setOpen(false)}>
          <X aria-hidden="true" className="h-4 w-4" />
        </ToolbarIconButton>
      </div>
      {noticeRunId && <AgentBrowserNotice runId={noticeRunId} />}
    </>
  );
  const onFrameWidthChange = docks ? preview.setFrameWidth : undefined;
  if (selected.kind === "live") {
    return <LiveAppView key={selected.id} runId={selected.runId} header={header} frameWidth={preview.frameWidth} onFrameWidthChange={onFrameWidthChange} />;
  }
  if (selected.kind === "agent") {
    return <AgentView key={selected.id} runId={selected.runId} owner={selected.owner} closed={Boolean(selected.closed)} header={header} />;
  }
  if (!version) return null;
  return (
    <>
      {header(version.url)}
      <ShowcaseView
        showcase={selected}
        version={version}
        onVersionChange={preview.pickVersion}
        frameWidth={preview.frameWidth}
        onFrameWidthChange={onFrameWidthChange}
      />
    </>
  );
}
