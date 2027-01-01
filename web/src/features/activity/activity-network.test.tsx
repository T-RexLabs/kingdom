import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { NetworkHost } from "@/api/hooks-network";
import { ActivityNetworkList } from "./activity-network";
import { blockedHostsLabel } from "./activity-network-model";

const addMock = vi.fn();
vi.mock("@/api/hooks-network", () => ({
  useAddAllowedHost: () => ({ mutateAsync: addMock, isPending: false, error: null }),
}));

const host = (fields: Partial<NetworkHost>): NetworkHost => ({
  attempt_id: "attempt", call_id: "call", host: "registry.npmjs.org", port: 443, outcome: "reached", reason: "", allow_entry: "", requests: 1, ...fields,
});

describe("activity network", () => {
  it("counts the hosts Kingdom blocked", () => {
    expect(blockedHostsLabel([host({})])).toBeUndefined();
    expect(blockedHostsLabel([host({ outcome: "refused" })])).toBe("1 Host Blocked");
    expect(blockedHostsLabel([host({ outcome: "refused" }), host({ host: "b", outcome: "refused" })])).toBe("2 Hosts Blocked");
  });

  it("lists reached and blocked hosts with Kingdom's reason, and allows a blocked one", async () => {
    addMock.mockResolvedValue({});
    render(
      <ActivityNetworkList
        hosts={[
          host({ host: "api.tidesnear.me", outcome: "refused", reason: "it isn't in Allowed Hosts, and this run's Internet Access is Limited", allow_entry: "api.tidesnear.me" }),
          host({ requests: 12 }),
          host({ host: "localhost", port: 47991, outcome: "refused", reason: "it's Kingdom's own port" }),
        ]}
      />,
    );
    const rows = within(screen.getByRole("region", { name: "Network" })).getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("api.tidesnear.me:443Blocked");
    expect(rows[0]).toHaveTextContent("It isn't in Allowed Hosts, and this run's Internet Access is Limited.");
    expect(rows[1]).toHaveTextContent("registry.npmjs.org:443Reached12 requests");
    expect(within(rows[2]).queryByRole("button")).not.toBeInTheDocument();
    await userEvent.click(within(rows[0]).getByRole("button", { name: "Add to Allowed Hosts" }));
    expect(addMock).toHaveBeenCalledWith(expect.objectContaining({ value: "api.tidesnear.me" }));
    expect(await within(rows[0]).findByRole("status")).toHaveTextContent("Added to Allowed Hosts.");
  });
});
