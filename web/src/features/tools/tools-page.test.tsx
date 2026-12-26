import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ToolsPage } from "./tools-page";

const useAgentToolsMock = vi.fn();
vi.mock("@/api/hooks", () => ({ useAgentTools: () => useAgentToolsMock() }));
vi.mock("@/theme", async () => {
  const { themeContext } = await import("@/test/theme-context");
  return { ThemeArtwork: () => null, TitleWash: () => null, useTheme: () => themeContext({}) };
});

describe("tools page", () => {
  beforeEach(() => useAgentToolsMock.mockReset());

  it("lists PATH folders in order, groups adjacent system folders and shows reasons", () => {
    useAgentToolsMock.mockReturnValue({
      data: {
        home: "/Users/ada",
        folders: [
          { path: "/Users/ada/.nvm/versions/node/v22.14.0/bin", status: "available" },
          { path: "/Users/ada/.pyenv/shims", status: "left_out", reason: "Version manager shims aren't supported yet." },
          { path: "/usr/bin", status: "system" },
          { path: "/bin", status: "system" },
          { path: "/opt/homebrew/bin", status: "available" },
        ],
        extra_folders: ["/opt/toolchains/go"],
      },
    });
    render(<ToolsPage />);
    const rows = within(screen.getByRole("list", { name: "PATH folders" })).getAllByRole("listitem");
    expect(rows.map((row) => row.textContent)).toEqual([
      "~/.nvm/versions/node/v22.14.0/binAvailable",
      "~/.pyenv/shimsVersion manager shims aren't supported yet.Left Out",
      "/usr/bin · /binSystem",
      "/opt/homebrew/binAvailable",
    ]);
    expect(within(screen.getByRole("list", { name: "Extra folders" })).getByText("/opt/toolchains/go")).toBeInTheDocument();
  });

  it("keeps PATH order: system folders split by another folder stay apart, and only real home paths shorten", () => {
    useAgentToolsMock.mockReturnValue({
      data: {
        home: "/Users/ada",
        folders: [
          { path: "/usr/bin", status: "system" },
          { path: "/Users/adam/bin", status: "available" },
          { path: "/Users/ada", status: "left_out", reason: "It holds your home folder or the whole system." },
          { path: "/bin", status: "system" },
        ],
        extra_folders: [],
      },
    });
    render(<ToolsPage />);
    const rows = within(screen.getByRole("list", { name: "PATH folders" })).getAllByRole("listitem");
    expect(rows.map((row) => row.querySelector("p")?.textContent)).toEqual(["/usr/bin", "/Users/adam/bin", "~", "/bin"]);
    expect(screen.queryByRole("list", { name: "Extra folders" })).not.toBeInTheDocument();
  });

  it("says it is loading until the folders arrive", () => {
    useAgentToolsMock.mockReturnValue({});
    render(<ToolsPage />);
    expect(screen.getByText("Loading tool folders…")).toHaveAttribute("role", "status");
  });

  it("explains how to add folders when there are none", () => {
    useAgentToolsMock.mockReturnValue({ data: { folders: [], extra_folders: [] } });
    render(<ToolsPage />);
    expect(screen.getByRole("heading", { name: "No Tool Folders" })).toBeInTheDocument();
    expect(screen.queryByRole("list")).not.toBeInTheDocument();
  });

  it("offers a retry when the folders can't be loaded", async () => {
    const refetch = vi.fn();
    useAgentToolsMock.mockReturnValue({ error: new Error("offline"), refetch });
    render(<ToolsPage />);
    expect(screen.getByRole("alert")).toHaveTextContent("The tool folders could not be loaded.");
    await userEvent.click(screen.getByRole("button", { name: "Try Again" }));
    expect(refetch).toHaveBeenCalled();
  });
});
