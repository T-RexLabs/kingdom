import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { ActivitySources } from "./activity-sources";

describe("ActivitySources", () => {
  it("shows the pages opened as links and the searches, leaving out an empty group", () => {
    render(<ActivitySources sources={{ pages: [{ id: "p", url: "https://sqlite.org/wal.html", label: "sqlite.org/wal.html" }], searches: [{ id: "s", query: "sqlite wal mode" }] }} />);
    expect(screen.getByRole("link", { name: "sqlite.org/wal.html" })).toHaveAttribute("href", "https://sqlite.org/wal.html");
    expect(screen.getByText("Pages Opened")).toBeVisible();
    expect(screen.getByText("Searches")).toBeVisible();
    expect(screen.getByText("sqlite wal mode")).toBeVisible();
  });

  it("shows nothing without sources, and a group only when it has some", () => {
    const { container, rerender } = render(<ActivitySources sources={{ pages: [], searches: [] }} />);
    expect(container).toBeEmptyDOMElement();
    rerender(<ActivitySources sources={{ pages: [], searches: [{ id: "s", query: "q" }] }} />);
    expect(screen.queryByText("Pages Opened")).not.toBeInTheDocument();
  });

  it("folds five or more behind a disclosure", async () => {
    const searches = ["a", "b", "c", "d", "e"].map((query) => ({ id: query, query }));
    render(<ActivitySources sources={{ pages: [], searches }} />);
    const toggle = screen.getByRole("button", { name: /Sources/ });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("a")).not.toBeInTheDocument();
    await userEvent.setup().click(toggle);
    expect(screen.getByText("e")).toBeVisible();
  });
});
