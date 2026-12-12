import { act, renderHook, waitFor } from "@testing-library/react";
import { PropsWithChildren } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { operations } from "@/api/generated/operations";
import { operationPath } from "@/api/generated/operations";
import { MockProvider } from "@/api/mock/MockProvider";
import { useAgentRun } from "@/features/chat/useAgentRun";
import type { AgentRun, CreateRunRequest } from "@/api/types";

const startAgentRun = vi.fn();

vi.mock("@/api/endpoints", () => ({
  api: {
    startAgentRun: (...args: unknown[]) => startAgentRun(...args),
    abortAgentRun: vi.fn(),
    streamAgentRunEvents: (runId: string, signal?: AbortSignal) =>
      fetch(operationPath("streamAgentRunEvents", { runId }), { signal }),
  },
}));

const request: CreateRunRequest = {
  mode: "chat",
  prompt: "real-sse-toggle",
};

const run: AgentRun = {
  id: "run-real",
  conversation_id: "conv-real",
  mode: "chat",
  status: "queued",
  prompt: request.prompt,
  created_at: new Date().toISOString(),
  tool_call_count: 0,
};

function wrapper({ children }: PropsWithChildren) {
  return <MockProvider>{children}</MockProvider>;
}

describe("run streaming toggle", () => {
  beforeEach(() => {
    window.localStorage.clear();
    startAgentRun.mockResolvedValue(run);
  });

  it("uses the real SSE subscription when startAgentRun is not mocked", async () => {
    window.localStorage.setItem(
      "kubesignal.mock-settings.v2",
      JSON.stringify({
        disabled: operations.map((operation) => operation.operationId),
        state: "normal",
      }),
    );
    const fetcher = vi.fn(
      async (_input: RequestInfo | URL, _signal?: AbortSignal) =>
      new Response(
        `data: ${JSON.stringify({
          run_id: run.id,
          seq: 0,
          at: new Date().toISOString(),
          type: "run.completed",
          data: { message: null, summary: "done" },
        })}\n\n`,
          { headers: { "Content-Type": "text/event-stream" } },
        ),
    );
    vi.stubGlobal("fetch", fetcher);
    const { result } = renderHook(() => useAgentRun(), { wrapper });
    await act(async () => {
      await result.current.start(request);
    });

    await waitFor(() => expect(result.current.phase).toBe("completed"));
    expect(fetcher.mock.calls.at(0)?.[0]).toBe(
      "/api/v1/runs/run-real/events",
    );
  });
});
