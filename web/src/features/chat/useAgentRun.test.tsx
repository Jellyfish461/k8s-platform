import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { CreateRunRequest, RunEvent } from "@/api/types";
import { useAgentRun } from "@/features/chat/useAgentRun";

const startRun = vi.fn();
const abortRun = vi.fn();
const cancel = vi.fn();
let emit: ((event: RunEvent) => void) | null = null;
let finish: (() => void) | null = null;

vi.mock("@/api/endpoints", () => ({
  api: {
    startAgentRun: (...args: unknown[]) => startRun(...args),
    abortAgentRun: (...args: unknown[]) => abortRun(...args),
  },
}));

vi.mock("@/api/mock/MockProvider", () => ({
  useMockSettings: () => ({ isMocked: () => true }),
}));

vi.mock("@/api/runStream", () => ({
  subscribeRunEvents: (options: {
    onEvent: (event: RunEvent) => void;
    onDone?: () => void;
  }) => {
    emit = options.onEvent;
    finish = options.onDone ?? null;
    return cancel;
  },
}));

const request: CreateRunRequest = {
  mode: "chat",
  prompt: "解释 checkout-api 重启",
  incident_id: "inc-20260418-0042",
};

function event<T extends RunEvent["type"]>(
  type: T,
  data: Extract<RunEvent, { type: T }>["data"],
): Extract<RunEvent, { type: T }> {
  return {
    run_id: "run-test",
    seq: 1,
    at: new Date().toISOString(),
    type,
    data,
  } as Extract<RunEvent, { type: T }>;
}

describe("useAgentRun", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    emit = null;
    finish = null;
    startRun.mockResolvedValue({
      id: "run-test",
      conversation_id: "conv-test",
      mode: "chat",
      status: "queued",
      prompt: request.prompt,
      created_at: new Date().toISOString(),
      tool_call_count: 0,
    });
  });

  it("merges streaming text and tool lifecycle events", async () => {
    const { result } = renderHook(() => useAgentRun());

    await act(async () => {
      await result.current.start(request);
    });

    expect(startRun).toHaveBeenCalledWith(request);
    expect(result.current.phase).toBe("running");

    act(() => {
      emit?.(
        event("message.delta", {
          message_id: "msg-test",
          delta: "先看信号。",
        }),
      );
      emit?.(
        event("tool.started", {
          tool_call_id: "tc-1",
          tool: "query_logs",
          params: { namespace: "business" },
          status: "running",
          risk: "read",
        }),
      );
      emit?.(
        event("tool.finished", {
          tool_call_id: "tc-1",
          tool: "query_logs",
          params: { namespace: "business" },
          status: "executed",
          summary: "命中 4 行 panic 日志",
          requires_approval: false,
        }),
      );
    });

    expect(result.current.text).toBe("先看信号。");
    expect(result.current.tools).toHaveLength(1);
    expect(result.current.tools[0]).toMatchObject({
      id: "tc-1",
      tool: "query_logs",
      status: "executed",
      summary: "命中 4 行 panic 日志",
    });
  });

  it("keeps waiting-approval tool cards and completes the run", async () => {
    const completed = vi.fn();
    const diagnosis = vi.fn();
    const { result } = renderHook(() =>
      useAgentRun({ onCompleted: completed, onDiagnosis: diagnosis }),
    );

    await act(async () => {
      await result.current.start(request);
    });

    act(() => {
      emit?.(
        event("tool.started", {
          tool_call_id: "tc-write",
          tool: "rollback_workload",
          params: { namespace: "business", revision: 41 },
          status: "waiting_approval",
          risk: "high_risk",
          requires_approval: true,
        }),
      );
      emit?.(
        event("tool.finished", {
          tool_call_id: "tc-write",
          tool: "rollback_workload",
          params: { namespace: "business", revision: 41 },
          status: "waiting_approval",
          summary: "已创建待审批操作",
          operation_id: "op-test",
          requires_approval: true,
        }),
      );
      emit?.(
        event("run.completed", {
          message: {
            id: "msg-final",
            conversation_id: "conv-test",
            role: "assistant",
            content: "已发起回滚，等待审批。",
            status: "complete",
            created_at: new Date().toISOString(),
          },
          summary: "已创建待审批操作",
        }),
      );
    });

    expect(result.current.phase).toBe("completed");
    expect(result.current.tools[0]).toMatchObject({
      status: "waiting_approval",
      operationId: "op-test",
    });
    expect(result.current.text).toBe("已发起回滚，等待审批。");
    await waitFor(() => expect(completed).toHaveBeenCalled());
  });

  it("aborts the active run and stops the event subscription", async () => {
    const { result } = renderHook(() => useAgentRun());

    await act(async () => {
      await result.current.start(request);
    });
    await act(async () => {
      await result.current.abort();
    });

    expect(cancel).toHaveBeenCalled();
    expect(abortRun).toHaveBeenCalledWith("run-test");
    expect(result.current.phase).toBe("aborted");
    act(() => {
      finish?.();
    });
    expect(result.current.phase).toBe("aborted");
  });
});
