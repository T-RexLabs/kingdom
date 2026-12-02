import { render } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { useTypedWord } from "./use-typed-word";

function Page({ onTyped }: { onTyped: () => void }) {
  useTypedWord("ahoy", onTyped);
  return <><button type="button">Somewhere</button><input aria-label="Field" /><div role="dialog"><button type="button">In a Dialog</button></div></>;
}

it("hears the word typed on the page, in any case", async () => {
  const onTyped = vi.fn();
  render(<Page onTyped={onTyped} />);
  await userEvent.keyboard("ahoy");
  expect(onTyped).toHaveBeenCalledTimes(1);
  await userEvent.keyboard("{Shift>}AHOY{/Shift}");
  expect(onTyped).toHaveBeenCalledTimes(2);
  await userEvent.keyboard("xxahoy");
  expect(onTyped).toHaveBeenCalledTimes(3);
});

it("doesn't hear it written in a field, typed in a dialog, broken up, or with a modifier", async () => {
  const onTyped = vi.fn();
  const { getByLabelText, getByRole } = render(<Page onTyped={onTyped} />);
  await userEvent.type(getByLabelText("Field"), "ahoy");
  getByRole("button", { name: "In a Dialog" }).focus();
  await userEvent.keyboard("ahoy");
  getByRole("button", { name: "Somewhere" }).focus();
  await userEvent.keyboard("ah{ArrowLeft}oy");
  await userEvent.keyboard("{Control>}a{/Control}hoy");
  expect(onTyped).not.toHaveBeenCalled();
});
