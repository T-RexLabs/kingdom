import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { apiFetch } from "@/api/client";
import { appendPreviewOutput, PREVIEW_OUTPUT_LINES, useRunPreviewAction } from "./hooks-preview";
import { runQueryKeys } from "./hooks-runs";
import type { RunPreview } from "./hooks-types";

vi.mock("@/api/client", async (original) => ({ ...(await original()), apiFetch: vi.fn() }));

const RUN = "run_1";
const live: RunPreview = { declared: true, state: "starting", output: ["Installing: npm ci", "added 14 packages"], url: "http://localhost:62269/" };
const answer: RunPreview = { declared: true, state: "installing", output: [], url: "http://localhost:62269/" };

function setup() {
  const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
  client.setQueryData(runQueryKeys.preview(RUN), live);
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  return { client, wrapper };
}

describe("useRunPreviewAction", () => {
  beforeEach(() => vi.mocked(apiFetch).mockReset());

  it("leaves the preview to the open event stream, whose news may be newer than the answer", async () => {
    const { client, wrapper } = setup();
    vi.mocked(apiFetch).mockResolvedValueOnce(answer);
    const { result } = renderHook(() => useRunPreviewAction(RUN, true), { wrapper });
    await act(() => result.current.mutateAsync("start"));
    expect(client.getQueryData(runQueryKeys.preview(RUN))).toEqual(live);
    expect(vi.mocked(apiFetch).mock.calls[0][0]).toBe(`/runs/${RUN}/preview/start`);
  });

  it("keeps the answer when no stream follows the preview", async () => {
    const { client, wrapper } = setup();
    vi.mocked(apiFetch).mockResolvedValueOnce(answer);
    const { result } = renderHook(() => useRunPreviewAction(RUN, false), { wrapper });
    await act(() => result.current.mutateAsync("restart"));
    expect(client.getQueryData(runQueryKeys.preview(RUN))).toEqual(answer);
  });
});

describe("appendPreviewOutput", () => {
  it("keeps only the newest lines", () => {
    const { client } = setup();
    appendPreviewOutput(client, RUN, Array.from({ length: PREVIEW_OUTPUT_LINES }, (_, index) => `line ${index}`));
    const output = client.getQueryData<RunPreview>(runQueryKeys.preview(RUN))?.output ?? [];
    expect(output).toHaveLength(PREVIEW_OUTPUT_LINES);
    expect(output.at(-1)).toBe(`line ${PREVIEW_OUTPUT_LINES - 1}`);
  });
});
