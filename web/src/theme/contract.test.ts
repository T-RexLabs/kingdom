import { afterEach, describe, expect, it, vi } from "vitest";

// Kingdom's Content-Security-Policy has no 'unsafe-eval', so the browser
// refuses any code built from a string. The theme validator must be compiled
// ahead of time, never in the page.
describe("theme contract", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.resetModules();
  });

  it("validates manifests without compiling code at runtime", async () => {
    function refuse(): never {
      throw new EvalError("Refused to evaluate a string as JavaScript.");
    }
    vi.stubGlobal("Function", refuse);
    vi.stubGlobal("eval", refuse);
    vi.resetModules();

    const { builtInThemes, resolvedManifest } = await import("./contract");

    expect(resolvedManifest(structuredClone(builtInThemes[0])).id).toBe(builtInThemes[0].id);
    expect(() => resolvedManifest({ ...builtInThemes[0], name: "" })).toThrow("not a complete supported presentation");
  });

  it("counts text length in characters, as the server does", async () => {
    const { builtInThemes, resolvedManifest } = await import("./contract");
    const emoji = "\u{1F451}";

    expect(resolvedManifest({ ...builtInThemes[0], name: emoji.repeat(80) }).name).toBe(emoji.repeat(80));
    expect(() => resolvedManifest({ ...builtInThemes[0], name: emoji.repeat(81) })).toThrow("not a complete supported presentation");
  });
});
