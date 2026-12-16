import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { EventEmitter } from "node:events";
import { fileURLToPath } from "node:url";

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

import {
  validateAgentRunRequest,
  type AgentRunRequest,
  type DiagnosisOutput,
  type ResearchOutput,
  type RunEvent,
} from "./api/generated/contracts.js";

export type RunRequest = AgentRunRequest;
type RunEventInput = {
  [Type in RunEvent as Type["type"]]: Omit<Type, "run_id" | "seq" | "at">;
}[RunEvent["type"]];
type RunCompletedInput = Extract<RunEventInput, { type: "run.completed" }>;
type Message = NonNullable<RunCompletedInput["data"]["message"]>;

interface ToolExecution {
  id: string;
  tool: string;
  params: unknown;
  status: "running" | "waiting_approval" | "approved" | "rejected" | "executing" | "executed" | "succeeded" | "failed";
  operationId?: string | undefined;
  result?: string | undefined;
  error?: string | undefined;
}

interface ConversationSession {
  session: AgentSession;
  writeTools: Set<string>;
  activeToolNames: string[];
  toolBudget: { max: number; seen: number };
  lastUsed: number;
  tokenExpiresAt?: number | undefined;
  modeKey: string;
  mcpToken: string;
  refreshMcpServer?: ((request: RunRequest) => void) | undefined;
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
  abortReason?: string;
  finishedAt?: number;
  prompt?: Promise<void>;
  timer?: NodeJS.Timeout;
}

function integerEnv(name: string, fallback: number, env: NodeJS.ProcessEnv = process.env): number {
  const raw = env[name]?.trim();
  if (!raw) return fallback;
  const parsed = Number.parseInt(raw, 10);
  return Number.isFinite(parsed) ? parsed : fallback;
}

export function runtimeTimeoutSettings(env: NodeJS.ProcessEnv = process.env): {
  runTimeoutMs: number;
  researchTimeoutMs: number;
} {
  const runTimeoutMs = Math.max(1, integerEnv("AGENT_RUN_TIMEOUT", 180000, env));
  return {
    runTimeoutMs,
    researchTimeoutMs: Math.max(
      1,
      integerEnv("AGENT_RESEARCH_TIMEOUT", Math.floor(runTimeoutMs / 2), env),
    ),
  };
}

const IDLE_SESSION_MS = Math.max(1, integerEnv("AGENT_SESSION_IDLE_TIMEOUT", 1_800_000));
const TIMEOUTS = runtimeTimeoutSettings();
const RUN_TIMEOUT_MS = TIMEOUTS.runTimeoutMs;
const MAX_TOOL_CALLS = integerEnv("AGENT_MAX_TOOL_CALLS", 20);
const RESEARCH_RUN_TIMEOUT_MS = TIMEOUTS.researchTimeoutMs;
const RESEARCH_MAX_TOOL_CALLS = Math.max(
  1,
  integerEnv("AGENT_RESEARCH_MAX_TOOL_CALLS", Math.floor(MAX_TOOL_CALLS / 2)),
);

export const COMPACTION_SETTINGS = {
  enabled: true,
  reserveTokens: 16_384,
  keepRecentTokens: 20_000,
};

const sessions = new Map<string, ConversationSession>();
const runs = new Map<string, AgentRun>();
const PACKAGED_SKILLS_DIR = fileURLToPath(new URL("../skills", import.meta.url));

function skillInstructions(skill: { name: string; description: string; filePath: string }): string {
  let body = skill.description;
  try {
    body = readFileSync(skill.filePath, "utf8").replace(/\r\n/g, "\n").trim();
  } catch {
    return `<skill name="${skill.name}">\n${skill.description}\n</skill>`;
  }
  if (body.startsWith("---\n")) {
    const end = body.indexOf("\n---", 4);
    if (end >= 0) body = body.slice(end + 4).trim();
  }
  return `<skill name="${skill.name}">\n${body}\n</skill>`;
}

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
        baseUrl: normalizeLLMBaseURL(process.env.AGENT_LLM_BASE_URL),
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
            samplingParams: { max_tokens: 8192 },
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

export function normalizeLLMBaseURL(value?: string): string {
  const baseURL = (value ?? "https://api.deepseek.com").trim().replace(/\/+$/, "");
  return baseURL.endsWith("/v1") ? baseURL : `${baseURL}/v1`;
}

const CASE_DRAFT_SYSTEM_PROMPT = [
  "你是 Kubernetes 与中间件故障复盘助手。只依据给定事实写中文 Markdown，不要虚构。",
  "必须包含二级标题：症状、根因、证据、有效处置、预防。",
  "根因不确定时明确写“未确认”，不要编造。",
].join("");

export async function generateCaseDraft(facts: unknown): Promise<string> {
  const modelRuntime = await createModelRuntime();
  const providerId = process.env.AGENT_LLM_PROVIDER ?? "platform-llm";
  const modelId = process.env.AGENT_LLM_MODEL ?? "platform-chat";
  const model = modelRuntime.getModel(providerId, modelId);
  if (!model) {
    throw new Error("LLM provider or model is not configured");
  }
  let serialized = "{}";
  try {
    serialized = JSON.stringify(facts ?? {});
  } catch {
    serialized = "{}";
  }
  const text = serialized.length > 16000 ? serialized.slice(0, 16000) : serialized;
  const message = await modelRuntime.complete(model, {
    systemPrompt: CASE_DRAFT_SYSTEM_PROMPT,
    messages: [
      {
        role: "user",
        content: `请把下面的故障事实写成可发布案例草稿。\n\n事实 JSON：\n${text}`,
        timestamp: Date.now(),
      },
    ],
  }, { temperature: 0.2, maxTokens: 4096 });
  const body = message.content
    .filter((block) => block.type === "text")
    .map((block) => block.text)
    .join("")
    .trim();
  if (!body) {
    throw new Error("case draft returned empty content");
  }
  return body;
}

