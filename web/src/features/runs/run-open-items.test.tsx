import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { TestThemeProvider } from "@/test/theme-provider";
import { RunOpenItems } from "./run-open-items";

describe("RunOpenItems", () => {
  it("says when items show as each step raised them, and names each step once", () => {
    render(
      <TestThemeProvider>
        <RunOpenItems
          openItems={{
            summarized: false,
            items: [
              { text: "The director must approve the limits.", raised_by: [{ node_id: "plan_drafting", required_role: "plan-author" }] },
              { text: "Director approval is still needed.", raised_by: [{ node_id: "quality_validation", required_role: "qa-validator" }, { node_id: "quality_validation_2", required_role: "qa-validator" }] },
            ],
          }}
        />
      </TestThemeProvider>,
    );
    expect(screen.getByText(/Shown as each step raised them/)).toBeInTheDocument();
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
    expect(screen.getAllByText(/^Raised by /).map((node) => node.textContent)).toEqual([
      expect.not.stringContaining(" and "),
      expect.not.stringContaining(" and "),
    ]);
  });
});
