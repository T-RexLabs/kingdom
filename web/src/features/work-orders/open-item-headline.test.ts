import { describe, expect, it } from "vitest";
import { openItemHeadline } from "./open-item-headline";

describe("openItemHeadline", () => {
  it("takes the first line without its Markdown", () => {
    expect(openItemHeadline("**Record director approval**\n  - Proposed limits: lodging **USD 250**")).toBe("Record director approval");
    expect(openItemHeadline("\n\n- Confirm the `currency`.")).toBe("Confirm the currency.");
    expect(openItemHeadline("## Approve _the_ limits")).toBe("Approve the limits");
  });

  it("names an item whose text has nothing to show", () => {
    expect(openItemHeadline("  \n**  **")).toBe("Open Item");
  });
});
