import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { EventEmitter } from "node:events";

import {
  createAgentSession,
  createMcpExtension,
  DefaultResourceLoader,
  ModelRuntime,
  SessionManager,
  SettingsManager,
  type AgentSession,
} from "@earendil-works/pi-coding-agent";
import type { ServerResponse } from "node:http";

export interface RunRequest {
  run_id: string;
  conversation_id: string;
  mode: "chat" | "diagnose";
  prompt: string;
  user_id: string;
  user_role?: string;
  incident_id?: string;
  page_context?: unknown;
  mcp_token: string;
  previous?: Array<{ role: string; content: string }>;
}

export interface RunEvent {
  type: string;
  data: unknown;
}

interface ConversationSession {
  session: AgentSession;
  lastUsed: number;
}

interface AgentRun {
  id: string;
  conversationId: string;
  status: "running" | "completed" | "aborted" | "failed";
  events: Array<{ id: number; event: RunEvent }>;
  clients: Set<ServerResponse>;
  nextSeq: number;
  sessionId?: string;
  abortRequested: boolean;
  finishedAt?: number;
  prompt?: Promise<void>;
  timer?: NodeJS.Timeout;
}

const IDLE_SESSION_MS = Number.parseInt(process.env.AGENT_SESSION_IDLE_TIMEOUT ?? "1800000", 10);
const RUN_TIMEOUT_MS = Number.parseInt(process.env.AGENT_RUN_TIMEOUT ?? "180000", 10);
const MAX_TOOL_CALLS = Number.parseInt(process.env.AGENT_MAX_TOOL_CALLS ?? "20", 10);

const sessions = new Map<string, ConversationSession>();
const runs = new Map<string, AgentRun>();

let sharedRuntime: Promise<ModelRuntime> | undefined;

function logError(stage: string, error: unknown): void {
  const detail = error instanceof Error
    ? { name: error.name, message: error.message, stack: error.stack }
    : { name: typeof error, message: String(error) };
  console.error(JSON.stringify({ level: "error", stage, ...detail }));
}

function createModelRuntime(): Promise<ModelRuntime> {
  if (!sharedRuntime) {
    sharedRuntime = (async () => {
      const runtime = await ModelRuntime.create({
        authPath: join(mkdtempSync(join(tmpdir(), "k8s-agent-auth-")), "auth.json"),
        modelsPath: null,
        refreshOnCreate: false,
      });
      const providerId = process.env.AGENT_LLM_PROVIDER ?? "platform-llm";
      const apiKey = process.env.AGENT_LLM_API_KEY ?? process.env.DEEPSEEK_API_KEY;
      const modelId = process.env.AGENT_LLM_MODEL ?? "platform-chat";
      runtime.registerProvider(providerId, {
        name: "k8s-platform",
        baseUrl: process.env.AGENT_LLM_BASE_URL ?? "https://api.deepseek.com/v1",
        apiKey: apiKey ?? "",
        api: "openai-completions",
        authHeader: true,
        models: [
          {
            id: modelId,
            name: "K8s Platform Chat",
            api: "openai-completions",
            input: ["text"],
            reasoning: false,
            cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
            contextWindow: 128000,
            maxTokens: 8192,
          },
        ],
      });
      return runtime;
    })();
    sharedRuntime.catch(() => {
      sharedRuntime = undefined;
    });
  }
  return sharedRuntime;
}

