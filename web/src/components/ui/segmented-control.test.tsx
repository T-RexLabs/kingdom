import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { SegmentedControl } from "./segmented-control";

const options = [
  { value: "full", label: "Full" },
  { value: "limited", label: "Limited" },
  { value: "off", label: "Off" },
] as const;

describe("SegmentedControl", () => {
  it("is a radio group whose arrow keys move and pick the choice", async () => {
    const onChange = vi.fn();
    render(<SegmentedControl label="Internet Access" value="full" options={options} onChange={onChange} />);
    const group = screen.getByRole("radiogroup", { name: "Internet Access" });
    expect(group).toBeInTheDocument();
    const full = screen.getByRole("radio", { name: "Full" });
    expect(full).toHaveAttribute("aria-checked", "true");
    expect(full).toHaveAttribute("tabindex", "0");
    expect(screen.getByRole("radio", { name: "Limited" })).toHaveAttribute("tabindex", "-1");
    full.focus();
    await userEvent.keyboard("{ArrowRight}");
    expect(onChange).toHaveBeenLastCalledWith("limited");
    expect(screen.getByRole("radio", { name: "Limited" })).toHaveFocus();
    await userEvent.keyboard("{ArrowLeft}{ArrowLeft}");
    expect(onChange).toHaveBeenLastCalledWith("off");
    await userEvent.click(screen.getByRole("radio", { name: "Limited" }));
    expect(onChange).toHaveBeenLastCalledWith("limited");
    await userEvent.keyboard("{End}");
    expect(onChange).toHaveBeenLastCalledWith("off");
    await userEvent.keyboard("{Home}");
    expect(onChange).toHaveBeenLastCalledWith("full");
  });

  it("is reachable by Tab even when no option is chosen", () => {
    render(<SegmentedControl label="Internet Access" value={"other" as "full"} options={options} onChange={vi.fn()} />);
    expect(screen.getByRole("radio", { name: "Full" })).toHaveAttribute("tabindex", "0");
  });

  it("does nothing while disabled", async () => {
    const onChange = vi.fn();
    render(<SegmentedControl label="Internet Access" value="full" options={options} onChange={onChange} disabled />);
    await userEvent.click(screen.getByRole("radio", { name: "Off" }));
    expect(onChange).not.toHaveBeenCalled();
  });
});
