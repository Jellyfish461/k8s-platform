import { getToken } from "@/api/client";
import type { CreateRunRequest, RunEvent } from "@/api/types";
import { mockRunContexts } from "@/api/mock/handlers";
import { streamMockRun } from "@/api/mock/runEvents";
import type { AgentRun } from "@/api/types";

export function subscribeRunEvents({
  run,
  request,
  mock,
  onEvent,
  onDone,
  onError,
}: {
  run: AgentRun;
  request: CreateRunRequest;
  mock: boolean;
  onEvent: (event: RunEvent) => void;
  onDone?: () => void;
  onError?: (error: Error) => void;
}): () => void {
  if (mock) {
    const original = mockRunContexts.get(run.id) ?? request;
    return streamMockRun({
      run,
      request: original,
      onEvent,
      onDone,
    });
  }

  const controller = new AbortController();
  void consumeSse(run.id, controller.signal, onEvent)
    .then(onDone)
    .catch((error: unknown) => {
      if (controller.signal.aborted) return;
      onError?.(error instanceof Error ? error : new Error("事件流中断"));
    });
  return () => controller.abort();
}

async function consumeSse(
  runId: string,
  signal: AbortSignal,
  onEvent: (event: RunEvent) => void,
) {
  const token = getToken();
  const response = await fetch(`/api/v1/runs/${encodeURIComponent(runId)}/events`, {
    headers: token ? { Authorization: `Bearer ${token}` } : {},
    signal,
  });
  if (!response.ok || !response.body) {
    throw new Error(`事件流连接失败 (${response.status})`);
  }
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    const frames = buffer.split("\n\n");
    buffer = frames.pop() ?? "";
    for (const frame of frames) {
      const data = frame
        .split("\n")
        .filter((line) => line.startsWith("data:"))
        .map((line) => line.slice(5).trimStart())
        .join("\n");
      if (!data) continue;
      try {
        onEvent(JSON.parse(data) as RunEvent);
      } catch {
        // A malformed frame is ignored; the next event can still be rendered.
      }
    }
  }
}
