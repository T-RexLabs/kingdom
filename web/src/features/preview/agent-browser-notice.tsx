import { useRunBrowser } from "@/api/hooks-browser";
import { CopyButton } from "@/components/ui/copy-button";

/** The browser's own error, as a sentence. */
function sentence(text: string) {
  const trimmed = text.trim().replace(/\.$/, "");
  return trimmed ? `${trimmed[0].toUpperCase()}${trimmed.slice(1)}.` : "";
}

/**
 * Says when the browser agents look at pages with could not be installed,
 * and gives the command that fixes it when there is one. Agents' page calls
 * fail until then, and the next one tries the install again.
 */
export function AgentBrowserNotice({ runId }: { runId: string }) {
  const browser = useRunBrowser(runId).data;
  if (browser?.install !== "failed") return null;
  return (
    <div role="status" className="shrink-0 border-b border-status-failed/30 bg-status-failed/10 px-3 py-2.5 text-xs">
      <p className="font-medium text-status-failed">Agents Can't Open Pages</p>
      {browser.fix ? (
        <>
          <p className="mt-0.5 text-foreground-muted">The browser agents use needs system libraries that are missing. Install them, and the next page call tries again.</p>
          <div className="mt-2 flex items-center gap-2">
            <code className="min-w-0 flex-1 truncate rounded bg-surface px-2 py-1 font-mono text-foreground" title={browser.fix}>
              {browser.fix}
            </code>
            <CopyButton value={browser.fix} label="Copy the install command" />
          </div>
        </>
      ) : (
        <p className="mt-0.5 text-foreground-muted">{sentence(browser.problem ?? "the browser could not be installed")} The next page call tries again.</p>
      )}
    </div>
  );
}
