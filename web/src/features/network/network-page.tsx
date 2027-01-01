import { useState, type FormEvent } from "react";
import { Link, useSearch } from "@tanstack/react-router";
import { ChevronLeft } from "lucide-react";
import { validateWorkOrderNewSearch } from "@/features/work-orders/work-order-route-search";
import { WorkspacePage } from "@/components/workspace-page";
import { Button } from "@/components/ui/button";
import { fieldClass } from "@/components/ui/field-styles";
import { useAddAllowedHost, useAllowedHosts, useRemoveAllowedHost, type AllowedHost } from "@/api/hooks";
import { newIdempotencyKey } from "@/lib/idempotency";
import { cn } from "@/lib/utils";

function HostTag({ local }: { local: boolean }) {
  return (
    <span
      className={cn(
        "shrink-0 rounded-full border px-2 py-px text-xs",
        local ? "border-foreground text-foreground" : "border-border text-foreground-muted",
      )}
    >
      {local ? "Local" : "Public"}
    </span>
  );
}

function HostRow({ host, onRemove, removing }: { host: AllowedHost; onRemove: () => void; removing: boolean }) {
  return (
    <li className="flex items-center gap-3 border-b border-border/70 px-4 py-2 last:border-b-0 sm:px-5">
      <span className="min-w-0 truncate font-mono text-sm" title={host.host}>{host.host}</span>
      <HostTag local={host.local} />
      <Button
        variant="ghost"
        size="sm"
        className="ml-auto rounded-full"
        aria-label={`Remove ${host.host}`}
        disabled={removing}
        onClick={onRemove}
      >
        Remove
      </Button>
    </li>
  );
}

function AllowedHosts() {
  const query = useAllowedHosts();
  const add = useAddAllowedHost();
  const remove = useRemoveAllowedHost();
  const [filter, setFilter] = useState("");
  const [draft, setDraft] = useState("");
  const hosts = query.data?.hosts ?? [];
  const local = hosts.filter((host) => host.local).length;
  const needle = filter.trim().toLowerCase();
  const shown = needle ? hosts.filter((host) => host.host.includes(needle)) : hosts;

  async function submit(event: FormEvent) {
    event.preventDefault();
    const value = draft.trim();
    if (!value) return;
    try {
      await add.mutateAsync({ value, key: newIdempotencyKey("allowed-host-add") });
      setDraft("");
    } catch {
      // The form shows the server's reason.
    }
  }

  return (
    <section aria-labelledby="allowed-hosts-heading" className="max-w-4xl space-y-3">
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <h2 id="allowed-hosts-heading" className="text-base font-semibold">Allowed Hosts</h2>
        {query.data && (
          <>
            <span className="rounded-full bg-accent-subtle px-2.5 py-px text-sm">{hosts.length}</span>
            <span className="text-sm text-foreground-muted">{`${local} local, ${hosts.length - local} public`}</span>
          </>
        )}
      </div>
      <p className="text-sm text-foreground-muted">
        Local and private hosts are how agents reach apps on your machine or network, in every run that isn't Off. Public
        hosts matter only for runs set to Limited, since Full already allows them.
      </p>
      <div className="ui-card ui-paper overflow-hidden rounded-xl border border-border bg-surface">
        <div className="border-b border-border px-4 py-3 sm:px-5">
          <input
            type="search"
            aria-label="Filter hosts"
            placeholder="Filter hosts"
            value={filter}
            onChange={(event) => setFilter(event.target.value)}
            className={fieldClass}
          />
        </div>
        {remove.error && (
          <p role="alert" className="border-b border-border px-4 py-2 text-sm text-status-failed sm:px-5">
            {remove.error.message}
          </p>
        )}
        <div className="h-58 overflow-y-auto">
          {query.error ? (
            <div role="alert" className="p-4 text-sm">
              <p>The allowed hosts could not be loaded.</p>
              <Button variant="outline" size="sm" className="mt-3" onClick={() => void query.refetch()}>
                Try Again
              </Button>
            </div>
          ) : !query.data ? (
            <p role="status" className="p-4 text-sm text-foreground-muted">Loading allowed hosts…</p>
          ) : hosts.length === 0 ? (
            <p className="p-4 text-sm text-foreground-muted">
              No hosts yet. Add an app on this machine, such as localhost:3000, or a host on your network.
            </p>
          ) : shown.length === 0 ? (
            <p className="p-4 text-sm text-foreground-muted">No hosts match the filter.</p>
          ) : (
            <ul aria-label="Allowed hosts">
              {shown.map((host) => (
                <HostRow
                  key={host.host}
                  host={host}
                  removing={remove.isPending && remove.variables?.value === host.host}
                  onRemove={() => {
                    add.reset();
                    void remove.mutateAsync({ value: host.host, key: newIdempotencyKey("allowed-host-remove") }).catch(() => undefined);
                  }}
                />
              ))}
            </ul>
          )}
        </div>
        <form onSubmit={submit} className="space-y-2 border-t border-border px-4 py-3 sm:px-5">
          <div className="flex flex-col gap-2 sm:flex-row">
            <input
              aria-label="Host"
              placeholder="localhost:3000 or wiki.internal"
              value={draft}
              onChange={(event) => {
                setDraft(event.target.value);
                if (add.error) add.reset();
                if (remove.error) remove.reset();
              }}
              autoComplete="off"
              spellCheck={false}
              className={cn(fieldClass, "font-mono")}
            />
            <Button type="submit" variant="outline" className="rounded-full" disabled={add.isPending || !draft.trim()}>
              Add Host
            </Button>
          </div>
          {add.error ? (
            <p role="alert" className="text-sm text-status-failed">{add.error.message}</p>
          ) : (
            <p className="text-xs text-foreground-muted">
              An app on this machine, such as localhost:5432, works with any protocol. Hosts on your network work over HTTP
              and HTTPS.
            </p>
          )}
        </form>
      </div>
    </section>
  );
}

export function NetworkPage() {
  const { return: back } = useSearch({ from: "/network" });
  return (
    <WorkspacePage
      back={
        back && (
          <Link
            to="/work-orders/new"
            search={validateWorkOrderNewSearch(Object.fromEntries(new URLSearchParams(back.split("?")[1] ?? "")))}
            className="inline-flex min-h-9 items-center gap-1.5 rounded-full border border-border bg-surface py-1.5 pl-2.5 pr-3.5 text-sm font-medium text-foreground hover:border-border-strong"
          >
            <ChevronLeft aria-hidden="true" className="h-4 w-4" />
            Back to Work Order
          </Link>
        )
      }
      section="Network"
      eyebrow="What Agents Can Reach"
      wash="stroke"
      title="Network"
      description="What agents can reach beyond each run's Internet Access."
    >
      <AllowedHosts />
    </WorkspacePage>
  );
}
