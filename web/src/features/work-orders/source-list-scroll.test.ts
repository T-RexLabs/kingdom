import { describe, expect, it } from "vitest";
import { revealInSourceList, SOURCE_LIST_ATTRIBUTE } from "./source-list-scroll";

function layout(row: { top: number; height: number }, scrollTop = 0) {
  const list = document.createElement("div");
  list.setAttribute(SOURCE_LIST_ATTRIBUTE, "");
  Object.defineProperty(list, "clientHeight", { value: 176 });
  list.scrollTop = scrollTop;
  const element = document.createElement("section");
  Object.defineProperty(element, "offsetTop", { value: row.top });
  Object.defineProperty(element, "offsetHeight", { value: row.height });
  list.append(element);
  return { list, element };
}

describe("revealInSourceList", () => {
  it("scrolls just far enough to show a row below the visible part of the list", () => {
    const { list, element } = layout({ top: 148, height: 37 });
    revealInSourceList(element);
    expect(list.scrollTop).toBe(9);
  });

  it("shows the top of a row taller than the list", () => {
    const { list, element } = layout({ top: 148, height: 300 });
    revealInSourceList(element);
    expect(list.scrollTop).toBe(148);
  });

  it("scrolls back up to a row above the visible part, and leaves a visible row alone", () => {
    const above = layout({ top: 0, height: 37 }, 40);
    revealInSourceList(above.element);
    expect(above.list.scrollTop).toBe(0);
    const visible = layout({ top: 37, height: 37 }, 10);
    revealInSourceList(visible.element);
    expect(visible.list.scrollTop).toBe(10);
  });
});
