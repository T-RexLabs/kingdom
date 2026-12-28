import { describe, expect, it } from "vitest";
import { previewPath, readBridgeReport } from "./use-preview-bridge";

const ORIGIN = "http://localhost:62269";

function frameWith(contentWindow: object) {
  return { contentWindow } as unknown as HTMLIFrameElement;
}

describe("readBridgeReport", () => {
  const source = {};
  const frame = frameWith(source);
  const message = (data: unknown, origin = ORIGIN, from: object = source) =>
    ({ data, origin, source: from }) as unknown as MessageEvent;

  it("reads what the bridge in the frame reports", () => {
    expect(readBridgeReport(message({ source: "kingdom-preview", path: "/about?x=1#y", canGoBack: true, canGoForward: false }), frame, ORIGIN)).toEqual({
      path: "/about?x=1#y",
      canGoBack: true,
      canGoForward: false,
    });
  });

  it("ignores other origins, other windows and other messages", () => {
    const report = { source: "kingdom-preview", path: "/", canGoBack: true, canGoForward: true };
    expect(readBridgeReport(message(report, "http://localhost:1"), frame, ORIGIN)).toBeNull();
    expect(readBridgeReport(message(report, ORIGIN, {}), frame, ORIGIN)).toBeNull();
    expect(readBridgeReport(message({ ...report, source: "vite" }), frame, ORIGIN)).toBeNull();
    expect(readBridgeReport(message({ ...report, path: "https://elsewhere.example/" }), frame, ORIGIN)).toBeNull();
    expect(readBridgeReport(message(report), null, ORIGIN)).toBeNull();
  });

  it("takes only true as able to go back or forward, and bounds the path", () => {
    const report = readBridgeReport(message({ source: "kingdom-preview", path: "/" + "a".repeat(5000), canGoBack: "yes" }), frame, ORIGIN);
    expect(report?.canGoBack).toBe(false);
    expect(report?.path.length).toBe(2048);
  });
});

describe("previewPath", () => {
  it("opens paths and addresses on the preview", () => {
    expect(previewPath("", ORIGIN)).toBe("/");
    expect(previewPath("/about", ORIGIN)).toBe("/about");
    expect(previewPath("about?tab=2", ORIGIN)).toBe("/about?tab=2");
    expect(previewPath(`${ORIGIN}/contact#form`, ORIGIN)).toBe("/contact#form");
  });

  it("refuses anything on another origin", () => {
    expect(previewPath("//evil.example/x", ORIGIN)).toBeNull();
    expect(previewPath("https://evil.example/", ORIGIN)).toBeNull();
    expect(previewPath("http://127.0.0.1:47910/runs", ORIGIN)).toBeNull();
    expect(previewPath("javascript:alert(1)", ORIGIN)).toBeNull();
  });
});
