import {activityPayload, availableActivityContent} from "./activity-test-helpers";
import { describe, expect, it } from "vitest";
import { buildActivityState, parseActivityEvent } from "./activity-view";

describe("parseActivityEvent", () => {
  it("uses the canonical event identity for runtime ACP phases without inventing provider identity", () => {
    const item = parseActivityEvent({ payload: activityPayload({ kind: "kingdom.phase", activity_id: undefined, phase: "provider_session_open", label: "Opening provider session" }), eventId: "run:3" });
    expect(item).toMatchObject({ id: "run:3", eventId: "run:3", kind: "progress", label: "Opening provider session" });
    expect(item?.providerPartId).toBeUndefined();
    expect(parseActivityEvent({ payload: activityPayload({ kind: "kingdom.tool", activity_id: undefined, label: "Tool Call" }), eventId: "run:4" })).toBeNull();
  });
  it("maps a reasoning payload into a thinking item", () => {
    const item = parseActivityEvent({
      payload: activityPayload({kind:"kingdom.reasoning",activity_id:"p1",label:"Thinking",reasoning:availableActivityContent("step")}),
      eventId: "evt-1",
      createdAt: "2026-06-14T10:00:00Z",
    });
    expect(item).toMatchObject({ id: "p1", kind: "thinking", label: "Thinking", detail: "step" });
  });

  it("maps a tool payload, preserving its stable identity and exact input preview", () => {
    const tool = parseActivityEvent({
      payload: activityPayload({kind:"kingdom.tool",activity_id:"evt-2",label:"Reading foo.go",input:availableActivityContent('{"path":"foo.go"}')}),
      eventId: "evt-2",
    });
    expect(tool).toMatchObject({ id: "evt-2", kind: "tool", label: "Reading foo.go", input: '{"path":"foo.go"}' });
  });

  it("returns null for payloads without a recognized activity kind", () => {
    expect(parseActivityEvent({ payload: { foo: "bar" }, eventId: "evt-3" })).toBeNull();
    expect(parseActivityEvent({ payload: { kind: "kingdom.tool" }, eventId: "" })).toBeNull();
  });
});

describe("buildActivityState", () => {
  it("lists the web pages opened and the searches made, once each", () => {
    const tool = (id: string, sequence: number, toolName: string, input: string, toolStatus = "completed") => ({ id, eventId: `event-${sequence}`, sequence, kind: "tool" as const, toolName, toolStatus, label: toolName, input });
    const state = buildActivityState({
      durableItems: [
        tool("search-1", 1, "websearch", '{"query":"sqlite wal mode"}'),
        tool("open-1", 2, "page_open", '{"url":"https://sqlite.org/wal.html"}'),
        tool("open-2", 3, "page_open", '{"url":"https://SQLITE.org/wal.html"}'),
        tool("open-app", 4, "page_open", '{"path":"/settings"}'),
        tool("open-failed", 5, "page_open", '{"url":"https://blocked.example/"}', "failed"),
        tool("search-2", 6, "websearch", '{"query":"Sqlite WAL mode "}'),
        tool("search-3", 7, "websearch", '{"query":"wal checkpoint"}', "running"),
      ],
    });
    expect(state.sources.pages).toEqual([{ id: "open-1", url: "https://sqlite.org/wal.html", label: "sqlite.org/wal.html" }]);
    expect(state.sources.searches).toEqual([{ id: "search-1", query: "sqlite wal mode" }]);
  });
});

it("retains observed messages independently from reasoning and reconciles repeated parts", () => {
  const content = availableActivityContent("Exact response");
  const first = parseActivityEvent({payload:activityPayload({kind:"kingdom.message",activity_id:"same-part",invocation_id:"inv",provider_part_id:"p",label:"Provider Message",message:content}),eventId:"message-1"});
  expect(first).toMatchObject({kind:"message",messageContent:content,invocationId:"inv",providerPartId:"p"});
  const next = parseActivityEvent({payload:activityPayload({kind:"kingdom.message",activity_id:"same-part",invocation_id:"inv",sequence:2,label:"Provider Message",message:availableActivityContent("Complete response")}),eventId:"message-2"});
  const state = buildActivityState({durableItems:[first!],liveItems:[next!,first!]});
  expect(state.items).toHaveLength(1);
  expect(state.items[0].eventId).toBe("message-2");
  expect(state.items[0].kind).toBe("message");
});
