import { renderHook } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { FOCUS_PREVIEW_EVENT, useKeyboardShortcuts } from "./use-keyboard-shortcuts";

const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => navigate }));

describe("useKeyboardShortcuts", () => {
  afterEach(() => navigate.mockReset());

  it("asks the page's Preview for focus on p, but still goes to Planning on g p", async () => {
    const user = userEvent.setup();
    const focusRequests = vi.fn();
    window.addEventListener(FOCUS_PREVIEW_EVENT, focusRequests);
    renderHook(() => useKeyboardShortcuts());

    await user.keyboard("p");
    expect(focusRequests).toHaveBeenCalledTimes(1);
    await user.keyboard("gp");
    expect(navigate).toHaveBeenCalledWith({ to: "/work-orders/planning" });
    expect(focusRequests).toHaveBeenCalledTimes(1);
    window.removeEventListener(FOCUS_PREVIEW_EVENT, focusRequests);
  });
});
