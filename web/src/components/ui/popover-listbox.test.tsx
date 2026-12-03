import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { PopoverListbox } from "./popover-listbox";

/** Holds animation frames back until the test runs them, so keys can land before the first one. */
function holdAnimationFrames() {
	const frames = new Map<number, FrameRequestCallback>();
	let nextID = 0;
	vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) => {
		frames.set(++nextID, callback);
		return nextID;
	});
	vi.spyOn(window, "cancelAnimationFrame").mockImplementation((id) => {
		frames.delete(id);
	});
	return () => act(() => {
		const due = [...frames.values()];
		frames.clear();
		for (const callback of due) callback(performance.now());
	});
}

afterEach(() => vi.restoreAllMocks());

describe("popover listbox", () => {
	it("closes an open choice when its owner becomes locked", async () => {
		const user = userEvent.setup();
		const onSelect = vi.fn();
		const control = (disabled: boolean) => <PopoverListbox triggerId="locked-choice" triggerRole="button" triggerContent="Choose a font" triggerDisabled={disabled} items={[{ id: "sans", label: "Sans" }]} selectedId="sans" onSelect={onSelect} />;
		const view = render(control(false));
		await user.click(screen.getByRole("button", { name: "Choose a font" }));
		expect(screen.getByRole("option", { name: "Sans" })).toBeInTheDocument();
		view.rerender(control(true));
		await waitFor(() => expect(screen.queryByRole("option", { name: "Sans" })).not.toBeInTheDocument());
		view.rerender(control(false));
		expect(screen.queryByRole("option", { name: "Sans" })).not.toBeInTheDocument();
		expect(onSelect).not.toHaveBeenCalled();
	});
	it("keeps a stable trigger label while still rendering the current value", () => {
		render(
			<PopoverListbox
				triggerId="step-selector"
				triggerRole="button"
				triggerAriaLabel="Current step"
				triggerContent={<span>Plan Drafting</span>}
				items={[{ id: "plan_drafting", label: "Plan Drafting" }]}
				selectedId="plan_drafting"
				onSelect={() => {}}
			/>,
		);

		const button = screen.getByRole("button", { name: "Current step" });
		expect(button).toHaveTextContent("Plan Drafting");
	});

	it("keeps the shared bottom-start and reference-width defaults", async () => {
		const user = userEvent.setup();
		render(
			<PopoverListbox
				triggerId="step-selector"
				triggerRole="button"
				triggerContent="Plan Drafting"
				items={[{ id: "plan_drafting", label: "Plan Drafting" }]}
				selectedId="plan_drafting"
				onSelect={() => {}}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Plan Drafting" }));
		const panel = screen.getAllByRole("listbox")[0];

		expect(panel).toHaveAttribute("data-popover-placement", "bottom-start");
		await waitFor(() => expect(panel).toHaveStyle({ minWidth: "160px" }));
		expect(panel?.style.maxWidth).toBe("");
	});

	it("navigates plain-button options deterministically", async () => {
		const user = userEvent.setup();
		const onSelect = vi.fn();
		render(
			<PopoverListbox
				triggerId="step-selector"
				triggerRole="button"
				triggerContent="Select a step"
				items={[
					{ id: "unavailable", label: "Unavailable", disabled: true, group: "Unavailable" },
					{ id: "plan", label: "Plan", group: "Available" },
					{ id: "build", label: "Build", group: "Available" },
				]}
				selectedId={null}
				onSelect={onSelect}
				groupBy
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Select a step" }));
		await waitFor(() => expect(screen.getByRole("option", { name: "Plan" })).toHaveFocus());
		await user.keyboard("{Home}{ArrowDown}{ArrowDown}{Enter}");

		expect(onSelect).toHaveBeenCalledOnce();
		expect(onSelect).toHaveBeenCalledWith("plan");
	});

	it("navigates an open plain-button listbox from its trigger", async () => {
		const user = userEvent.setup();
		const onSelect = vi.fn();
		render(
			<PopoverListbox
				triggerId="step-selector"
				triggerRole="button"
				triggerContent="Select a step"
				items={[
					{ id: "plan", label: "Plan" },
					{ id: "build", label: "Build" },
				]}
				selectedId={null}
				onSelect={onSelect}
			/>,
		);

		const trigger = screen.getByRole("button", { name: "Select a step" });
		await user.click(trigger);
		await waitFor(() => expect(screen.getByRole("option", { name: "Plan" })).toHaveFocus());
		trigger.focus();
		expect(trigger).toHaveFocus();
		await user.keyboard("{End}{Enter}");

		expect(onSelect).toHaveBeenCalledOnce();
		expect(onSelect).toHaveBeenCalledWith("build");
	});

	it.each([
		{ keys: "", focused: "Plan" },
		{ keys: "{End}", focused: "Review" },
		{ keys: "{ArrowDown}", focused: "Build" },
		{ keys: "r", focused: "Review" },
	])("focuses $focused when \"$keys\" is pressed before the opened list takes focus", async ({ keys, focused }) => {
		const runFrames = holdAnimationFrames();
		const user = userEvent.setup();
		const onSelect = vi.fn();
		render(
			<PopoverListbox
				triggerId="step-selector"
				triggerRole="button"
				triggerContent="Select a step"
				items={[
					{ id: "intake", label: "Intake" },
					{ id: "plan", label: "Plan" },
					{ id: "build", label: "Build" },
					{ id: "review", label: "Review" },
				]}
				selectedId="plan"
				onSelect={onSelect}
			/>,
		);

		const trigger = screen.getByRole("button", { name: "Select a step" });
		await user.click(trigger);
		expect(trigger).toHaveFocus();
		if (keys) await user.keyboard(keys);
		runFrames();
		expect(screen.getByRole("option", { name: focused })).toHaveFocus();
		await user.keyboard("{Enter}");

		expect(onSelect).toHaveBeenCalledExactlyOnceWith(focused.toLowerCase());
	});

	it("moves focus to the enabled option matching a typed letter", async () => {
		const user = userEvent.setup();
		const onSelect = vi.fn();
		render(
			<PopoverListbox
				triggerId="step-selector"
				triggerRole="button"
				triggerContent="Select a step"
				items={[
					{ id: "plan", label: "Plan" },
					{ id: "brief", label: "Brief", disabled: true },
					{ id: "build", label: "Build" },
				]}
				selectedId="plan"
				onSelect={onSelect}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Select a step" }));
		await waitFor(() => expect(screen.getByRole("option", { name: "Plan" })).toHaveFocus());
		await user.keyboard("b");
		expect(screen.getByRole("option", { name: "Build" })).toHaveFocus();
		await user.keyboard("{Enter}");

		expect(onSelect).toHaveBeenCalledExactlyOnceWith("build");
	});

	it("starts combobox arrow navigation after its selected option", async () => {
		const user = userEvent.setup();
		const onSelect = vi.fn();
		render(
			<PopoverListbox
				triggerId="step-selector"
				triggerRole="combobox"
				triggerAriaLabel="Step"
				triggerContent="Plan"
				items={[
					{ id: "plan", label: "Plan" },
					{ id: "build", label: "Build" },
				]}
				selectedId="plan"
				onSelect={onSelect}
			/>,
		);

		const trigger = screen.getByRole("combobox", { name: "Step" });
		await user.click(trigger);
		await waitFor(() => expect(screen.getAllByRole("listbox")[0]).toHaveFocus());
		await user.keyboard("{ArrowDown}{Enter}");

		expect(onSelect).toHaveBeenCalledOnce();
		expect(onSelect).toHaveBeenCalledWith("build");
	});
});