async function fetchWriteToolNames(mcpToken: string): Promise<Set<string>> {
  const response = await fetch(process.env.MCP_PLATFORM_URL ?? "http://127.0.0.1:8081/mcp", {
    method: "POST",
    headers: { Authorization: `Bearer ${mcpToken}`, "Content-Type": "application/json" },
    body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list" }),
  });
  if (!response.ok) {
    throw new Error(`MCP tools/list failed with status ${response.status}`);
  }
  const payload = await response.json() as { result?: { tools?: Array<{ name?: unknown; annotations?: { readOnlyHint?: boolean; destructiveHint?: boolean } }> } };
  const writeTools = new Set<string>();
  for (const tool of payload.result?.tools ?? []) {
    if (typeof tool.name === "string" && (tool.annotations?.readOnlyHint === false || tool.annotations?.destructiveHint === true)) {
      writeTools.add(tool.name);
    }
  }
  return writeTools;
}

async function createSession(request: RunRequest): Promise<ConversationSession> {
  const modelRuntime = await createModelRuntime();
  const providerId = process.env.AGENT_LLM_PROVIDER ?? "platform-llm";
  const modelId = process.env.AGENT_LLM_MODEL ?? "platform-chat";
  const model = modelRuntime.getModel(providerId, modelId);
  if (!model) {
    throw new Error("LLM provider or model is not configured");
  }
  const writeTools = await fetchWriteToolNames(request.mcp_token);
  const readOnly = request.mode === "diagnose" || request.mode === "research";
  const toolBudget = { max: 0, seen: 0 };
  let refreshMcpServer: ((next: RunRequest) => void) | undefined;

  const workspace = mkdtempSync(join(tmpdir(), "k8s-agent-work-"));
  const agentDir = mkdtempSync(join(tmpdir(), "k8s-agent-home-"));
  const sessionManager = SessionManager.inMemory(workspace);
  for (const turn of request.previous ?? []) {
    if (turn.role === "user" || turn.role === "assistant") {
      sessionManager.appendMessage({ role: turn.role, content: turn.content, timestamp: new Date().toISOString() } as never);
    }
  }

  const settingsManager = SettingsManager.inMemory(
    { compaction: COMPACTION_SETTINGS, skills: [PACKAGED_SKILLS_DIR] },
    { projectTrusted: false },
  );
  const resourceLoader = new DefaultResourceLoader({
    cwd: workspace,
    agentDir,
    settingsManager,
    extensionFactories: [
      async (pi) => {
        pi.on("before_agent_start", (event) => {
          const loadedSkills = event.systemPromptOptions.skills ?? [];
          if (loadedSkills.length === 0) return;
          event.systemPromptOptions.sections = {
            ...event.systemPromptOptions.sections,
            skills: loadedSkills.map(skillInstructions).join("\n\n"),
          };
        });
        pi.on("tool_call", (event) => {
          if (event.parentToolCallId || toolBudget.max <= 0) return;
          if (toolName(String(event.toolName)) === "submit_diagnosis") return;
          if (toolBudget.seen > toolBudget.max) {
            return {
              block: true,
              reason: `工具调用已达 ${toolBudget.max} 次上限；不要继续调查，基于已有证据收口输出。`,
            };
          }
        });
        refreshMcpServer = (next: RunRequest) => {
          pi.registerMcpServer("platform", {
            url: process.env.MCP_PLATFORM_URL ?? "http://127.0.0.1:8081/mcp",
            headers: { Authorization: `Bearer ${next.mcp_token}` },
            exposure: "direct",
            ...(readOnly ? { toolExposure: Object.fromEntries([...writeTools].map((tool) => [tool, "hidden" as const])) } : {}),
          });
        };
        refreshMcpServer(request);
        await createMcpExtension({
          startupWaitMs: Number.parseInt(process.env.AGENT_MCP_STARTUP_WAIT ?? "10000", 10),
        })(pi);
      },
    ],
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
    settingsManager,
  });
  await session.bindExtensions({});
  const nonMcpTool = session.getActiveToolNames().find((name) => !name.startsWith("mcp__platform__"));
  if (nonMcpTool) {
    session.dispose();
    throw new Error(`non-MCP tool is active: ${nonMcpTool}`);
  }
  const activeToolNames = session.getActiveToolNames();
  return {
    session,
    writeTools,
    activeToolNames,
    toolBudget,
    lastUsed: Date.now(),
    modeKey: "",
    mcpToken: request.mcp_token,
    refreshMcpServer,
  };
}

