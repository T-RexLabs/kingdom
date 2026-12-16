import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { RunReworkSummary } from "./run-rework-summary";

const run = {
  reviews: true,
  validations: true,
  when_rounds_run_out: "pass_and_continue" as const,
  review_rework_cycles: 2,
  validation_rework_waves: 1,
  max_execution_review_cycles: 5,
  max_validation_rework_cycles: 3,
};

describe("run rework summary", () => {
  it("shows each gate's rework rounds against its own limit", () => {
    render(<RunReworkSummary run={run} />);
    expect(screen.getByText("Review Rounds").parentElement).toHaveTextContent("2 / 5");
    expect(screen.getByText("Validation Rounds").parentElement).toHaveTextContent("1 / 3");
    expect(screen.queryByText("Not Rerun After Limit")).not.toBeInTheDocument();
  });
  it("shows no limit when the run keeps going until approved", () => {
    render(<RunReworkSummary run={{ ...run, when_rounds_run_out: "keep_going" }} />);
    expect(screen.getAllByText("· No Limit")).toHaveLength(2);
    expect(screen.queryByText("/ 5")).not.toBeInTheDocument();
  });
  it("shows a switched-off gate as Off", () => {
    render(<RunReworkSummary run={{ ...run, reviews: false, max_execution_review_cycles: 0 }} />);
    expect(screen.getByText("Review Rounds").parentElement).toHaveTextContent("Off");
    expect(screen.getByText("Review Rounds").parentElement).not.toHaveTextContent("/ 0");
    expect(screen.getByText("Validation Rounds").parentElement).toHaveTextContent("1 / 3");
  });
  it("marks the gate that was not run again after its limit", () => {
    render(<RunReworkSummary run={{ ...run, review_rework_cycles: 5, review_not_rerun: "limit_reached" }} />);
    expect(screen.getByText("Review Rounds").parentElement).toHaveTextContent("5 / 5Not Rerun After Limit");
    expect(screen.getByText("Validation Rounds").parentElement).not.toHaveTextContent("Not Rerun");
  });
  it("says the Operator continued without a gate", () => {
    render(<RunReworkSummary run={{ ...run, validation_rework_waves: 3, validation_not_rerun: "operator_continued" }} />);
    expect(screen.getByText("Validation Rounds").parentElement).toHaveTextContent("3 / 3Continued Without Validation");
    expect(screen.queryByText("Not Rerun After Limit")).not.toBeInTheDocument();
  });
});
