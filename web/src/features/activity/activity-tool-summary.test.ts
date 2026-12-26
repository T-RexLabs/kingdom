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
  it("shows the glob pattern without repeating its workspace path or failure status", () => {
    expect(activityToolSummary(tool({ toolName: "glob", label: "glob failed for **/* in /private/workspace", input: '{"pattern":"**/*","path":"/private/workspace"}' }))).toBe("Find Files **/*");
  });
  it.each(["webfetch", "websearch", "glob", "grep", "showcase_publish"])("preserves the real target or query in %s activity", (toolName) => {
    expect(activityToolSummary(tool({ toolName, label: "Searching the exact target" }))).toBe("Searching the exact target");
  });
  it("shows a filename without exposing a full path in the default summary", () => {
    expect(
      activityToolSummary(
        tool({
          toolName: "read",
          inputContent: {
            availability: "available",
            preview: JSON.stringify({
              filePath: "/private/project/src/plan.ts",
            }),
          },
        }),
      ),
    ).toBe("Read plan.ts");
  });
  it("does not use a raw command or a multiline provider title as the action", () => {
    expect(
      activityToolSummary(
        tool({
          toolName: "bash",
          toolTitle: "python3 - <<'PY'\nprint('long output')",
          inputContent: {
            availability: "available",
            preview: '{"command":"python3 script.py"}',
          },
        }),
      ),
    ).toBe("Run Command");
  });
  it("uses a concise provider-supplied command title", () => {
    expect(activityToolSummary(tool({ toolName: "bash", toolTitle: "Verify the package tests" }))).toBe("Verify the package tests");
  });
  it("keeps unnamed tools and incomplete inputs honest without inventing a filename", () => {
    expect(
      activityToolSummary(
        tool({
          toolName: "read",
          inputContent: {
            availability: "available",
            preview: '{"filePath":"/partial',
          },
        }),
      ),
    ).toBe("Read");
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