function systemPrompt(request: RunRequest): string {
  const mode = request.mode === "research"
    ? "research"
    : request.mode === "diagnose"
      ? "diagnose"
      : "chat";
  const output = mode === "research"
    ? [
      "<output>",
      "只输出研究结论，不写处置方案。最终回答必须是且仅是一个 UTF-8 JSON 对象（不要 Markdown、注释或额外文字）。",
      `契约：${JSON.stringify({
        summary: "一句话中文研究结论",
        findings: [{
          claim: "带证据的结论",
          evidence: "来自工具结果的支撑事实",
          knowledge_entry_ids: ["真实知识条目 id"],
          incident_ids: ["真实故障 id"],
        }],
      })}`,
      "每条 finding 必须至少包含一个知识条目 id 或故障 id；引用必须来自本轮工具结果，不得虚构。最多 8 条 findings。",
      "</output>",
    ].join("\n")
    : mode === "diagnose"
    ? [
      "<output>",
      "先使用只读工具核对证据；调查完成后调用 submit_diagnosis 提交最终诊断，不要再用普通文本复述 JSON。",
      `提交契约：${JSON.stringify({ root_causes: [], remediation: [], summary: "一句话中文结论" })}`,
      "root_causes 每项为 {cause, confidence(0-1), evidence:[{kind, summary, ref?}]}；remediation 每项为 {id?, title, description, tool?, params?, risk?}，审批要求与 proposed 状态由平台生成。内置处置定义已在本条上下文中，匹配时直接把定义 id 写入 id。",
      "只有 submit_diagnosis 不可用时，才输出且仅输出符合上述契约的 UTF-8 JSON 对象（不要 Markdown、注释或额外文字）。不要写 steps_taken，平台会从工具调用记录生成步骤。",
      "证据不足时 root_causes 使用“原因未知”并降低 confidence；不得虚构事实。",
      "</output>",
    ].join("\n")
    : [
      "<output>用简洁中文回答；先给结论，再给关键证据与影响；如需处置，列出最小可逆步骤、风险和所需审批。</output>",
    ].join("\n");
  const role = mode === "research"
    ? "<role>你是 k8s-platform 的研究子运行 Agent，只检索知识库与故障史，为主诊断写一份带引用的研究笔记。</role>"
    : mode === "diagnose"
    ? "<role>你是 k8s-platform 的只读故障诊断 Agent，只收集证据并给出可复核的诊断结论。</role>"
    : "<role>你是 k8s-platform 运维助手，服务于可观测、故障诊断和受审批保护的运维操作。</role>";
  const researchToolTarget = Math.min(6, RESEARCH_MAX_TOOL_CALLS);
  const rules = mode === "research"
    ? `<rules>只能调用只读工具；研究只聚焦知识库与故障史，优先使用 search_knowledge、list_incidents、get_incident，不要调用指标或目标状态等无关工具；每次只调用一个只读工具（不要并行发起多个工具调用），建议总工具调用控制在 ${researchToolTarget} 次以内（硬上限 ${RESEARCH_MAX_TOOL_CALLS} 次）；取得足以支撑结论的引用后立即停止并输出研究 JSON，不要重复查询或穷举；不得执行写入或本地命令；证据不足时明确说明，不得虚构引用。</rules>`
    : mode === "diagnose"
    ? "<rules>只能调用只读工具；不得执行写入或本地命令；证据不足时继续查询或明确说明不确定；所有写入处置只是提议；处置定义、目标档案与指标模板已在上下文中，不要调用列表工具获取。</rules>"
    : "<rules>所有写操作必须通过 MCP 工具并遵循平台审批护栏；证据不足时继续查询或说明不确定；不得读取本地文件或执行本地命令。</rules>";
  return [
    `<mode>${mode}</mode>`,
    role,
    rules,
    "<context>当前作用域、页面、故障上下文与集群实时档案会在每轮用户消息中提供；以最新一轮内容为准。</context>",
    mode === "research"
      ? "<tools>只有 mcp__platform__* 只读工具可用；内置文件、Shell 工具与写入工具已禁用。使用 search_knowledge、list_incidents、get_incident 核对知识与历史故障。</tools>"
      : "<tools>只有 mcp__platform__* 工具可用；内置文件、Shell 工具已禁用。k8s_get 与 k8s_list 用于核对工作负载、Pod、事件和资源配置。</tools>",
    output,
  ].filter(Boolean).join("\n");
}

