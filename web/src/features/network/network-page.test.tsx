import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { NetworkPage } from "./network-page";

let search: Record<string, unknown> = {};
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, search: linkSearch }: { children: React.ReactNode; to: string; search?: Record<string, string> }) => (
    <a href={`${to}?${new URLSearchParams(linkSearch).toString()}`}>{children}</a>
  ),
  useSearch: () => search,
}));
const hostsMock = vi.fn();
const addMock = vi.fn();
const removeMock = vi.fn();
vi.mock("@/api/hooks", () => ({
  useAllowedHosts: () => hostsMock(),
  useAddAllowedHost: () => ({ mutateAsync: addMock, isPending: false, error: null, reset: vi.fn() }),
  useRemoveAllowedHost: () => ({ mutateAsync: removeMock, isPending: false, error: null, variables: undefined, reset: vi.fn() }),
}));
vi.mock("@/theme", async () => {
  const { themeContext } = await import("@/test/theme-context");
  return { ThemeArtwork: () => null, TitleWash: () => null, useTheme: () => themeContext({}) };
});

const hosts = [
  { host: "docs.example.com", local: false, created_at: "2027-01-02T10:00:00Z" },
  { host: "localhost:3000", local: true, created_at: "2027-01-02T10:00:00Z" },
  { host: "wiki.internal", local: true, created_at: "2027-01-02T10:00:00Z" },
];

describe("network page", () => {
  beforeEach(() => {
    search = {};
    hostsMock.mockReset();
    addMock.mockReset().mockResolvedValue({});
    removeMock.mockReset().mockResolvedValue(undefined);
  });

  it("counts local and public hosts and tags each one", () => {
    hostsMock.mockReturnValue({ data: { hosts } });
    render(<NetworkPage />);
    expect(screen.getByText("2 local, 1 public")).toBeInTheDocument();
    const rows = within(screen.getByRole("list", { name: "Allowed hosts" })).getAllByRole("listitem");
    expect(rows.map((row) => within(row).getByText(/Local|Public/).textContent)).toEqual(["Public", "Local", "Local"]);
  });

  it("filters the list without changing the counts", async () => {
    hostsMock.mockReturnValue({ data: { hosts } });
    render(<NetworkPage />);
    await userEvent.type(screen.getByRole("searchbox", { name: "Filter hosts" }), "local");
    const rows = within(screen.getByRole("list", { name: "Allowed hosts" })).getAllByRole("listitem");
    expect(rows).toHaveLength(1);
    expect(rows[0]).toHaveTextContent("localhost:3000");
    expect(screen.getByText("2 local, 1 public")).toBeInTheDocument();
  });

  it("adds a host as written and clears the field", async () => {
    hostsMock.mockReturnValue({ data: { hosts: [] } });
    render(<NetworkPage />);
    const field = screen.getByRole("textbox", { name: "Host" });
    await userEvent.type(field, "localhost:5432");
    await userEvent.click(screen.getByRole("button", { name: "Add Host" }));
    expect(addMock).toHaveBeenCalledWith(expect.objectContaining({ value: "localhost:5432" }));
    expect(field).toHaveValue("");
  });

  it("removes a host", async () => {
    hostsMock.mockReturnValue({ data: { hosts } });
    render(<NetworkPage />);
    await userEvent.click(screen.getByRole("button", { name: "Remove wiki.internal" }));
    expect(removeMock).toHaveBeenCalledWith(expect.objectContaining({ value: "wiki.internal" }));
  });

  it("says what to add when the list is empty", () => {
    hostsMock.mockReturnValue({ data: { hosts: [] } });
    render(<NetworkPage />);
    expect(screen.getByText(/No hosts yet/)).toBeInTheDocument();
  });

  it("leads back to the work order that opened it, and only then", () => {
    hostsMock.mockReturnValue({ data: { hosts: [] } });
    const { unmount } = render(<NetworkPage />);
    expect(screen.queryByRole("link", { name: "Back to Work Order" })).not.toBeInTheDocument();
    unmount();
    search = { from_work_order: true, planning_session_id: "session-1", planning_draft_id: "draft-2" };
    render(<NetworkPage />);
    expect(screen.getByRole("link", { name: "Back to Work Order" })).toHaveAttribute("href", "/work-orders/new?planning_session_id=session-1&planning_draft_id=draft-2");
  });
});
