import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useShipWork } from "./use-ship-work";

type Run = { run_id: string; updated_at: string; display_state?: string; autonomous_approvals?: boolean; plan_state?: string };
const now = Date.parse("2026-12-02T12:00:00Z");
let pending: Run[], succeeded: Run[], running: Run[], arrived: number;

vi.mock("@/api/hooks", () => ({
  usePendingGovernanceRuns: () => ({ data: { items: pending } }),
  useRuns: ({ stateFilter }: { stateFilter: string }) => stateFilter === "succeeded"
    ? { data: { items: succeeded }, dataUpdatedAt: arrived }
    : { data: { items: running }, dataUpdatedAt: arrived },
}));

const at = (s: number) => new Date(now + s * 1000).toISOString();
const waitingRun: Run = { run_id: "w", updated_at: at(0), display_state: "awaiting_final_decision", autonomous_approvals: false, plan_state: "approved" };

beforeEach(() => {
  vi.useFakeTimers({ now });
  pending = [];
  succeeded = [];
  running = [];
  arrived = now;
});
afterEach(() => vi.useRealTimers());

it("rests with nothing to do, and works while any Mission runs", () => {
  const { result, rerender } = renderHook(() => useShipWork());
  expect(result.current).toBe("resting");
  running = [{ run_id: "r", updated_at: at(0) }];
  rerender();
  expect(result.current).toBe("working");
});

it("is just home for a minute after a Mission succeeds, then back to the rest of the work", () => {
  running = [{ run_id: "r", updated_at: at(0) }];
  // Older successes first: the list is in the order Missions started, so the one home last can be anywhere in it.
  succeeded = [{ run_id: "a", updated_at: at(-3600) }, { run_id: "b", updated_at: at(-10) }];
  const { result } = renderHook(() => useShipWork());
  expect(result.current).toBe("shipped");
  act(() => vi.advanceTimersByTime(50_000));
  expect(result.current).toBe("working");
});

it("doesn't take news that arrives late for a Mission just home", () => {
  succeeded = [{ run_id: "b", updated_at: at(-10) }];
  arrived = now + 120_000;
  const { result } = renderHook(() => useShipWork());
  expect(result.current).toBe("resting");
});

it("puts a Mission waiting for your decision above all the rest", () => {
  running = [{ run_id: "r", updated_at: at(0) }];
  succeeded = [{ run_id: "b", updated_at: at(-5) }];
  pending = [waitingRun];
  const { result, rerender } = renderHook(() => useShipWork());
  expect(result.current).toBe("waiting");
  // One that approves itself waits on no one.
  pending = [{ ...waitingRun, autonomous_approvals: true }];
  rerender();
  expect(result.current).toBe("shipped");
});