function runContextText(request: RunRequest): string {
  const context = request.context ?? {};
  const incident = context.incident;
  const incidentLines = incident ? [
    `- ID: ${incident.id}`,
    `- 标题: ${incident.title}`,
    `- 状态/严重级别: ${incident.status}/${incident.severity}`,
    ...(incident.namespace ? [`- 命名空间: ${incident.namespace}`] : []),
    ...(incident.workload ? [`- 工作负载: ${incident.workload}`] : []),
    ...(incident.node ? [`- 节点: ${incident.node}`] : []),
    ...(incident.summary ? [`- 摘要: ${incident.summary}`] : []),
  ] : request.incident_id ? [`- ID: ${request.incident_id}`] : [];
  const signalLines = (incident?.signals ?? []).map((signal) => {
    const parts = [
      signal.kind, signal.name, signal.message, signal.severity, signal.status,
      signal.namespace, signal.workload, signal.node, signal.pod,
      signal.labels ? `labels=${JSON.stringify(signal.labels)}` : "",
      signal.annotations ? `annotations=${JSON.stringify(signal.annotations)}` : "",
      signal.count ? `count=${String(signal.count)}` : "",
      signal.first_seen ? `first=${String(signal.first_seen)}` : "",
      signal.last_seen ? `last=${String(signal.last_seen)}` : "",
    ].filter(Boolean);
    return `- ${parts.join(" / ")}`;
  });
  const ruleDiagnosis = incident?.rule_diagnosis;
  const diagnoses = (incident?.diagnoses?.length
    ? incident.diagnoses
    : ruleDiagnosis
      ? [{ id: "", source: "rules", ...ruleDiagnosis }]
      : []);
  const diagnosisLines = diagnoses.flatMap((diagnosis) => [
    `- 诊断${diagnosis.id ? ` ${diagnosis.id}` : ""}（${diagnosis.source ?? "rules"}）:`,
    `  摘要: ${String(diagnosis.summary ?? "无")}`,
    `  根因候选: ${JSON.stringify(diagnosis.root_causes ?? [])}`,
    `  建议步骤: ${JSON.stringify(diagnosis.steps ?? [])}`,
    `  处置建议: ${JSON.stringify(diagnosis.remediation ?? [])}`,
    `  知识引用: ${JSON.stringify(diagnosis.kb_refs ?? [])}`,
  ]);
  const changeLines = (incident?.changes ?? []).map((change) =>
    `- ${change.occurred_at ?? ""} [${change.kind ?? ""}/${change.object_kind ?? ""}] ${change.namespace ?? ""}/${change.name ?? ""} ${change.change_type ?? ""}: ${change.summary ?? ""}`,
  );
  const operationLines = (incident?.operations ?? []).map((operation) =>
    `- ${operation.id} ${operation.tool} ${operation.status}${operation.result_summary ? `: ${operation.result_summary}` : ""}${operation.result_error ? ` / 错误: ${operation.result_error}` : ""} / 参数: ${JSON.stringify(operation.params ?? {})}`,
  );
  const timelineLines = (incident?.timeline ?? []).map((entry) =>
    `- ${String(entry.at ?? "")} [${String(entry.type ?? "")}] ${String(entry.title ?? "")}: ${String(entry.detail ?? "")}`,
  );
  const knowledgeLines = (incident?.knowledge_refs ?? []).map((knowledge) =>
    `- ${knowledge.ref}: ${knowledge.body ?? "SOP 正文暂不可用"}`,
  );
  const researchLines = (incident?.research_notes ?? []).flatMap((note) => {
    const lines = [
      `- 研究笔记${note.id ? ` ${note.id}` : ""}: ${note.summary}`,
    ];
    for (const finding of note.findings ?? []) {
      lines.push(
        `  - 结论: ${finding.claim}; 证据: ${finding.evidence}; 知识引用: ${JSON.stringify(finding.knowledge_entry_ids)}; 故障引用: ${JSON.stringify(finding.incident_ids)}`,
      );
    }
    return lines;
  });
  const page = (request.page_context ?? context.page_context) as Record<string, unknown> | undefined;
  const scope = request.scope ?? context.scope;
  const scopeLines = scope ? [
    `当前作用域: 目标 ${scope.target_id ?? "未指定"} / 命名空间 ${scope.namespace ?? "未指定"}${scope.incident_id ? ` / 故障 ${scope.incident_id}` : ""}`,
    "调用工具省略 target_id 时，平台会落在当前作用域目标；若作用域不唯一，工具会返回候选列表，应先向用户确认一次。",
  ] : [];
  const targetLines = (context.targets ?? []).map((target) =>
    `- ${target.id} ${target.name}（${target.kind}${target.type ? `/${target.type}` : ""}，${target.status}）`,
  );
  const remediationLines = (context.remediation_definitions ?? []).map((definition) =>
    `- ${definition.id}: ${definition.title} — ${definition.description}（tool=${definition.tool}，params=${JSON.stringify(definition.params ?? {})}，后置检查=${JSON.stringify(definition.postconditions ?? [])}）`,
  );
  const incidentPod = incident?.signals?.find((signal) => signal.pod)?.pod;
  const objectText = [
    incident?.namespace && incident?.workload ? `${incident.namespace}/${incident.workload}` : "",
    incident?.node ? `节点 ${incident.node}` : "",
    incidentPod ? `Pod ${incidentPod}` : "",
  ].filter(Boolean).join("、") || "当前故障对象";
  const stoppingRules = request.mode === "diagnose" ? [
    `起始对象：对象是 ${objectText}，先看它的事件和最近变更。`,
    "停止规则：两个独立证据指向同一对象即停止并输出；不枚举同类的其他对象。",
  ] : [];
  return [
    "<context>",
    `目标清单: ${targetLines.length ? "" : "暂无"}`,
    ...targetLines,
    `近期命名空间: ${context.namespaces?.length ? context.namespaces.join("、") : "暂无"}`,
    `可用指标模板: ${(context.metric_catalog ?? []).length
      ? (context.metric_catalog ?? []).map((metric) => `${metric.key}（${metric.label}，${metric.unit}）`).join("、")
      : "暂无"}`,
    `内置处置定义: ${remediationLines.length ? "" : "暂无"}`,
    ...remediationLines,
    ...scopeLines,
    ...stoppingRules,
    `页面: ${page?.page_title ?? "全局工作台"}${page?.route ? ` (${page.route})` : ""}`,
    ...(page?.summary ? [`页面摘要: ${String(page.summary)}`] : []),
    ...(incidentLines.length ? [`当前故障:`, ...incidentLines] : []),
    ...(signalLines.length ? ["故障信号:", ...signalLines] : []),
    ...(diagnosisLines.length ? ["已有诊断:", ...diagnosisLines] : []),
    ...(changeLines.length ? ["最近一小时相关变更:", ...changeLines] : []),
    ...(operationLines.length ? ["本故障已有操作:", ...operationLines] : []),
    ...(timelineLines.length ? ["时间线:", ...timelineLines] : []),
    ...(knowledgeLines.length ? ["SOP 正文:", ...knowledgeLines] : []),
    ...(researchLines.length ? ["研究笔记（主运行必须先核对并沿用其中的引用）:", ...researchLines] : []),
    "</context>",
  ].join("\n");
}

