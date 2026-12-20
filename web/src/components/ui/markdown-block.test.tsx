import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { MarkdownBlock } from "./markdown-block";

describe("MarkdownBlock", () => {
  it("styles headings so they stand apart from body text, scaled to the surrounding text", () => {
    render(<MarkdownBlock content={"# Plan\n\n## Objective\n\n### Step\n\n#### Detail\n\nBody text."} />);

    for (const level of [1, 2, 3, 4]) {
      expect(screen.getByRole("heading", { level })).toHaveClass("font-semibold");
    }
    expect(screen.getByRole("heading", { level: 1 })).toHaveClass("text-[1.25em]");
    expect(screen.getByRole("heading", { level: 2 })).toHaveClass("text-[1.125em]");
    expect(screen.getByText("Body text.")).not.toHaveClass("font-semibold");
  });

  it("sets quotes off from body text", () => {
    const { container } = render(<MarkdownBlock content={"> Quoted note."} />);

    expect(container.querySelector("blockquote")).toHaveClass("border-l-2");
  });
});
