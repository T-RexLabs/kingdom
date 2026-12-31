import { describe, expect, it } from "vitest";
import type { ActivityItem } from "./activity-view";
import { activityToolBadge, activityToolSummary } from "./activity-tool-summary";

const tool = (overrides: Partial<ActivityItem>): ActivityItem => ({
  id: "p",
  eventId: "e",
  sequence: 1,
  kind: "tool",
  label: "Provider Tool",
  ...overrides,
});
describe("quiet tool summaries", () => {
  it.each([
    ["glob", "**/* in web", "Find Files **/* in web"],
    ["grep", "TODO in internal", "Search TODO in internal"],
    ["patch", "web/app.ts and 2 more", "Apply Changes web/app.ts and 2 more"],
    ["showcase_publish", "Signup Mockup", "Publish Signup Mockup"],
    ["page_open", "/settings?tab=2", "Open /settings?tab=2"],
    ["page_type", "ada@example.com", "Type ada@example.com"],
    ["page_press", "Escape", "Press Escape"],
    ["page_resize", "390×844", "Resize Page to 390×844"],
    ["run_open", "/about", "Open Run Page /about"],
  ])("names the work and the target Kingdom read in %s activity, never the failure", (toolName, toolTitle, summary) => {
    expect(activityToolSummary(tool({ toolName, toolStatus: "error", label: `${toolName} failed for ${toolTitle}`, toolTitle }))).toBe(summary);
    expect(activityToolSummary(tool({ toolName }))).not.toContain("failed");
  });
  it("names a file by its base name, from the target Kingdom read from the whole input", () => {
    // A finished call's input preview may be cut short; its target never is.
    const preview = '{"content":"' + "x".repeat(40);
    expect(activityToolSummary(tool({ toolName: "write", toolTitle: "/private/project/src/plan.ts", inputContent: { availability: "available", preview } }))).toBe("Write plan.ts");
    expect(activityToolSummary(tool({ toolName: "read", toolTitle: "src/plan.ts" }))).toBe("Read plan.ts");
  });
  it("shows a whole short command, and the action for one Kingdom cut short", () => {
    expect(activityToolSummary(tool({ toolName: "shell", toolTitle: "go test ./..." }))).toBe("go test ./...");
    expect(activityToolSummary(tool({ toolName: "shell", toolTitle: "python3 - <<'PY'…" }))).toBe("Run Command");
    expect(activityToolSummary(tool({ toolName: "shell" }))).toBe("Run Command");
  });
  it("names what a screenshot covers", () => {
    expect(activityToolSummary(tool({ toolName: "page_screenshot" }))).toBe("Take Screenshot");
    expect(activityToolSummary(tool({ toolName: "page_screenshot", toolTitle: "of the full page" }))).toBe("Take Full-Page Screenshot");
    expect(activityToolSummary(tool({ toolName: "page_screenshot", toolTitle: "of an element" }))).toBe("Take Element Screenshot");
  });
  it("names page calls without a target by their action alone", () => {
    expect(activityToolSummary(tool({ toolName: "page_click" }))).toBe("Click on Page");
    expect(activityToolSummary(tool({ toolName: "page_snapshot" }))).toBe("Read Page");
    expect(activityToolSummary(tool({ toolName: "page_console" }))).toBe("Read Console");
  });
  it("keeps calls without a target honest without inventing a filename", () => {
    expect(activityToolSummary(tool({ toolName: "read" }))).toBe("Read");
    expect(activityToolSummary(tool({ label: "Tool Call" }))).toBe("Tool Call");
  });
  it("counts completed tasks from a complete task snapshot and stays honest about partial ones", () => {
    const todos = '{"todos":[{"content":"a","status":"completed"},{"content":"b","status":"pending"}]}';
    expect(activityToolSummary(tool({ toolName: "todowrite", inputContent: { availability: "available", preview: todos } }))).toBe("Update Tasks · 1 of 2");
    expect(activityToolSummary(tool({ toolName: "todoread", outputContent: { availability: "available", preview: '[{"content":"a","status":"completed"}]' } }))).toBe("Read Tasks · 1 of 1");
    expect(activityToolSummary(tool({ toolName: "todowrite", inputContent: { availability: "available", preview: '{"todos":[{"con' } }))).toBe("Update Tasks");
  });
});

describe("tool badges", () => {
  it.each([
    ["running", false, { label: "Running", tone: "active" }],
    ["running", true, { label: "Interrupted", tone: "muted" }],
    ["pending", false, undefined],
    ["pending", true, { label: "Interrupted", tone: "muted" }],
    ["failed", false, { label: "Failed", tone: "failed" }],
    ["error", true, { label: "Error", tone: "failed" }],
    ["cancelled", true, { label: "Cancelled", tone: "failed" }],
    ["completed", true, undefined],
    [undefined, true, undefined],
  ] as const)("shows %s with hasEnded=%s as %o", (status, hasEnded, badge) => {
    expect(activityToolBadge(status, hasEnded)).toEqual(badge);
  });
});