export function liveContextText(request: RunRequest): string {
  const targets = (request.context?.targets ?? []).filter((target) =>
    Boolean(target.profile || target.situational_card),
  );
  if (targets.length === 0) return "";
  const lines = ["<live_context>", "当前作用域目标的集群档案（每轮刷新）："];
  for (const target of targets) {
    const profile = target.profile;
    lines.push(`- 目标：${target.name}（${target.id}，${target.status}）`);
    if (profile) {
      if (profile.purpose) lines.push(`  用途：${profile.purpose}`);
      if (profile.environment) lines.push(`  环境：${profile.environment}`);
      if (profile.owner) lines.push(`  负责人：${profile.owner}`);
      if (profile.oncall) lines.push(`  值班联系：${profile.oncall}`);
      if (profile.key_workloads?.length) {
        lines.push(`  关键业务：${profile.key_workloads.join("、")}`);
      }
      if (profile.dependencies?.length) {
        lines.push(`  依赖中间件：${profile.dependencies.join("、")}`);
      }
      if (profile.dependency_edges?.length) {
        const edges = profile.dependency_edges.map((edge) => {
          const downstream = [edge.namespace, edge.workload].filter(Boolean).join("/");
          const upstream = edge.upstream_kind === "workload"
            ? [edge.upstream_namespace, edge.upstream].filter(Boolean).join("/")
            : edge.upstream;
          return `${downstream} -> ${edge.upstream_kind}:${upstream}`;
        });
        lines.push(`  依赖声明：${edges.join("；")}`);
      }
      if (profile.known_quirks?.length) {
        lines.push(`  已知怪癖：${profile.known_quirks.join("、")}`);
      }
      if (profile.maintenance_plan) {
        lines.push(`  维护计划：${profile.maintenance_plan}`);
      }
    }
    const card = target.situational_card;
    if (card) {
      lines.push(
        `  态势：未关闭 critical=${String(card.open_incidents.critical)} warning=${String(card.open_incidents.warning)} info=${String(card.open_incidents.info)}；连接 ${card.status}${card.latency_ms ? ` ${String(card.latency_ms)}ms` : ""}；最近巡检 ${card.last_inspection ? card.last_inspection.status : "无"}`,
      );
    }
  }
  lines.push("</live_context>");
  return lines.join("\n");
}

function promptWithLiveContext(request: RunRequest, prompt: string): string {
  const context = [runContextText(request), liveContextText(request)].filter(Boolean).join("\n\n");
  return context ? `${context}\n\n${prompt}` : prompt;
}

export function jsonContract(text: string): DiagnosisOutput | undefined {
  const trimmed = text.trim();
  const fenced = trimmed.match(/^```(?:json)?\s*([\s\S]+?)\s*```$/i);
  const raw = fenced?.[1] ?? trimmed;
  for (const candidate of jsonObjects(raw)) {
    const contract = diagnosisContract(candidate);
    if (contract) return contract;
  }
  return undefined;
}

export function researchJsonContract(text: string): ResearchOutput | undefined {
  const trimmed = text.trim();
  const fenced = trimmed.match(/^```(?:json)?\s*([\s\S]+?)\s*```$/i);
  const raw = fenced?.[1] ?? trimmed;
  for (const candidate of jsonObjects(raw)) {
    const contract = researchContract(candidate);
    if (contract) return contract;
  }
  return undefined;
}

function* jsonObjects(text: string): Generator<unknown> {
  for (let start = 0; start < text.length; start += 1) {
    if (text[start] !== "{") continue;
    let depth = 0;
    let inString = false;
    let escaped = false;
    for (let end = start; end < text.length; end += 1) {
      const character = text[end];
      if (inString) {
        if (escaped) escaped = false;
        else if (character === "\\") escaped = true;
        else if (character === '"') inString = false;
        continue;
      }
      if (character === '"') inString = true;
      else if (character === "{") depth += 1;
      else if (character === "}") {
        depth -= 1;
        if (depth !== 0) continue;
        try {
          yield JSON.parse(text.slice(start, end + 1)) as unknown;
        } catch {
          break;
        }
        start = end;
        break;
      }
    }
  }
}

function diagnosisContract(value: unknown): DiagnosisOutput | undefined {
  try {
    const parsed = value as DiagnosisOutput;
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return undefined;
    if (!Array.isArray(parsed.root_causes) ||
        !Array.isArray(parsed.remediation) || typeof parsed.summary !== "string" || !parsed.summary.trim()) {
      return undefined;
    }
    const evidenceKinds = new Set(["event", "signal", "log", "metric", "resource", "knowledge", "change"]);
    const kindOf = (value: unknown): "event" | "signal" | "log" | "metric" | "resource" | "knowledge" | "change" =>
      typeof value === "string" && evidenceKinds.has(value)
        ? value as "event" | "signal" | "log" | "metric" | "resource" | "knowledge" | "change"
        : "resource";
    return {
      summary: parsed.summary.trim(),
      remediation: parsed.remediation,
      root_causes: parsed.root_causes.map((cause) => ({
        cause: cause.cause,
        confidence: cause.confidence,
        evidence: (Array.isArray(cause.evidence) ? cause.evidence : []).map((item) => {
          if (typeof item === "string") {
            return { kind: "resource" as const, summary: item };
          }
          if (item && typeof item === "object" && !Array.isArray(item)) {
            const record = item as { kind?: unknown; summary?: unknown; ref?: unknown };
            if (typeof record.kind === "string" && typeof record.summary === "string") {
              return {
                kind: kindOf(record.kind),
                summary: record.summary,
                ...(typeof record.ref === "string" && record.ref ? { ref: record.ref } : {}),
              };
            }
            return { kind: "resource" as const, summary: JSON.stringify(item) };
          }
          return { kind: "resource" as const, summary: String(item) };
        }),
      })),
    };
  } catch {
    return undefined;
  }
}

function researchContract(value: unknown): ResearchOutput | undefined {
  if (!value || typeof value !== "object" || Array.isArray(value)) return undefined;
  const parsed = value as ResearchOutput;
  if (typeof parsed.summary !== "string" || !parsed.summary.trim() ||
      !Array.isArray(parsed.findings) || parsed.findings.length === 0) {
    return undefined;
  }
  for (const finding of parsed.findings) {
    if (!finding || typeof finding !== "object" || Array.isArray(finding)) return undefined;
    if (typeof finding.claim !== "string" || !finding.claim.trim() ||
        typeof finding.evidence !== "string" || !finding.evidence.trim() ||
        !Array.isArray(finding.knowledge_entry_ids) ||
        !Array.isArray(finding.incident_ids)) {
      return undefined;
    }
    if (!finding.knowledge_entry_ids.every((id) => typeof id === "string" && id.trim()) ||
        !finding.incident_ids.every((id) => typeof id === "string" && id.trim())) {
      return undefined;
    }
    if (finding.knowledge_entry_ids.length === 0 && finding.incident_ids.length === 0) {
      return undefined;
    }
  }
  return parsed;
}

