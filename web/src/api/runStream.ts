import { api } from "@/api/endpoints";
import type { CreateRunRequest, RunEvent } from "@/api/types";
import { mockEnabled } from "@/env";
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
  if (mock && mockEnabled) {
    let stopped = false;
    let stop: () => void = () => {};
    void (async () => {
      const [{ mockRunContexts }, { streamMockRun }] = await Promise.all([
        import("@/api/mock/handlers"),
        import("@/api/mock/runEvents"),
      ]);
      const original = mockRunContexts.get(run.id) ?? request;
      const nextStop = streamMockRun({
        run,
        request: original,
        onEvent,
        onDone,
      });
      if (stopped) nextStop();
      else stop = nextStop;
    })();
    return () => {
      stopped = true;
      stop();
    };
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
  let lastEventId = "";
  for (let attempt = 0; attempt < 2; attempt += 1) {
    try {
      const terminal = await consumeSseOnce(runId, signal, lastEventId, (id, event) => {
        if (id) lastEventId = id;
        onEvent(event);
      });
      if (terminal) return;
    } catch (error) {
      if (signal.aborted || attempt === 1 ||
          (typeof error === "object" && error !== null && "retryable" in error &&
           (error as { retryable?: boolean }).retryable === false)) {
        throw error;
      }
      continue;
    }
    if (signal.aborted) return;
  }
  throw new Error("事件流中断");
}

async function consumeSseOnce(
  runId: string,
  signal: AbortSignal,
  lastEventId: string,
  onEvent: (id: string | undefined, event: RunEvent) => void,
) {
  const response = await api.streamAgentRunEvents(runId, signal, lastEventId || undefined);
  if (!response.ok || !response.body) {
    const error = new Error(`事件流连接失败 (${response.status})`);
    if (response.status >= 400 && response.status < 500 && response.status !== 408 && response.status !== 429) {
      throw Object.assign(error, { retryable: false });
    }
    throw error;
  }
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  let sawTerminal = false;
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    const frames = buffer.replace(/\r\n/g, "\n").split("\n\n");
    buffer = frames.pop() ?? "";
    for (const frame of frames) {
      let frameId: string | undefined;
      const data = frame
        .split("\n")
        .flatMap((line) => {
          if (line.startsWith("id:")) {
            frameId = line.slice(3).trim();
            return [];
          }
          return line.startsWith("data:") ? [line.slice(5).trimStart()] : [];
        })
        .join("\n");
      if (!data) continue;
      try {
        const event = JSON.parse(data) as RunEvent;
        onEvent(frameId || String(event.seq ?? ""), event);
        if (event.type === "run.completed" || event.type === "run.failed" || event.type === "run.aborted") {
          sawTerminal = true;
        }
      } catch {
        // A malformed frame is ignored; the next event can still be rendered.
      }
    }
  }
  return sawTerminal;
}
