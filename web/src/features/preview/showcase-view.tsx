import { useId } from "react";
import { PopoverListbox } from "@/components/ui/popover-listbox";
import { RelativeTime } from "@/components/ui/relative-time";
import { SelectTriggerContent } from "@/components/ui/select-trigger";
import { RoleAvatar, useRoleIdentity } from "@/theme";
import { FrameWidthToggle, FramedViewport, PreviewFrame } from "./preview-frame";
import { latestVersion, type FrameWidth, type ShowcaseSource, type ShowcaseVersionView } from "./preview-model";
import { PreviewToolbar } from "./preview-toolbar";

/**
 * One showcase version: who published it and when, a choice of versions when
 * there are several, and the page itself. Leave out onFrameWidthChange where
 * there is no room to choose a width, such as a phone.
 */
export function ShowcaseView({
  showcase,
  version,
  onVersionChange,
  frameWidth,
  onFrameWidthChange,
}: {
  showcase: ShowcaseSource;
  version: ShowcaseVersionView;
  onVersionChange(version: number): void;
  frameWidth: FrameWidth;
  onFrameWidthChange?(next: FrameWidth): void;
}) {
  const identity = useRoleIdentity(version.role);
  const triggerId = useId();
  const newest = latestVersion(showcase).version;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PreviewToolbar>
        <span className="flex min-w-0 flex-1 items-center gap-2 px-1 text-xs text-foreground-muted">
          <RoleAvatar role={version.role} size={20} />
          <span className="truncate">
            {identity.name} · {version.fromPlanning && "From Planning · "}
            <RelativeTime iso={version.createdAt} />
          </span>
        </span>
        {showcase.versions.length > 1 && (
          <PopoverListbox
            triggerId={triggerId}
            triggerRole="button"
            triggerAriaLabel="Showcase Version"
            triggerClassName="ui-field group flex h-8 shrink-0 items-center rounded-md border border-border bg-background px-2.5 text-xs text-foreground hover:border-border-strong"
            triggerContent={<SelectTriggerContent>Version {version.version}</SelectTriggerContent>}
            items={[...showcase.versions].reverse().map((item) => ({
              id: String(item.version),
              label: item.version === newest ? `Version ${item.version} · Latest` : `Version ${item.version}`,
            }))}
            selectedId={String(version.version)}
            onSelect={(id) => onVersionChange(Number(id))}
          />
        )}
        {onFrameWidthChange && <FrameWidthToggle value={frameWidth} onChange={onFrameWidthChange} />}
      </PreviewToolbar>
      <FramedViewport width={frameWidth}>
        {/* A new frame per version: navigating a loaded frame would add browser history. */}
        <PreviewFrame key={version.url} url={version.url} title={`${showcase.title}, version ${version.version}`} />
      </FramedViewport>
    </div>
  );
}