function operationIDFromResult(result: unknown): string | undefined {
  let current = result;
  for (let depth = 0; depth < 5; depth += 1) {
    if (!current || typeof current !== "object" || Array.isArray(current)) return undefined;
    const record = current as Record<string, unknown>;
    if (typeof record.operation_id === "string" && record.operation_id) return record.operation_id;
    if (!record.structuredContent) {
      const text = resultText(record.content);
      if (!text) return undefined;
      try {
        current = JSON.parse(text) as unknown;
      } catch {
        return undefined;
      }
      continue;
    }
    current = record.structuredContent;
  }
  return undefined;
}

function submittedDiagnosisFromResult(result: unknown): DiagnosisOutput | undefined {
  const queue: unknown[] = [result];
  const seen = new Set<unknown>();
  for (let depth = 0; depth < 8 && queue.length > 0; depth += 1) {
    const current = queue.shift();
    if (current === undefined || current === null || seen.has(current)) continue;
    if (typeof current === "string") {
      const trimmed = current.trim();
      if (trimmed.startsWith("{") && trimmed.endsWith("}")) {
        try {
          queue.push(JSON.parse(trimmed) as unknown);
        } catch {
          // The tool may also return a non-JSON error string.
        }
      }
      continue;
    }
    if (typeof current !== "object") continue;
    seen.add(current);
    const record = current as Record<string, unknown>;
    if (record.accepted === true && record.diagnosis) {
      const diagnosis = diagnosisContract(record.diagnosis);
      if (diagnosis) return diagnosis;
    }
    if (record.structuredContent) queue.push(record.structuredContent);
    if (record.details) queue.push(record.details);
    if (record.data) queue.push(record.data);
    if (record.diagnosis) queue.push(record.diagnosis);
    if (Array.isArray(record.content)) {
      for (const part of record.content) queue.push(part);
    }
    if (typeof record.text === "string") queue.push(record.text);
  }
  return undefined;
}

function toolExecutionStatus(result: unknown, isError: boolean): ToolExecution["status"] {
  let current = result;
  for (let depth = 0; depth < 5; depth += 1) {
    if (!current || typeof current !== "object") break;
    const record = current as Record<string, unknown>;
    const status = record.status;
    if (status === "pending_approval") return "waiting_approval";
    if (status === "approved" || status === "rejected" || status === "executing" ||
        status === "succeeded" || status === "failed") {
      return status;
    }
    if (!record.structuredContent) break;
    current = record.structuredContent;
  }
  return isError ? "failed" : "executed";
}

function isWriteTool(tool: string, writeTools: Set<string>): boolean {
  return writeTools.has(tool);
}

