import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { agentSourceId, liveAppSource, type AgentSource, type LiveAppSource, type ShowcaseSource } from "./preview-model";
import { readOpenChoice, rememberOpenChoice, REMEMBERED_SCOPES, usePreviewState } from "./preview-state";

function showcase(id: string, versions = 1): ShowcaseSource {
  return {
    id,
    title: id,
    versions: Array.from({ length: versions }, (_, index) => ({
      version: index + 1,
      url: `http://localhost:49231/showcases/${id}/${index + 1}`,
      createdAt: "2026-12-26T10:00:00Z",
      role: "builder",
    })),
  };
}

type Props = { scopeKey: string; live: LiveAppSource | null; lookedAt: LiveAppSource[]; agents: AgentSource[]; showcases: ShowcaseSource[]; loaded: boolean; splitWidth: number | null };

function agent(attemptId: string): AgentSource {
  const owner = { kind: "attempt" as const, id: attemptId };
  return { kind: "agent", id: agentSourceId(owner), runId: "run-a", owner, title: "Chief Engineer's Browser" };
}

const LIVE = liveAppSource("run-a");
const WIDE = 1200;
const NARROW = 500;

function render(initial: Partial<Props> = {}) {
  return renderHook((props: Props) => usePreviewState(props), {
    initialProps: { scopeKey: "run:a", live: null, lookedAt: [], agents: [], showcases: [showcase("one")], loaded: true, splitWidth: WIDE, ...initial },
  });
}

