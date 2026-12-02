import { defaultTheme } from "@/theme/contract";

/**
 * A theme context for tests that mock "@/theme": the real default theme by day, with whatever a test needs on top.
 * Use it inside the mock's factory (`const { themeContext } = await import("@/test/theme-context")`), so the mock keeps
 * up with what pages read from the theme.
 */
export function themeContext<T extends object>(overrides?: T) {
  return { theme: defaultTheme, choice: "day" as const, time: "day" as const, chooseTime: () => {}, ...overrides };
}
