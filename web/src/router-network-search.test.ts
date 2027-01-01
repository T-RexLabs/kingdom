import { describe, expect, it } from "vitest";
import { router } from "./router";

describe("the Network route's way back", () => {
  it("accepts only the work order form's own path", () => {
    const validate = router.routesByPath["/network"].options.validateSearch as (search: Record<string, unknown>) => { return?: string };
    expect(validate({ return: "/work-orders/new?planning_session_id=s&planning_draft_id=d" })).toEqual({ return: "/work-orders/new?planning_session_id=s&planning_draft_id=d" });
    for (const back of ["//evil.example/work-orders/new", "https://evil.example", "/runs", 42]) {
      expect(validate({ return: back })).toEqual({});
    }
  });
});