async function createSession(request: RunRequest): Promise<AgentSession> {
  const modelRuntime = await createModelRuntime();
  const providerId = process.env.AGENT_LLM_PROVIDER ?? "platform-llm";
  const modelId = process.env.AGENT_LLM_MODEL ?? "platform-chat";
  const model = modelRuntime.getModel(providerId, modelId);
  if (!model) {
    throw new Error("LLM provider or model is not configured");
  }

  const workspace = mkdtempSync(join(tmpdir(), "k8s-agent-work-"));
  const agentDir = mkdtempSync(join(tmpdir(), "k8s-agent-home-"));
  const sessionManager = SessionManager.inMemory(workspace);
  for (const turn of request.previous ?? []) {
    if (turn.role === "user" || turn.role === "assistant") {
      sessionManager.appendMessage({ role: turn.role, content: turn.content, timestamp: new Date().toISOString() } as never);
    }
  }

  const resourceLoader = new DefaultResourceLoader({
    cwd: workspace,
    agentDir,
    settingsManager: SettingsManager.inMemory({ compaction: { enabled: false } }, { projectTrusted: false }),
    extensionFactories: [
      async (pi) => {
        const writeTools = [
          "scale_workload",
          "restart_workload",
          "delete_pod",
          "rollback_workload",
          "exec_in_pod",
        ];
        pi.registerMcpServer("platform", {
          url: process.env.MCP_PLATFORM_URL ?? "http://127.0.0.1:8081/mcp",
          headers: { Authorization: `Bearer ${request.mcp_token}` },
          exposure: "direct",
          ...(request.mode === "diagnose" ? { toolExposure: Object.fromEntries(writeTools.map((tool) => [tool, "hidden" as const])) } : {}),
        });
        await createMcpExtension({
          startupWaitMs: Number.parseInt(process.env.AGENT_MCP_STARTUP_WAIT ?? "10000", 10),
        })(pi);
      },
    ],
    noSkills: true,
    noPromptTemplates: true,
    noThemes: true,
    noContextFiles: true,
    systemPrompt: systemPrompt(request),
  });

  await resourceLoader.reload();
  const { session } = await createAgentSession({
    cwd: workspace,
    agentDir,
    modelRuntime,
    model,
    thinkingLevel: "off",
    noTools: "builtin",
    resourceLoader,
    sessionManager,
    settingsManager: SettingsManager.inMemory({ compaction: { enabled: false } }, { projectTrusted: false }),
  });
  await session.bindExtensions({});
  const nonMcpTool = session.getActiveToolNames().find((name) => !name.startsWith("mcp__platform__"));
  if (nonMcpTool) {
    session.dispose();
    throw new Error(`non-MCP tool is active: ${nonMcpTool}`);
  }
  return session;
}

function systemPrompt(request: RunRequest): string {
  const context = request.incident_id ? `Current incident: ${request.incident_id}.` : "";
  const mode = request.mode === "diagnose"
    ? "Diagnose mode: use only read-only tools and propose actions without executing writes."
    : "Chat mode: answer operations questions with platform tools.";
  return [
    "You are the k8s-platform operations assistant.",
    mode,
    "Only tools prefixed mcp__platform__ are available. Built-in file and shell tools are disabled.",
    context,
    "Use MCP tools when cluster facts are needed, and answer in concise Chinese.",
  ].filter(Boolean).join("\n");
}

function activeRun(id: string): AgentRun | undefined {
  return runs.get(id);
}

function getOrCreateRun(request: RunRequest): AgentRun {
  let run = activeRun(request.run_id);
  if (!run) {
    run = { id: request.run_id, conversationId: request.conversation_id, status: "running", events: [], clients: new Set(), nextSeq: 0, abortRequested: false };
    runs.set(run.id, run);
  }
  return run;
}

function serializeRunEvent(event: RunEvent, id: number): string {
  return `id: ${id}\nevent: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`;
}

function writeSSE(client: NodeJS.WritableStream, payload: string): void {
  client.write(payload);
}

function addEvent(run: AgentRun, event: RunEvent): void {
  const id = run.nextSeq++;
  run.events.push({ id, event });
  const frame = serializeRunEvent(event, id);
  for (const client of run.clients) {
    writeSSE(client, frame);
  }
}

function finishRun(run: AgentRun, status: AgentRun["status"], data: unknown): void {
  if (run.status !== "running") return;
  run.status = status;
  if (run.timer) clearTimeout(run.timer);
  run.finishedAt = Date.now();
  addEvent(run, {
    type: status === "completed" ? "run.completed" : status === "aborted" ? "run.aborted" : "run.failed",
    data,
  });
  setTimeout(() => runs.delete(run.id), 10 * 60_000).unref();
}

function toolName(name: string): string {
  return name.replace(/^mcp__platform__/, "");
}

function resultSummary(result: unknown): string {
  if (typeof result === "string") return result.slice(0, 240);
  const text = JSON.stringify(result);
  return text.length > 240 ? `${text.slice(0, 240)}…` : text;
}

function messageText(message: unknown): string {
  if (!message || typeof message !== "object") return "";
  const content = (message as { content?: unknown }).content;
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return "";
  return content.map((part) => typeof part === "object" && part && "text" in part ? String((part as { text: unknown }).text) : "").join("");
}

