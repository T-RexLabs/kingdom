import { EmptyState } from "@/components/empty-state";
import { WorkspacePage } from "@/components/workspace-page";
import { Button } from "@/components/ui/button";
import { useAgentTools, type AgentTools } from "@/api/hooks";
import { statusDotClass, statusTextClass } from "@/lib/status-system";
import { cn } from "@/lib/utils";

type Folder = AgentTools["folders"][number];
type Toolchain = AgentTools["toolchains"][number];
type Row = { status: Folder["status"]; paths: string[]; reason?: string };

const statusLabels: Record<Folder["status"], string> = { available: "Available", left_out: "Left Out", system: "System" };

/** Consecutive system folders share one row; every other folder keeps its own,
 * so the rows read in PATH order. */
function rows(folders: Folder[]): Row[] {
  const result: Row[] = [];
  for (const folder of folders) {
    const last = result.at(-1);
    if (folder.status === "system" && last?.status === "system") last.paths.push(folder.path);
    else result.push({ status: folder.status, paths: [folder.path], reason: folder.reason });
  }
  return result;
}

function displayPath(path: string, home?: string) {
  if (home && (path === home || path.startsWith(`${home}/`))) return `~${path.slice(home.length)}`;
  return path;
}

function Status({ status }: { status: Folder["status"] }) {
  return (
    <span className={cn("inline-flex shrink-0 items-center gap-2 text-xs", statusTextClass(status))}>
      <span aria-hidden="true" className={cn("h-1.5 w-1.5 rounded-full", statusDotClass(status))} />
      {statusLabels[status]}
    </span>
  );
}

function FolderList({ label, items, home }: { label: string; items: Row[]; home?: string }) {
  return (
    <ul aria-label={label} className="ui-card ui-paper divide-y divide-border overflow-hidden rounded-xl border border-border bg-surface">
      {items.map((row, index) => (
        <li key={`${index}:${row.paths.join(":")}`} className="flex flex-wrap items-start justify-between gap-x-5 gap-y-1 px-5 py-4 sm:px-6">
          <div className="min-w-0 flex-1">
            <p className="break-all font-mono text-sm">{row.paths.map((path) => displayPath(path, home)).join(" · ")}</p>
            {row.reason && <p className="mt-1 text-sm text-foreground-muted">{row.reason}</p>}
          </div>
          <Status status={row.status} />
        </li>
      ))}
    </ul>
  );
}

/** What agents may do with a shared toolchain beyond running it. */
const toolchainNotes: Record<string, string> = {
  Rust: "Toolchains a project pins that aren't installed are downloaded for each run.",
  Python: "Only installed Pythons are used.",
};

function ToolchainList({ items, home }: { items: Toolchain[]; home?: string }) {
  return (
    <ul aria-label="Toolchains" className="ui-card ui-paper divide-y divide-border overflow-hidden rounded-xl border border-border bg-surface">
      {items.map((toolchain) => (
        <li key={toolchain.name} className="flex flex-wrap items-start justify-between gap-x-5 gap-y-1 px-5 py-4 sm:px-6">
          <div className="min-w-0 flex-1">
            <p className="text-sm font-medium">{toolchain.name}</p>
            <p className="mt-0.5 break-all font-mono text-sm">
              {displayPath(toolchain.path, home)}
              {toolchain.detail && <span className="text-foreground-muted"> ({toolchain.detail})</span>}
            </p>
            {toolchain.status === "left_out"
              ? toolchain.reason && <p className="mt-1 text-sm text-foreground-muted">{toolchain.reason}</p>
              : toolchainNotes[toolchain.name] && <p className="mt-1 text-sm text-foreground-muted">{toolchainNotes[toolchain.name]}</p>}
          </div>
          <Status status={toolchain.status} />
        </li>
      ))}
    </ul>
  );
}

export function ToolsPage() {
  const query = useAgentTools();
  const tools = query.data;
  const home = tools?.home;
  const pathRows = rows(tools?.folders ?? []);
  const extraRows: Row[] = (tools?.extra_folders ?? []).map((path) => ({ status: "available", paths: [path] }));
  const toolchains = tools?.toolchains ?? [];
  return (
    <WorkspacePage
      section="Tools"
      eyebrow="What Agents Can Run"
      wash="stroke"
      title="Tools"
      description="The folders and toolchains agents' commands can use, read-only. Kingdom reads them when it starts, so restart it to pick up changes."
    >
      {query.error ? (
        <div role="alert" className="rounded-lg border border-status-failed/40 p-4 text-sm">
          <p>The tool folders could not be loaded.</p>
          <Button variant="outline" size="sm" className="mt-3" onClick={() => void query.refetch()}>
            Try Again
          </Button>
        </div>
      ) : !tools ? (
        <p role="status" className="text-sm text-foreground-muted">Loading tool folders…</p>
      ) : pathRows.length === 0 && extraRows.length === 0 && toolchains.length === 0 ? (
        <EmptyState title="No Tool Folders">
          Agents can run only the programs their sandbox provides. Add folders under provider.sandbox.toolchain_roots in the Kingdom configuration.
        </EmptyState>
      ) : (
        <div className="space-y-8">
          {pathRows.length > 0 && (
            <section className="space-y-3">
              <h2 className="text-sm font-medium text-foreground-muted">PATH Folders</h2>
              <FolderList label="PATH folders" items={pathRows} home={home} />
            </section>
          )}
          {extraRows.length > 0 && (
            <section className="space-y-3">
              <h2 className="text-sm font-medium text-foreground-muted">Extra Folders from toolchain_roots</h2>
              <FolderList label="Extra folders" items={extraRows} home={home} />
            </section>
          )}
          {toolchains.length > 0 && (
            <section className="space-y-3">
              <h2 className="text-sm font-medium text-foreground-muted">Toolchains</h2>
              <ToolchainList items={toolchains} home={home} />
            </section>
          )}
          <p className="text-sm text-foreground-muted">Package caches are shared by a run's agents and deleted when the run ends.</p>
        </div>
      )}
    </WorkspacePage>
  );
}
