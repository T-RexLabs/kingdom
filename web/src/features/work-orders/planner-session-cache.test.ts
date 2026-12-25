import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import { removeDeletedPlanningSession } from "./planner-session-cache";

function runWithItemSession(sessionId?: string) {
  return { run_id: "run", open_items: { summarized: true, items: [{ text: "Confirm the currency.", raised_by: [], planning_session_id: sessionId }] } };
}

describe("removeDeletedPlanningSession", () => {
  it("drops cached runs whose Open Item links to the deleted session, and only those", () => {
    const qc = new QueryClient();
    qc.setQueryData(["runs", "run-a"], runWithItemSession("session-1"));
    qc.setQueryData(["runs", "run-b"], runWithItemSession("session-2"));
    qc.setQueryData(["runs", "run-c"], runWithItemSession());

    removeDeletedPlanningSession(qc, "session-1");

    expect(qc.getQueryData(["runs", "run-a"])).toBeUndefined();
    expect(qc.getQueryData(["runs", "run-b"])).toBeDefined();
    expect(qc.getQueryData(["runs", "run-c"])).toBeDefined();
  });
});
