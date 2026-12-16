import { act, renderHook, waitFor } from "@testing-library/react";
import { PropsWithChildren } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { operations } from "@/api/generated/operations";
import { operationPath } from "@/api/generated/operations";
import { MockProvider } from "@/api/mock/MockProvider";
import { subscribeRunEvents } from "@/api/runStream";
import { useAgentRun } from "@/features/chat/useAgentRun";
import type { AgentRun, CreateRunRequest, RunEvent } from "@/api/types";

const startAgentRun = vi.fn();

vi.mock("@/api/endpoints", () => ({
  api: {
    startAgentRun: (...args: unknown[]) => startAgentRun(...args),
    abortAgentRun: vi.fn(),
    streamAgentRunEvents: (runId: string, signal?: AbortSignal, lastEventId?: string) =>
      fetch(operationPath("streamAgentRunEvents", { runId }), {
        signal,
        headers: lastEventId ? { "Last-Event-ID": lastEventId } : {},
      }),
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

function sseResponse(events: RunEvent[]) {
  return new Response(
    events.map((event) => `id: ${event.seq}\ndata: ${JSON.stringify(event)}\n\n`).join(""),
    { status: 200, headers: { "Content-Type": "text/event-stream" } },
  );
}

describe("run streaming toggle", () => {
  beforeEach(() => {
    window.localStorage.clear();
    startAgentRun.mockResolvedValue(run);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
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

  it("reconnects once with Last-Event-ID and does not duplicate events", async () => {
    const first: RunEvent[] = [
      {
        run_id: run.id,
        seq: 0,
        at: new Date().toISOString(),
        type: "message.delta",
        data: { message_id: "m-1", delta: "你" },
      },
      {
        run_id: run.id,
        seq: 1,
        at: new Date().toISOString(),
        type: "message.delta",
        data: { message_id: "m-1", delta: "好" },
      },
    ];
    const second: RunEvent[] = [
      {
        run_id: run.id,
        seq: 2,
        at: new Date().toISOString(),
        type: "run.completed",
        data: { summary: "done" },
      },
    ];
    const fetcher = vi
      .fn()
      .mockResolvedValueOnce(sseResponse(first))
      .mockResolvedValueOnce(sseResponse(second));
    vi.stubGlobal("fetch", fetcher);
    const received: RunEvent[] = [];
    const errors: Error[] = [];
    let done = false;

    const stop = subscribeRunEvents({
      run,
      request,
      mock: false,
      onEvent: (event) => received.push(event),
      onDone: () => {
        done = true;
      },
      onError: (error) => errors.push(error),
    });
    await waitFor(() => expect(done).toBe(true));
    stop();

    expect(errors).toEqual([]);
    expect(received.map((event) => event.seq)).toEqual([0, 1, 2]);
    expect(fetcher).toHaveBeenCalledTimes(2);
    const firstInit = fetcher.mock.calls[0][1] as RequestInit;
    const secondInit = fetcher.mock.calls[1][1] as RequestInit;
    expect((firstInit.headers as Record<string, string>)["Last-Event-ID"]).toBeUndefined();
    expect((secondInit.headers as Record<string, string>)["Last-Event-ID"]).toBe("1");
  });

  it("does not reconnect after a terminal event", async () => {
    const fetcher = vi.fn(async () =>
      sseResponse([
        {
          run_id: run.id,
          seq: 0,
          at: new Date().toISOString(),
          type: "run.completed",
          data: { summary: "done" },
        },
      ]),
    );
    vi.stubGlobal("fetch", fetcher);
    let done = false;
    const stop = subscribeRunEvents({
      run,
      request,
      mock: false,
      onEvent: () => {},
      onDone: () => {
        done = true;
      },
    });
    await waitFor(() => expect(done).toBe(true));
    stop();
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it("does not retry a non-retryable 4xx response", async () => {
    const fetcher = vi.fn(async () => new Response(null, { status: 404 }));
    vi.stubGlobal("fetch", fetcher);
    const errors: Error[] = [];
    let done = false;
    const stop = subscribeRunEvents({
      run,
      request,
      mock: false,
      onEvent: () => {},
      onDone: () => {
        done = true;
      },
      onError: (error) => errors.push(error),
    });
    await waitFor(() => expect(errors).toHaveLength(1));
    stop();
    expect(done).toBe(false);
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(errors[0].message).toContain("404");
  });
});