describe("usePreviewState", () => {
  beforeEach(() => localStorage.clear());

  it("stays closed until the split is measured, then docks where there is room", () => {
    const { result, rerender } = render({ splitWidth: null });
    expect(result.current.layout).toBe("closed");
    rerender({ scopeKey: "run:a", live: null, lookedAt: [], agents: [], showcases: [showcase("one")], loaded: true, splitWidth: WIDE });
    expect(result.current).toMatchObject({ layout: "docked", docks: true });
    expect(result.current.selected?.id).toBe("one");
  });

  it("opens itself once a scope has a showcase, and remembers a close for that scope only", () => {
    const { result, rerender } = render({ showcases: [] });
    expect(result.current.layout).toBe("closed");
    rerender({ scopeKey: "run:a", live: null, lookedAt: [], agents: [], showcases: [showcase("one")], loaded: true, splitWidth: WIDE });
    expect(result.current.layout).toBe("docked");

    act(() => result.current.setOpen(false));
    expect(result.current.layout).toBe("closed");
    rerender({ scopeKey: "run:b", live: null, lookedAt: [], agents: [], showcases: [showcase("two")], loaded: true, splitWidth: WIDE });
    expect(result.current.layout).toBe("docked");
    expect(render().result.current.layout).toBe("closed");
  });

  it("keeps the open choices of the most recent scopes only", () => {
    for (let index = 0; index <= REMEMBERED_SCOPES; index += 1) rememberOpenChoice(`run:${index}`, "closed");
    expect(readOpenChoice("run:0")).toBeNull();
    expect(readOpenChoice("run:1")).toBe("closed");
    rememberOpenChoice("run:1", "open");
    rememberOpenChoice("run:new", "closed");
    expect(readOpenChoice("run:1")).toBe("open");
    expect(readOpenChoice("run:2")).toBeNull();
  });

  it("opens a phone sheet only when asked, and only for the visit", () => {
    const { result } = render({ splitWidth: NARROW });
    expect(result.current).toMatchObject({ layout: "closed", docks: false });
    act(() => result.current.show("one"));
    expect(result.current.layout).toBe("docked");
    expect(result.current.frameWidth).toBe("desktop");
    expect(render({ splitWidth: NARROW }).result.current.layout).toBe("closed");
  });

  it("keeps a sheet closed once the pane was closed while docked", () => {
    const { result, rerender } = render({ splitWidth: NARROW });
    act(() => result.current.show("one"));
    rerender({ scopeKey: "run:a", live: null, lookedAt: [], agents: [], showcases: [showcase("one")], loaded: true, splitWidth: WIDE });
    expect(result.current.docks).toBe(true);
    act(() => result.current.setOpen(false));
    rerender({ scopeKey: "run:a", live: null, lookedAt: [], agents: [], showcases: [showcase("one")], loaded: true, splitWidth: NARROW });
    expect(result.current.layout).toBe("closed");
  });

  it("never lets a newer showcase take over the one on screen", () => {
    const { result, rerender } = render();
    expect(result.current.selected?.id).toBe("one");
    rerender({ scopeKey: "run:a", live: null, lookedAt: [], agents: [], showcases: [showcase("one"), showcase("two")], loaded: true, splitWidth: WIDE });
    expect(result.current.selected?.id).toBe("one");
    act(() => result.current.select("two"));
    expect(result.current.selected?.id).toBe("two");
    rerender({ scopeKey: "run:a", live: null, lookedAt: [], agents: [], showcases: [showcase("one")], loaded: true, splitWidth: WIDE });
    expect(result.current.selected?.id).toBe("one");
  });

  it("follows a showcase's newest version unless an older one was picked", () => {
    const { result, rerender } = render({ showcases: [showcase("one", 2)] });
    expect(result.current.version?.version).toBe(2);
    act(() => result.current.pickVersion(1));
    rerender({ scopeKey: "run:a", live: null, lookedAt: [], agents: [], showcases: [showcase("one", 3)], loaded: true, splitWidth: WIDE });
    expect(result.current.version?.version).toBe(1);
    act(() => result.current.pickVersion(3));
    rerender({ scopeKey: "run:a", live: null, lookedAt: [], agents: [], showcases: [showcase("one", 4)], loaded: true, splitWidth: WIDE });
    expect(result.current.version?.version).toBe(4);
  });

  it("marks versions published during the visit until the pane shows them", () => {
    const { result, rerender } = render({ showcases: [showcase("one"), showcase("two")], splitWidth: NARROW });
    expect(result.current.unseen.size).toBe(0);
    rerender({ scopeKey: "run:a", live: null, lookedAt: [], agents: [], showcases: [showcase("one"), showcase("two", 2)], loaded: true, splitWidth: NARROW });
    expect([...result.current.unseen]).toEqual(["two"]);
    act(() => result.current.show("two"));
    expect(result.current.unseen.size).toBe(0);
  });

  it("opens on the Live App once the run declares one, and a showcase never takes over", () => {
    const { result, rerender } = render({ showcases: [] });
    expect(result.current.layout).toBe("closed");
    rerender({ scopeKey: "run:a", live: LIVE, lookedAt: [], agents: [], showcases: [], loaded: true, splitWidth: WIDE });
    expect(result.current.layout).toBe("docked");
    expect(result.current.selected).toMatchObject({ kind: "live", title: "Live App" });
    expect(result.current.version).toBeUndefined();
    rerender({ scopeKey: "run:a", live: LIVE, lookedAt: [], agents: [], showcases: [showcase("one")], loaded: true, splitWidth: WIDE });
    expect(result.current.selected?.kind).toBe("live");
    expect(result.current.sources.map((source) => source.id)).toEqual(["live:run-a", "one"]);
    act(() => result.current.select("one"));
    expect(result.current.selected?.id).toBe("one");
    act(() => result.current.select("live:run-a"));
    expect(result.current.selected?.kind).toBe("live");
  });

  it("keeps a showcase on screen when the run declares its Live App later", () => {
    const { result, rerender } = render();
    expect(result.current.selected?.id).toBe("one");
    rerender({ scopeKey: "run:a", live: LIVE, lookedAt: [], agents: [], showcases: [showcase("one")], loaded: true, splitWidth: WIDE });
    expect(result.current.selected?.id).toBe("one");
  });

  it("clamps and remembers the pane's share of the split", () => {
    const { result } = render();
    act(() => result.current.setFraction(0.95));
    expect(result.current.fraction).toBe(0.72);
    expect(render({ scopeKey: "run:other" }).result.current.fraction).toBe(0.72);
  });

  it("lists the agents' browsers after the Live App and before the showcases, and opens one on request", () => {
    const { result } = render({ live: LIVE, agents: [agent("attempt-1")] });
    expect(result.current.sources.map((source) => source.id)).toEqual(["live:run-a", "agent:attempt:attempt-1", "one"]);
    expect(result.current.selected?.id).toBe("live:run-a");
    act(() => result.current.show(agentSourceId({ kind: "attempt", id: "attempt-1" })));
    expect(result.current.selected?.id).toBe("agent:attempt:attempt-1");
  });

  it("keeps a watched agent's page as closed once it is gone, until another source is picked", () => {
    const { result, rerender } = render({ live: LIVE, agents: [agent("attempt-1")] });
    act(() => result.current.select(agentSourceId({ kind: "attempt", id: "attempt-1" })));
    rerender({ scopeKey: "run:a", live: LIVE, lookedAt: [], agents: [], showcases: [showcase("one")], loaded: true, splitWidth: WIDE });
    expect(result.current.selected).toMatchObject({ id: "agent:attempt:attempt-1", closed: true });
    act(() => result.current.select("live:run-a"));
    expect(result.current.sources.map((source) => source.id)).toEqual(["live:run-a", "one"]);
  });

  it("keeps an agent's page it opened on as closed once it is gone", () => {
    const { result, rerender } = render({ live: null, lookedAt: [], agents: [agent("attempt-1")], showcases: [] });
    act(() => result.current.setOpen(true));
    expect(result.current.selected?.id).toBe("agent:attempt:attempt-1");
    rerender({ scopeKey: "run:a", live: null, lookedAt: [], agents: [], showcases: [], loaded: true, splitWidth: WIDE });
    expect(result.current.selected).toMatchObject({ id: "agent:attempt:attempt-1", closed: true });
    expect(result.current.layout).toBe("docked");
  });

  it("never opens itself or picks an agent's browser on its own, even after it was opened before", () => {
    rememberOpenChoice("run:a", "open");
    const { result } = render({ live: null, lookedAt: [], agents: [agent("attempt-1")], showcases: [] });
    expect(result.current.layout).toBe("closed");
    expect(result.current.selected).toBeUndefined();
    act(() => result.current.show(agentSourceId({ kind: "attempt", id: "attempt-1" })));
    expect(result.current.layout).toBe("docked");
    expect(result.current.selected?.id).toBe("agent:attempt:attempt-1");
  });

  it("lists the Live Apps the planner opened first, but never opens or picks one by itself", () => {
    const looked = [liveAppSource("run-x", "Session Counter Live App")];
    const { result } = render({ scopeKey: "planning:s", lookedAt: looked, showcases: [] });
    expect(result.current.sources.map((source) => source.id)).toEqual(["live:run-x"]);
    expect(result.current.layout).toBe("closed");
    expect(result.current.selected).toBeUndefined();
    act(() => result.current.setOpen(true));
    expect(result.current.selected?.id).toBe("live:run-x");
    expect(result.current.layout).toBe("docked");
    act(() => result.current.setOpen(false));
    act(() => result.current.show("live:run-x"));
    expect(result.current.selected).toMatchObject({ kind: "live", runId: "run-x", title: "Session Counter Live App" });
    expect(result.current.layout).toBe("docked");
  });
});
