import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { RunBrowser } from "@/api/hooks-types";
import { AgentBrowserNotice } from "./agent-browser-notice";

const browser = vi.hoisted(() => ({ current: undefined as RunBrowser | undefined }));
vi.mock("@/api/hooks-browser", () => ({ useRunBrowser: () => ({ data: browser.current }) }));

describe("AgentBrowserNotice", () => {
  it("says nothing while the browser is installed or installing", () => {
    browser.current = { install: "ready", pages: [] };
    const { container } = render(<AgentBrowserNotice runId="run-1" />);
    expect(container.textContent).toBe("");
  });

  it("gives the command that installs missing libraries, to copy", () => {
    browser.current = { install: "failed", pages: [], problem: "the browser could not be installed: missing libnss3.so", fix: "sudo apt-get install -y libnss3" };
    render(<AgentBrowserNotice runId="run-1" />);
    expect(screen.getByText("Agents Can't Open Pages")).toBeTruthy();
    expect(screen.getByText("sudo apt-get install -y libnss3")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Copy the install command" })).toBeTruthy();
  });

  it("explains a failure it has no command for", () => {
    browser.current = { install: "failed", pages: [], problem: "the browser could not be installed: the browser could not be downloaded; check the network connection and try again" };
    render(<AgentBrowserNotice runId="run-1" />);
    expect(screen.getByRole("status").textContent).toContain("The browser could not be installed: the browser could not be downloaded; check the network connection and try again. The next page call tries again.");
  });
});