function resultText(content: unknown): string | undefined {
  if (!Array.isArray(content)) return undefined;
  for (const part of content) {
    if (part && typeof part === "object" && (part as Record<string, unknown>).type === "text") {
      const text = (part as Record<string, unknown>).text;
      if (typeof text === "string") return text;
    }
  }
  return undefined;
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

function addEvent(run: AgentRun, event: RunEventInput): void {
  const seq = run.nextSeq++;
  const storedEvent: RunEvent = {
    ...event,
    run_id: run.id,
    seq,
    at: new Date().toISOString(),
  } as RunEvent;
  run.events.push({ id: seq, event: storedEvent });
  const frame = serializeRunEvent(storedEvent, seq);
  for (const client of run.clients) {
    writeSSE(client, frame);
  }
}

function finishRun(run: AgentRun, status: AgentRun["status"], event: RunEventInput): void {
  if (run.status !== "running") return;
  run.status = status;
  if (run.timer) clearTimeout(run.timer);
  run.finishedAt = Date.now();
  addEvent(run, event);
  setTimeout(() => runs.delete(run.id), 10 * 60_000).unref();
}

function toolName(name: string): string {
  return name.replace(/^mcp__platform__/, "");
}

function assistantMessage(request: RunRequest, content: string): Message {
  return {
    id: `${request.run_id}-assistant`,
    conversation_id: request.conversation_id,
    role: "assistant",
    content,
    status: "complete",
    created_at: new Date().toISOString(),
  };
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
  const runTimeoutMs = request.mode === "research" ? RESEARCH_RUN_TIMEOUT_MS : RUN_TIMEOUT_MS;
  const timeoutReason = request.mode === "research"
    ? "研究子运行超过时间预算，已自动中止；主诊断将继续降级执行。"
    : "运行超过 3 分钟，已自动中止；请缩小问题范围后重试。";
  run.timer = setTimeout(() => {
    run.abortRequested = true;
    run.abortReason = timeoutReason;
    abortRun(run.id).catch(() => finishRun(run, "aborted", { type: "run.aborted", data: { reason: timeoutReason } }));
  }, runTimeoutMs);

  const conversationSession = await conversationSessionFor(request);
  try {
    run.sessionId = request.conversation_id;
    const session = conversationSession.session;
    session.setActiveToolsByName(conversationSession.activeToolNames);
    let assistantText = "";
    let terminal = false;
    let retryRequested = false;
    let toolLimitReached = false;
    let toolLimitApplied = false;
    let inFlightToolCalls = 0;
    let submittedDiagnosis: DiagnosisOutput | undefined;
    let submitFailures = 0;
    let diagnosisSubmissionFailed = false;
    let activePrompt: Promise<void> | undefined;
    const toolExecutions = new Map<string, ToolExecution>();
    const suppressedToolCalls = new Set<string>();
    const writeTools = conversationSession.writeTools;
    const maxToolCalls = request.mode === "research" ? RESEARCH_MAX_TOOL_CALLS : MAX_TOOL_CALLS;
    conversationSession.toolBudget.max = maxToolCalls;
    conversationSession.toolBudget.seen = 0;
    const unsubscribe = session.subscribe((event: unknown) => {
      const typed = event as Record<string, any>;
      if (typed.type === "message_update" && typed.assistantMessageEvent?.type === "text_delta") {
        const delta = String(typed.assistantMessageEvent.delta ?? "");
        assistantText += delta;
        addEvent(run, { type: "message.delta", data: { message_id: `${request.run_id}-assistant`, delta } });
        return;
      }
      if (typed.type === "tool_execution_start") {
        const toolCallID = String(typed.toolCallId);
        const normalizedTool = toolName(String(typed.toolName));
        if (normalizedTool !== "submit_diagnosis") {
          conversationSession.toolBudget.seen += 1;
          if (conversationSession.toolBudget.seen > maxToolCalls) {
            suppressedToolCalls.add(toolCallID);
            return;
          }
          inFlightToolCalls += 1;
        }
        toolExecutions.set(toolCallID, {
          id: toolCallID,
          tool: normalizedTool,
          params: typed.args ?? {},
          status: "running",
        });
        addEvent(run, {
          type: "tool.started",
          data: {
            tool_call_id: typed.toolCallId,
            tool: toolName(String(typed.toolName)),
            params: typed.args ?? {},
            status: "running",
            risk: isWriteTool(toolName(String(typed.toolName)), writeTools) ? "high_risk" : "read",
            requires_approval: isWriteTool(toolName(String(typed.toolName)), writeTools),
          },
        });
        return;
      }
      if (typed.type === "tool_execution_end") {
        const toolCallID = String(typed.toolCallId);
        if (suppressedToolCalls.delete(toolCallID)) {
          return;
        }
        const execution = toolExecutions.get(toolCallID);
        if (execution) {
          execution.status = toolExecutionStatus(typed.result, Boolean(typed.isError));
          execution.result = resultSummary(typed.result);
          execution.error = typed.isError ? resultSummary(typed.result) : undefined;
          execution.operationId = operationIDFromResult(typed.result);
        }
        addEvent(run, {
          type: "tool.finished",
          data: {
            tool_call_id: typed.toolCallId,
            tool: toolName(String(typed.toolName)),
            params: typed.args ?? {},
            status: execution?.status ?? (typed.isError ? "failed" : "executed"),
            summary: resultSummary(typed.result),
            error: typed.isError ? resultSummary(typed.result) : "",
            operation_id: execution?.operationId ?? "",
            requires_approval: isWriteTool(toolName(String(typed.toolName)), writeTools),
          },
        });
        if (request.mode === "diagnose" && toolName(String(typed.toolName)) === "submit_diagnosis") {
          if (!typed.isError) {
            const submitted = submittedDiagnosisFromResult(typed.result);
            if (submitted) {
              submittedDiagnosis = submitted;
              session.setActiveToolsByName([]);
            } else {
              submitFailures += 1;
            }
          } else {
            submitFailures += 1;
          }
          if (submitFailures >= 2) {
            diagnosisSubmissionFailed = true;
            session.setActiveToolsByName([]);
          }
          return;
        }
        if (toolName(String(typed.toolName)) !== "submit_diagnosis" && inFlightToolCalls > 0) {
          inFlightToolCalls -= 1;
        }
        if (conversationSession.toolBudget.seen >= maxToolCalls && !toolLimitReached) {
          toolLimitReached = true;
        }
        if (toolLimitReached && inFlightToolCalls === 0 && !toolLimitApplied) {
          toolLimitApplied = true;
          const limitTools = request.mode === "diagnose"
            ? session.getActiveToolNames().filter(
                (name) => toolName(name) === "submit_diagnosis",
              )
            : [];
          session.setActiveToolsByName(limitTools);
        }
        return;
      }
      if (typed.type === "message_end") {
        const text = messageText(typed.message);
        if (text) assistantText = text;
        return;
      }
      if (typed.type === "agent_settled") {
        if (submittedDiagnosis) {
          terminal = true;
          finishRun(run, "completed", {
            type: "run.completed",
            data: {
              message: assistantMessage(request, submittedDiagnosis.summary),
              summary: submittedDiagnosis.summary,
              contract: submittedDiagnosis,
            },
          });
          return;
        }
        if (diagnosisSubmissionFailed) {
          terminal = true;
          finishRun(run, "failed", {
            type: "run.failed",
            data: {
              error: "diagnosis_contract_invalid",
              message: "submit_diagnosis 连续两次校验失败，未写回诊断；请重试一次只读诊断。",
              retryable: false,
            },
          });
          return;
        }
        if (typed.aborted || run.abortRequested) {
          terminal = true;
          finishRun(run, "aborted", { type: "run.aborted", data: { reason: run.abortReason ?? "已按用户请求中止运行" } });
          return;
        }
        const lastAssistant = [...session.messages].reverse().find((message: unknown) => {
          const record = message as Record<string, unknown>;
          return record?.role === "assistant" && record?.stopReason !== "error" && record?.stopReason !== "aborted";
        });
        if (lastAssistant) {
          const settledText = messageText(lastAssistant);
          if (settledText) assistantText = settledText;
        }
        if (request.mode === "research") {
          const contract = researchJsonContract(assistantText);
          if (contract) {
            terminal = true;
            finishRun(run, "completed", {
              type: "run.completed",
              data: {
                message: assistantMessage(request, assistantText),
                summary: contract.summary,
                research_output: contract,
              },
            });
          } else if (!retryRequested) {
            retryRequested = true;
            void (activePrompt ?? Promise.resolve()).then(() => {
              if (terminal) return;
              const retryText = "上一次最终回答不是合法的研究 JSON，或缺少 summary/findings/claim/evidence/knowledge_entry_ids/incident_ids，或没有任何引用。请重新输出且只输出符合契约的 JSON。";
              return session.isStreaming
                ? session.followUp(promptWithLiveContext(request, retryText)).catch((error: unknown) => {
                    logError("research_retry", error);
                  })
                : session.prompt(promptWithLiveContext(request, retryText), { streamingBehavior: "followUp" }).catch((error: unknown) => {
                    logError("research_retry", error);
                  });
            });
          } else {
            terminal = true;
            finishRun(run, "failed", {
              type: "run.failed",
              data: {
                error: "research_contract_invalid",
                message: "研究子运行输出连续两次不是合法 JSON，主诊断将不带研究笔记继续执行。",
                retryable: false,
              },
            });
          }
          return;
        }
        if (request.mode === "diagnose") {
          const contract = jsonContract(assistantText);
          if (contract) {
            terminal = true;
            finishRun(run, "completed", {
              type: "run.completed",
              data: {
                message: assistantMessage(request, assistantText),
                summary: contract.summary,
                contract,
              },
            });
          } else if (!retryRequested) {
            retryRequested = true;
            void (activePrompt ?? Promise.resolve()).then(() => {
              if (terminal) return;
              const retryText = "上一次最终回答不是合法的诊断，请优先调用 submit_diagnosis 提交；若只能输出文本，则只输出符合 {root_causes,remediation,summary} 契约的 JSON，不要再写 steps_taken。";
              return session.isStreaming
                ? session.followUp(promptWithLiveContext(request, retryText)).catch((error: unknown) => {
                    logError("diagnosis_retry", error);
                  })
                : session.prompt(promptWithLiveContext(request, retryText), { streamingBehavior: "followUp" }).catch((error: unknown) => {
                    logError("diagnosis_retry", error);
                  });
            });
          } else {
            terminal = true;
            finishRun(run, "failed", {
              type: "run.failed",
              data: {
                error: "diagnosis_contract_invalid",
                message: "Agent 诊断连续两次未通过格式校验，未写回诊断；可重试一次只读诊断。",
                retryable: false,
              },
            });
          }
          return;
        }
        terminal = true;
        {
          finishRun(run, "completed", {
            type: "run.completed",
            data: {
              message: assistantMessage(request, assistantText),
              summary: assistantText,
            },
          });
        }
      }
    });

    const promptFor = (retryText?: string, canComplete = true): Promise<void> => {
      const promptOptions = session.isStreaming ? { streamingBehavior: "followUp" as const } : undefined;
      const promise = session.prompt(promptWithLiveContext(request, retryText ?? request.prompt), promptOptions).then(() => {
        if (terminal) {
          unsubscribe();
        } else if (canComplete && request.mode === "chat" &&
                   !retryRequested && !run.abortRequested && !toolLimitReached) {
          unsubscribe();
          terminal = true;
          finishRun(run, "completed", {
            type: "run.completed",
            data: {
              message: assistantMessage(request, assistantText),
              summary: assistantText,
            },
          });
        }
      }).catch((error: unknown) => {
        unsubscribe();
        logError("run_prompt", error);
        terminal = true;
        finishRun(run, "failed", {
          type: "run.failed",
          data: { error: error instanceof Error ? error.message : String(error), retryable: true },
        });
      });
      activePrompt = promise;
      run.prompt = promise;
      return promise;
    };
    void promptFor();
  } catch (error) {
    logError("create_session", error);
    finishRun(run, "failed", { type: "run.failed", data: { error: error instanceof Error ? error.message : String(error) } });
  }
}

async function conversationSessionFor(request: RunRequest): Promise<ConversationSession> {
  const modeKey = sessionModeKey(request);
  const existing = sessions.get(request.conversation_id);
  if (existing) {
    if (existing.modeKey !== modeKey) {
      existing.session.dispose();
      sessions.delete(request.conversation_id);
    } else if (existing.tokenExpiresAt !== undefined && Date.now() >= existing.tokenExpiresAt - 30_000) {
      existing.session.dispose();
      sessions.delete(request.conversation_id);
    } else {
      if (existing.mcpToken !== request.mcp_token) {
        existing.refreshMcpServer?.(request);
        existing.mcpToken = request.mcp_token;
      }
      existing.tokenExpiresAt = tokenExpiresAt(request);
      existing.lastUsed = Date.now();
      return existing;
    }
  }
  const created = await createSession(request);
  created.lastUsed = Date.now();
  created.tokenExpiresAt = tokenExpiresAt(request);
  created.modeKey = modeKey;
  created.mcpToken = request.mcp_token;
  sessions.set(request.conversation_id, created);
  return created;
}

function sessionModeKey(request: RunRequest): string {
  return JSON.stringify({
    mode: request.mode,
  });
}

function tokenExpiresAt(request: RunRequest): number | undefined {
  if (!request.mcp_token_expires_at) return undefined;
  const value = Date.parse(request.mcp_token_expires_at);
  return Number.isFinite(value) ? value : undefined;
}

export async function abortRun(runID: string): Promise<void> {
  const run = activeRun(runID);
  if (!run || run.status !== "running") {
    return;
  }
  run.abortRequested = true;
  if (!run.abortReason) run.abortReason = "已按用户请求中止运行";
  if (run.sessionId) {
    const session = sessions.get(run.sessionId);
    await session?.session.abort();
    return;
  }
  finishRun(run, "aborted", { type: "run.aborted", data: { reason: "已请求中止" } });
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

export function validateRunRequest(value: unknown): { ok: true; request: RunRequest } | { ok: false; status: number; code: string; message: string } {
  const result = validateAgentRunRequest(value);
  if (result.ok) return { ok: true, request: result.request };
  return { ok: false, status: 400, code: "invalid_request", message: result.message };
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
