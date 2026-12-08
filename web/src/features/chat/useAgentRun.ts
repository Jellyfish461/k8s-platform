import { useCallback, useEffect, useRef, useState } from "react";

import { api } from "@/api/endpoints";
import { useMockSettings } from "@/api/mock/MockProvider";
import { subscribeRunEvents } from "@/api/runStream";
import type {
  AgentRun,
  CreateRunRequest,
  Diagnosis,
  Message,
  RunEvent,
} from "@/api/types";
import type { ToolCardData } from "@/components/ToolCallCard";

export type RunPhase =
  | "idle"
  | "starting"
  | "running"
  | "completed"
  | "aborted"
  | "failed";

export interface LiveRunState {
  run: AgentRun | null;
  phase: RunPhase;
  text: string;
  tools: ToolCardData[];
  diagnosis: Diagnosis | null;
  message: Message | null;
  statusMessage?: string;
  summary?: string;
  error?: string;
  startedAt?: string;
  finishedAt?: string;
}

const initialState: LiveRunState = {
  run: null,
  phase: "idle",
  text: "",
  tools: [],
  diagnosis: null,
  message: null,
};

function upsertTool(
  tools: ToolCardData[],
  next: ToolCardData,
): ToolCardData[] {
  const index = tools.findIndex((tool) => tool.id === next.id);
  if (index < 0) return [...tools, next];
  const copy = [...tools];
  copy[index] = { ...copy[index], ...next };
  return copy;
}

export function useAgentRun({
  onCompleted,
  onDiagnosis,
}: {
  onCompleted?: (state: LiveRunState) => void;
  onDiagnosis?: (diagnosis: Diagnosis) => void;
} = {}) {
  const { isMocked } = useMockSettings();
  const [state, setState] = useState<LiveRunState>(initialState);
  const stateRef = useRef(state);
  const stopRef = useRef<(() => void) | null>(null);
  const completedRef = useRef(onCompleted);
  const diagnosisRef = useRef(onDiagnosis);

  useEffect(() => {
    stateRef.current = state;
  }, [state]);

  useEffect(() => {
    completedRef.current = onCompleted;
    diagnosisRef.current = onDiagnosis;
  }, [onCompleted, onDiagnosis]);

  const handleEvent = useCallback((event: RunEvent) => {
    setState((current) => {
      switch (event.type) {
        case "message.delta":
          return { ...current, text: current.text + event.data.delta };
        case "tool.started":
          return {
            ...current,
            tools: upsertTool(current.tools, {
              id: event.data.tool_call_id,
              tool: event.data.tool,
              params: event.data.params,
              status: event.data.status,
              risk: event.data.risk,
              startedAt: event.at,
            }),
          };
        case "tool.finished":
          return {
            ...current,
            tools: upsertTool(current.tools, {
              id: event.data.tool_call_id,
              tool:
                current.tools.find(
                  (tool) => tool.id === event.data.tool_call_id,
                )?.tool ?? "tool",
              params:
                current.tools.find(
                  (tool) => tool.id === event.data.tool_call_id,
                )?.params ?? {},
              status: event.data.status,
              summary: event.data.summary,
              error: event.data.error,
              operationId: event.data.operation_id,
              finishedAt: event.at,
            }),
          };
        case "run.status":
          return {
            ...current,
            phase:
              event.data.status === "queued" ||
              event.data.status === "running"
                ? "running"
                : current.phase,
            statusMessage: event.data.message ?? current.statusMessage,
          };
        case "run.completed": {
          const next: LiveRunState = {
            ...current,
            phase: "completed",
            message: event.data.message ?? current.message,
            text: event.data.message?.content || current.text,
            diagnosis: event.data.diagnosis ?? current.diagnosis,
            summary: event.data.summary,
            finishedAt: event.at,
          };
          if (event.data.diagnosis) {
            diagnosisRef.current?.(event.data.diagnosis);
          }
          window.setTimeout(() => completedRef.current?.(next), 0);
          return next;
        }
        case "run.aborted":
          return {
            ...current,
            phase: "aborted",
            statusMessage: event.data.reason,
            finishedAt: event.at,
          };
        case "run.failed":
          return {
            ...current,
            phase: "failed",
            error: event.data.message ?? event.data.error,
            finishedAt: event.at,
          };
        case "diagnosis.completed":
          diagnosisRef.current?.(event.data.diagnosis);
          return { ...current, diagnosis: event.data.diagnosis };
        default:
          return current;
      }
    });
  }, []);

  const start = useCallback(
    async (request: CreateRunRequest) => {
      stopRef.current?.();
      setState({
        ...initialState,
        phase: "starting",
        startedAt: new Date().toISOString(),
      });
      try {
        const run = await api.startRun(request);
        stateRef.current = {
          ...initialState,
          run,
          phase: "running",
          startedAt: run.created_at,
        };
        setState(stateRef.current);
        stopRef.current = subscribeRunEvents({
          run,
          request,
          mock: isMocked("startAgentRun"),
          onEvent: handleEvent,
          onDone: () => {
            setState((current) =>
              current.phase === "running"
                ? { ...current, phase: "completed" }
                : current,
            );
          },
          onError: (error) => {
            setState((current) => ({
              ...current,
              phase: "failed",
              error: error.message,
            }));
          },
        });
        return run;
      } catch (error) {
        setState((current) => ({
          ...current,
          phase: "failed",
          error: error instanceof Error ? error.message : "运行启动失败",
        }));
        throw error;
      }
    },
    [handleEvent, isMocked],
  );

  const abort = useCallback(async () => {
    const run = stateRef.current.run;
    if (!run) return;
    stopRef.current?.();
    try {
      await api.abortRun(run.id);
    } finally {
      setState((current) => ({
        ...current,
        phase: "aborted",
        statusMessage: "已由用户中止",
        finishedAt: new Date().toISOString(),
      }));
    }
  }, []);

  const reset = useCallback(() => {
    stopRef.current?.();
    setState(initialState);
  }, []);

  useEffect(() => () => stopRef.current?.(), []);

  return {
    ...state,
    running: state.phase === "starting" || state.phase === "running",
    start,
    abort,
    reset,
  };
}