export async function startRun(request: RunRequest): Promise<void> {
  if (activeRun(request.run_id)) {
    return;
  }
  const run = getOrCreateRun(request);
  run.timer = setTimeout(() => {
    run.abortRequested = true;
    abortRun(run.id).catch(() => finishRun(run, "failed", { error: "run timeout" }));
  }, RUN_TIMEOUT_MS);

  let conversationSession = sessions.get(request.conversation_id);
  try {
    if (!conversationSession) {
      const created = await createSession(request);
      conversationSession = { session: created, lastUsed: Date.now() };
      sessions.set(request.conversation_id, conversationSession);
    }
    conversationSession.lastUsed = Date.now();
    run.sessionId = request.conversation_id;
    const session = conversationSession.session;
    let assistantText = "";
    let toolCalls = 0;
    let terminal = false;
    const unsubscribe = session.subscribe((event: unknown) => {
      const typed = event as Record<string, any>;
      if (typed.type === "message_update" && typed.assistantMessageEvent?.type === "text_delta") {
        const delta = String(typed.assistantMessageEvent.delta ?? "");
        assistantText += delta;
        addEvent(run, { type: "message.delta", data: { message_id: `${request.run_id}-assistant`, delta } });
        return;
      }
      if (typed.type === "tool_execution_start") {
        toolCalls++;
        addEvent(run, {
          type: "tool.started",
          data: {
            tool_call_id: typed.toolCallId,
            tool: toolName(String(typed.toolName)),
            params: typed.args ?? {},
            status: "running",
            risk: "read",
            requires_approval: false,
          },
        });
        if (toolCalls >= MAX_TOOL_CALLS) {
          run.abortRequested = true;
          void session.abort();
        }
        return;
      }
      if (typed.type === "tool_execution_end") {
        addEvent(run, {
          type: "tool.finished",
          data: {
            tool_call_id: typed.toolCallId,
            tool: toolName(String(typed.toolName)),
            params: typed.args ?? {},
            status: typed.isError ? "failed" : "executed",
            summary: resultSummary(typed.result),
            error: typed.isError ? resultSummary(typed.result) : undefined,
            requires_approval: false,
          },
        });
        return;
      }
      if (typed.type === "message_end") {
        const text = messageText(typed.message);
        if (text) assistantText = text;
        return;
      }
      if (typed.type === "agent_settled") {
        terminal = true;
        if (typed.aborted || run.abortRequested) {
          finishRun(run, "aborted", { reason: "已中止运行" });
        } else {
          finishRun(run, "completed", {
            message: { role: "assistant", content: assistantText, status: "complete" },
            summary: assistantText,
          });
        }
      }
    });

    const prompt = session.prompt(request.prompt).then(() => {
      unsubscribe();
      if (!terminal) {
        finishRun(run, "completed", {
          message: { role: "assistant", content: assistantText, status: "complete" },
          summary: assistantText,
        });
      }
    }).catch((error: unknown) => {
      unsubscribe();
      logError("run_prompt", error);
      finishRun(run, "failed", { error: error instanceof Error ? error.message : String(error), retryable: true });
    });
    run.prompt = prompt;
  } catch (error) {
    logError("create_session", error);
    finishRun(run, "failed", { error: error instanceof Error ? error.message : String(error) });
  }
}

export async function abortRun(runID: string): Promise<void> {
  const run = activeRun(runID);
  if (!run || run.status !== "running") {
    return;
  }
  run.abortRequested = true;
  if (run.sessionId) {
    const session = sessions.get(run.sessionId);
    await session?.session.abort();
    return;
  }
  finishRun(run, "aborted", { reason: "已请求中止" });
}

export function subscribeRunEvents(runID: string, client: ServerResponse): void {
  const run = runs.get(runID);
  for (const saved of run?.events ?? []) {
    writeSSE(client, serializeRunEvent(saved.event, saved.id));
  }
  if (!run) {
    client.end();
    return;
  }
  run.clients.add(client);
  client.on("close", () => {
    run.clients.delete(client);
  });
}

export function evictIdleSessions(now = Date.now()): number {
  let evicted = 0;
  for (const [conversationID, session] of sessions) {
    if (now - session.lastUsed >= IDLE_SESSION_MS) {
      sessions.delete(conversationID);
      session.session.dispose();
      evicted++;
    }
  }
  return evicted;
}

export function runCount(): number {
  return runs.size;
}

export function sessionCount(): number {
  return sessions.size;
}

setInterval(() => evictIdleSessions(), Math.min(IDLE_SESSION_MS, 60_000)).unref();
