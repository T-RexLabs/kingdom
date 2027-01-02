import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { AgentPointer } from "@/api/hooks-browser";
import { AgentCursor } from "./agent-cursor";

const page = { width: 1280, height: 800 };
const size = { width: 640, height: 400 };
const click: AgentPointer = { action: "click", x: 100, y: 200, width: 80, height: 40, seq: 1 };

describe("AgentCursor", () => {
  it("shows nothing before the agent acts", () => {
    const { container } = render(<AgentCursor page={page} size={size} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("points at the middle of the element, scaled to the frame, and outlines it, with a ripple for a click", () => {
    render(<AgentCursor pointer={click} page={page} size={size} />);
    expect(screen.getByTestId("agent-cursor-arrow").style.transform).toBe("translate(70px, 110px)");
    const outline = screen.getByTestId("agent-cursor-outline");
    expect(outline.style.width).toBe("40px");
    expect(outline.style.transform).toBe("translate(50px, 100px)");
    expect(screen.getByTestId("agent-cursor-ripple")).toBeInTheDocument();
    // The first action places the cursor without a glide.
    expect(screen.getByTestId("agent-cursor-arrow").style.transition).toContain("0ms");
  });

  it("glides longer the farther it goes, within bounds, and marks typing without a ripple", () => {
    const { rerender } = render(<AgentCursor pointer={click} page={page} size={size} />);
    rerender(<AgentCursor pointer={{ ...click, action: "type", x: 1100, y: 700, seq: 2 }} page={page} size={size} />);
    expect(screen.getByTestId("agent-cursor-arrow").style.transition).toBe("transform 400ms cubic-bezier(0.5, 0, 0.3, 1)");
    expect(screen.queryByTestId("agent-cursor-ripple")).not.toBeInTheDocument();
    rerender(<AgentCursor pointer={{ ...click, action: "press", x: 1110, y: 700, seq: 3 }} page={page} size={size} />);
    expect(screen.getByTestId("agent-cursor-arrow").style.transition).toBe("transform 80ms cubic-bezier(0.5, 0, 0.3, 1)");
  });

  it("keeps one arrow that glides, and restarts its fade with each action", () => {
    const { rerender } = render(<AgentCursor pointer={click} page={page} size={size} />);
    const arrow = screen.getByTestId("agent-cursor-arrow");
    const mark = arrow.querySelector("svg");
    rerender(<AgentCursor pointer={{ ...click, seq: 2 }} page={page} size={size} />);
    expect(screen.getByTestId("agent-cursor-arrow")).toBe(arrow);
    expect(arrow.querySelector("svg")).not.toBe(mark);
    expect(arrow.querySelector("svg")).toHaveClass("agent-arrow");
  });
});
