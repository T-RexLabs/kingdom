import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { useAddAllowedHost, usePlanningSessionNetworkHosts, useRunNetworkHosts, type NetworkHost } from "@/api/hooks-network";
import { Button } from "@/components/ui/button";
import { newIdempotencyKey } from "@/lib/idempotency";
import { cn } from "@/lib/utils";
import { ActivityNetworkContext } from "./activity-network-model";

/** The hosts a run attempt's commands asked for, for its activity rows. */
export function AttemptNetwork({ runId, attemptId, children }: { runId: string; attemptId: string | null; children: ReactNode }) {
  const list = useRunNetworkHosts(runId).data?.hosts;
  const hosts = useMemo(() => (attemptId ? (list ?? []).filter((host) => host.attempt_id === attemptId) : []), [list, attemptId]);
  return <ActivityNetworkContext value={hosts}>{children}</ActivityNetworkContext>;
}

/** The hosts a planning session's planner's page calls asked for, for its chat's activity rows. */
export function PlanningSessionNetwork({ sessionId, children }: { sessionId: string | null; children: ReactNode }) {
  const list = usePlanningSessionNetworkHosts(sessionId).data?.hosts;
  const hosts = useMemo(() => list ?? [], [list]);
  return <ActivityNetworkContext value={hosts}>{children}</ActivityNetworkContext>;
}

const outcomeLabels: Record<NetworkHost["outcome"], string> = { reached: "Reached", refused: "Blocked", unreachable: "Couldn't Reach" };

function sentence(text: string): string {
  return text ? text[0].toUpperCase() + text.slice(1) + "." : text;
}

function AllowHost({ entry }: { entry: string }) {
  const add = useAddAllowedHost();
  const [added, setAdded] = useState(false);
  const confirmation = useRef<HTMLParagraphElement>(null);
  // The button goes once it's used, so focus moves to what replaced it.
  useEffect(() => {
    if (added) confirmation.current?.focus();
  }, [added]);
  if (added)
    return (
      <p ref={confirmation} tabIndex={-1} role="status" className="text-xs text-foreground-muted outline-none">
        Added to Allowed Hosts. Later commands can reach it.
      </p>
    );
  return (
    <div className="space-y-1">
      <Button
        variant="outline"
        size="sm"
        className="rounded-full"
        disabled={add.isPending}
        onClick={() =>
          void add
            .mutateAsync({ value: entry, key: newIdempotencyKey("allowed-host-add") })
            .then(() => setAdded(true))
            .catch(() => undefined)
        }
      >
        Add to Allowed Hosts
      </Button>
      {add.error && <p role="alert" className="text-xs text-status-failed">{add.error.message}</p>}
    </div>
  );
}

/** The hosts one command asked for: what it reached, and what Kingdom blocked and why. */
export function ActivityNetworkList({ hosts }: { hosts: NetworkHost[] }) {
  const heading = useId();
  return (
    <section aria-labelledby={heading} className="space-y-1.5">
      <h4 id={heading} className="text-xs font-medium text-foreground">Network</h4>
      <ul className="divide-y divide-border/60 rounded-md border border-border/70">
        {hosts.map((host) => (
          <li key={`${host.host}:${host.port}:${host.outcome}`} className="space-y-1.5 px-2.5 py-2">
            <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-xs">
              <span className="break-all font-mono text-foreground">{`${host.host}:${host.port}`}</span>
              <span className={cn(host.outcome === "refused" ? "text-status-failed" : "text-foreground-muted")}>{outcomeLabels[host.outcome]}</span>
              {host.requests > 1 && <span className="text-foreground-subtle">{`${host.requests} requests`}</span>}
            </div>
            {host.reason && <p className="text-xs text-foreground-muted">{sentence(host.reason)}</p>}
            {host.outcome === "refused" && host.allow_entry && <AllowHost entry={host.allow_entry} />}
          </li>
        ))}
      </ul>
    </section>
  );
}
