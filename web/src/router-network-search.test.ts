import { describe, expect, it } from "vitest";
import { validateNetworkSearch } from "./router";

describe("the Network route's way back", () => {
  it("keeps the work order's planning lineage, and offers no way back otherwise", () => {
    expect(validateNetworkSearch({ from_work_order: true, planning_session_id: "ps_1", planning_draft_id: "pd_2", extra: "x" })).toEqual({
      from_work_order: true, planning_session_id: "ps_1", planning_draft_id: "pd_2",
    });
    expect(validateNetworkSearch({ from_work_order: true })).toEqual({ from_work_order: true });
    expect(validateNetworkSearch({ from_work_order: "true", planning_session_id: "ps_1" })).toEqual({});
    expect(validateNetworkSearch({})).toEqual({});
  });
});
