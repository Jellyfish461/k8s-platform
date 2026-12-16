import assert from "node:assert/strict";
import { createServer } from "node:http";
import { EventEmitter } from "node:events";

let llmRequests = 0;
let mcpCalls = 0;
let systemPrompt = "";
let llmMaxTokens;
let diagnosePhase = 0;
let llmPrompt = "";
let unauditedCalls = 0;
let mcpInitializes = 0;
let submitCalls = 0;
const submitAttemptsByMarker = new Map();
let lastMcpAuthorization = "";
let lastLlmMessages = [];
let invalidBoundaryPhase = 0;

function messageContent(message) {
  return JSON.stringify(message?.content ?? "");
}

function readBody(request) {
  return new Promise((resolve, reject) => {
    let data = "";
    request.on("data", (chunk) => {
      data += chunk;
    });
    request.on("end", () => {
      try {
        resolve(JSON.parse(data || "{}"));
      } catch (error) {
        reject(error);
      }
    });
    request.on("error", reject);
  });
}

async function startFakeMcp() {
  const server = createServer(async (request, response) => {
    const authorization = String(request.headers.authorization ?? "");
    lastMcpAuthorization = authorization;
    if (!authorization.startsWith("Bearer ")) {
      response.writeHead(401, { "content-type": "application/json" });
      response.end(JSON.stringify({ error: "unauthorized" }));
      return;
    }
    const rpc = await readBody(request);
    if (rpc.method === "initialize") {
      mcpInitializes += 1;
      response.writeHead(200, {
        "content-type": "application/json",
        "mcp-session-id": "fake-session",
        "mcp-protocol-version": "2025-06-18",
      });
      response.end(JSON.stringify({
        jsonrpc: "2.0",
        id: rpc.id,
        result: {
          protocolVersion: "2025-06-18",
          capabilities: { tools: {} },
          serverInfo: { name: "fake-mcp", version: "test" },
        },
      }));
      return;
    }
    if (rpc.method === "notifications/initialized") {
      response.writeHead(202);
      response.end();
      return;
    }
    if (rpc.method === "tools/list") {
      response.writeHead(200, { "content-type": "application/json" });
      response.end(JSON.stringify({
        jsonrpc: "2.0",
        id: rpc.id,
        result: {
          tools: [{
            name: "slow_probe",
            description: "Always succeeds; used by the boundary test.",
            annotations: { readOnlyHint: true },
            inputSchema: {
              type: "object",
              properties: { probe: { type: "string" } },
              required: ["probe"],
            },
          }, {
            name: "submit_diagnosis",
            description: "Submit one diagnosis result.",
            annotations: { readOnlyHint: true },
            inputSchema: {
              type: "object",
              properties: {
                root_causes: { type: "array" },
                remediation: { type: "array" },
                summary: { type: "string" },
              },
              required: ["root_causes", "remediation", "summary"],
            },
          }],
        },
      }));
      return;
    }
    if (rpc.method === "tools/call") {
      const tool = rpc.params?.name;
      const args = rpc.params?.arguments ?? {};
      if (tool === "submit_diagnosis") {
        submitCalls += 1;
        const marker = ["submit-fail-twice", "submit-correct-once"]
          .find((name) => llmPrompt.includes(name)) ?? "default";
        const attempt = (submitAttemptsByMarker.get(marker) ?? 0) + 1;
        submitAttemptsByMarker.set(marker, attempt);
        let failure = "";
        if (llmPrompt.includes("submit-fail-twice")) {
          failure = "summary 必填";
        } else if (llmPrompt.includes("submit-correct-once") && attempt === 1) {
          failure = "summary 必填";
        }
        response.writeHead(200, { "content-type": "application/json" });
        response.end(JSON.stringify({
          jsonrpc: "2.0",
          id: rpc.id,
          result: failure
            ? {
                content: [{ type: "text", text: `${failure}。正确示例：{"root_causes":[],"remediation":[],"summary":"结论"}` }],
                isError: true,
              }
            : {
                content: [{ type: "text", text: "诊断已提交" }],
                structuredContent: {
                  accepted: true,
                  diagnosis: {
                    root_causes: args.root_causes,
                    remediation: args.remediation,
                    summary: args.summary,
                  },
                },
                isError: false,
              },
        }));
        return;
      }
      mcpCalls += 1;
      if (llmPrompt.includes("audit-filter") && unauditedCalls === 0) {
        unauditedCalls += 1;
        response.writeHead(200, { "content-type": "application/json" });
        response.end(JSON.stringify({
          jsonrpc: "2.0",
          id: rpc.id,
          result: {
            content: [{ type: "text", text: "probe-unaudited" }],
            structuredContent: {},
            isError: false,
          },
        }));
        return;
      }
      response.writeHead(200, { "content-type": "application/json" });
      response.end(JSON.stringify({
        jsonrpc: "2.0",
        id: rpc.id,
        result: {
          content: [{ type: "text", text: `probe-${mcpCalls}` }],
          structuredContent: { operation_id: `op-${mcpCalls}` },
          isError: false,
        },
      }));
      return;
    }
    response.writeHead(200, { "content-type": "application/json" });
    response.end(JSON.stringify({ jsonrpc: "2.0", id: rpc.id ?? null, result: {} }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return { server, url: `http://127.0.0.1:${server.address().port}/mcp` };
}

function chatChunk(delta, finishReason = null) {
  return JSON.stringify({
    id: `chatcmpl-${llmRequests}`,
    object: "chat.completion.chunk",
    created: Math.floor(Date.now() / 1000),
    model: "fake-chat",
    choices: [{ index: 0, delta, finish_reason: finishReason }],
  });
}

async function startFakeLlm() {
  const server = createServer(async (request, response) => {
    llmRequests += 1;
    const body = await readBody(request);
    lastLlmMessages = body.messages ?? [];
    systemPrompt = body.messages?.find((message) => message.role === "system")?.content ?? "";
    llmMaxTokens = body.max_tokens;
    llmPrompt = JSON.stringify(body);
    const prompt = llmPrompt;
    const isResearch = prompt.includes("<mode>research</mode>");
    const offeredTools = new Set(
      (body.tools ?? []).map((tool) => tool?.function?.name).filter(Boolean),
    );
    const hasSlowProbe = offeredTools.has("mcp__platform__slow_probe");
    const hasSubmitDiagnosis = offeredTools.has("mcp__platform__submit_diagnosis");
    const hasToolResult = prompt.includes('"role":"tool"');
    response.writeHead(200, {
      "content-type": "text/event-stream",
      "cache-control": "no-cache",
      connection: "keep-alive",
    });
    if (prompt.includes("timeout-probe")) {
      response.write(`data: ${chatChunk({ role: "assistant", content: "waiting" })}\n\n`);
      const timer = setTimeout(() => {
        response.write(`data: ${chatChunk({}, "stop")}\n\n`);
        response.write("data: [DONE]\n\n");
        response.end();
      }, 5000);
      request.on("close", () => clearTimeout(timer));
      return;
    }
    const parallelToolCalls = prompt.includes("parallel-boundary-probe");
    const invalidBoundaryProbe = prompt.includes("invalid-boundary-probe") && invalidBoundaryPhase === 0;
    if (invalidBoundaryProbe) invalidBoundaryPhase += 1;
    const call = (name, args, index = 0) => ({
      index,
      id: `call_${llmRequests}_${index}`,
      type: "function",
      function: { name, arguments: JSON.stringify(args) },
    });
    const submitDiagnosisCall = () => call("mcp__platform__submit_diagnosis", {
      root_causes: [{
        cause: "submitted diagnosis",
        confidence: 0.9,
        evidence: [{ kind: "resource", summary: "checked workload state" }],
      }],
      remediation: [],
      summary: "submitted diagnosis summary",
    });
    const slowProbeCalls = () => Array.from(
      { length: parallelToolCalls ? 3 : 1 },
      (_, index) => call("mcp__platform__slow_probe", {
        ...(prompt.includes("diagnose-probe") ? { incident_id: "inc-diagnose" } : {}),
        ...(invalidBoundaryProbe ? {} : { probe: "ok" }),
      }, index),
    );
    let toolCalls = [];
    if (hasSubmitDiagnosis && prompt.includes("submit-correct-once")) {
      toolCalls = [submitDiagnosisCall()];
    } else if (hasSubmitDiagnosis && prompt.includes("submit-fail-twice")) {
      toolCalls = [submitDiagnosisCall()];
    } else if (prompt.includes("diagnose-limit-probe")) {
      if (hasSlowProbe) toolCalls = slowProbeCalls();
      else if (hasSubmitDiagnosis) toolCalls = [submitDiagnosisCall()];
    } else if (prompt.includes("diagnose-submit")) {
      if (hasSlowProbe && !hasToolResult) toolCalls = slowProbeCalls();
      else if (hasSubmitDiagnosis) toolCalls = [submitDiagnosisCall()];
    } else if (hasSlowProbe && (prompt.includes("boundary-probe") || prompt.includes("parallel-boundary-probe") ||
      prompt.includes("invalid-boundary-probe"))) {
      toolCalls = slowProbeCalls();
    } else if (hasSlowProbe && prompt.includes("context-scope-change") && !hasToolResult) {
      toolCalls = slowProbeCalls();
    } else if (hasSlowProbe && prompt.includes("diagnose-probe") && !hasToolResult) {
      toolCalls = slowProbeCalls();
    } else if (hasSlowProbe && isResearch) {
      toolCalls = slowProbeCalls();
    }
    if (toolCalls.length > 0) {
      response.write(`data: ${chatChunk({ role: "assistant", tool_calls: toolCalls })}\n\n`);
      response.write(`data: ${chatChunk({}, "tool_calls")}\n\n`);
    } else if (isResearch) {
      const answer = JSON.stringify({
        summary: "research probe passed",
        findings: [{
          claim: "slow probe supports the research finding",
          evidence: "slow_probe completed",
          knowledge_entry_ids: ["kb-probe"],
          incident_ids: ["inc-research"],
        }],
      });
      response.write(`data: ${chatChunk({ role: "assistant", content: answer })}\n\n`);
      response.write(`data: ${chatChunk({}, "stop")}\n\n`);
    } else if (prompt.includes("diagnose-retry")) {
      diagnosePhase += 1;
      const answer = diagnosePhase === 1
        ? "not-json-yet"
        : JSON.stringify({
          root_causes: [{ cause: "invalid probe", confidence: 1, evidence: [] }],
          steps_taken: [{ order: 1, title: "probe", status: "completed" }],
          remediation: [],
          summary: "retry contract passed",
        });
      response.write(`data: ${chatChunk({ role: "assistant", content: answer })}\n\n`);
      response.write(`data: ${chatChunk({}, "stop")}\n\n`);
    } else if (prompt.includes("diagnose-limit-probe")) {
      response.write(`data: ${chatChunk({ role: "assistant", content: JSON.stringify({
        root_causes: [{ cause: "limit finalization", confidence: 0.7, evidence: [] }],
        remediation: [],
        summary: "diagnosis after tool limit",
      }) })}\n\n`);
      response.write(`data: ${chatChunk({}, "stop")}\n\n`);
    } else if (prompt.includes("audit-filter")) {
      response.write(`data: ${chatChunk({ role: "assistant", content: JSON.stringify({
        root_causes: [{ cause: "unaudited probe", confidence: 1, evidence: [] }],
        remediation: [],
        summary: "unaudited tool call filtered",
      }) })}\n\n`);
      response.write(`data: ${chatChunk({}, "stop")}\n\n`);
    } else if (prompt.includes("audit-global")) {
      response.write(`data: ${chatChunk({ role: "assistant", content: JSON.stringify({
        root_causes: [{ cause: "unassociated probe", confidence: 1, evidence: [] }],
        remediation: [],
        summary: "unassociated tool call filtered",
      }) })}\n\n`);
      response.write(`data: ${chatChunk({}, "stop")}\n\n`);
    } else {
      response.write(`data: ${chatChunk({ role: "assistant", content: "hello" })}\n\n`);
      response.write(`data: ${chatChunk({}, "stop")}\n\n`);
    }
    response.write("data: [DONE]\n\n");
    response.end();
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return { server, url: `http://127.0.0.1:${server.address().port}/v1` };
}

function collectEvents() {
  const chunks = [];
  const client = new EventEmitter();
  client.write = (frame) => {
    chunks.push(String(frame));
  };
  client.end = () => {
    client.emit("ended");
  };
  return { client, events: () => chunks };
}

function parseEvents(chunks) {
  return chunks.flatMap((chunk) => chunk.split("\n\n").filter(Boolean).map((frame) => {
    const data = frame.split("\n").find((line) => line.startsWith("data: "));
    const envelope = JSON.parse(data.slice(6));
    return { type: envelope.type, data: envelope.data };
  }));
}

async function waitForTerminal(subscription, label) {
  const deadline = Date.now() + 5000;
  while (Date.now() < deadline) {
    const events = parseEvents(subscription.events());
    const terminal = events.find((event) => event.type.startsWith("run."));
    if (terminal) return { events, terminal };
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  assert.fail(`${label} did not reach a terminal event`);
}

const mcp = await startFakeMcp();
const llm = await startFakeLlm();
process.env.AGENT_LLM_PROVIDER = "fake";
process.env.AGENT_LLM_MODEL = "fake-chat";
process.env.AGENT_LLM_BASE_URL = llm.url;
process.env.AGENT_LLM_API_KEY = "fake-key";
process.env.MCP_PLATFORM_URL = mcp.url;
process.env.AGENT_SESSION_IDLE_TIMEOUT = "5000";
process.env.AGENT_RUN_TIMEOUT = "600";
process.env.AGENT_MAX_TOOL_CALLS = "20";
process.env.AGENT_RESEARCH_MAX_TOOL_CALLS = "8";
process.env.AGENT_RESEARCH_TIMEOUT = "not-a-number";

const runtime = await import("../dist/runtime.js");
assert.deepEqual(
  runtime.runtimeTimeoutSettings({
    AGENT_RUN_TIMEOUT: "not-a-number",
    AGENT_RESEARCH_TIMEOUT: " ",
  }),
  { runTimeoutMs: 180000, researchTimeoutMs: 90000 },
  "invalid timeout values must fall back to finite defaults",
);

try {
  const boundaryRun = {
    run_id: "run-boundary",
    conversation_id: "conv-boundary",
    mode: "chat",
    prompt: "call boundary-probe until stopped",
    user_id: "user-1",
    mcp_token: "session-token",
    context: {
      targets: ["business"],
      namespaces: ["business"],
      page_context: { route: "/incidents/inc-1", page_title: "故障详情" },
      incident: {
        id: "inc-1",
        title: "probe incident",
        status: "diagnosed",
        severity: "critical",
      },
    },
  };
  await runtime.startRun(boundaryRun);
  const boundarySubscription = collectEvents();
  runtime.subscribeRunEvents(boundaryRun.run_id, boundarySubscription.client);
  const boundary = await waitForTerminal(boundarySubscription, "boundary run");
  assert.equal(boundary.terminal.type, "run.completed");
  assert.equal(boundary.terminal.data.summary, "hello");
  assert.equal(boundary.events.filter((event) => event.type === "tool.started").length, 20);
  assert.ok(boundary.events.filter((event) => event.type === "tool.finished").length >= 19);
  assert.ok(mcpCalls >= 19);
  for (const section of ["<role>", "<rules>", "<context>", "<tools>", "<output>"]) {
    assert.ok(systemPrompt.includes(section), `system prompt missing ${section}`);
  }
  assert.doesNotMatch(systemPrompt, /inc-1/, "dynamic context must not be baked into the system prompt");
  const boundaryUser = [...lastLlmMessages].reverse().find((message) => message.role === "user");
  assert.match(messageContent(boundaryUser), /inc-1/, "run context must be injected every turn");
  assert.equal(llmMaxTokens, 8192);

  assert.equal(runtime.sessionCount(), 1);
  assert.equal(runtime.evictIdleSessions(Date.now() + 5000), 1);
  assert.equal(runtime.sessionCount(), 0);
  await runtime.startRun({
    ...boundaryRun,
    run_id: "run-idle-rebuild",
    prompt: "rebuild after idle",
  });
  assert.equal(runtime.sessionCount(), 1);

  await runtime.startRun({
    ...boundaryRun,
    run_id: "run-token-refresh",
    prompt: "token-refresh",
    mcp_token: "refreshed-session-token",
    mcp_token_expires_at: new Date(Date.now() - 1).toISOString(),
  });
  assert.equal(runtime.sessionCount(), 1);

  const stableContextRun = {
    run_id: "run-context-stable-1",
    conversation_id: "conv-context-stable",
    mode: "chat",
    prompt: "context-stable-1",
    user_id: "user-1",
    mcp_token: "session-token",
    scope: { target_id: "tgt-a", namespace: "business" },
    page_context: { route: "/incidents/inc-a", page_title: "故障 A" },
    context: { namespaces: ["business"], targets: [] },
  };
  await runtime.startRun(stableContextRun);
  const stableContextSubscription = collectEvents();
  runtime.subscribeRunEvents(stableContextRun.run_id, stableContextSubscription.client);
  await waitForTerminal(stableContextSubscription, "stable context first run");
  const initializesBeforeContextChange = mcpInitializes;

  const stableContextChanged = {
    ...stableContextRun,
    run_id: "run-context-stable-2",
    prompt: "context-stable-2",
    page_context: { route: "/incidents/inc-b", page_title: "故障 B" },
    context: {
      namespaces: ["business", "middleware"],
      targets: [],
      incident: { id: "inc-b", title: "changed live context" },
    },
  };
  await runtime.startRun(stableContextChanged);
  const contextChangedSubscription = collectEvents();
  runtime.subscribeRunEvents(stableContextChanged.run_id, contextChangedSubscription.client);
  await waitForTerminal(contextChangedSubscription, "stable context changed run");
  assert.ok(
    JSON.stringify(lastLlmMessages).includes("context-stable-1"),
    "live context changes must preserve the existing pi session history",
  );
  assert.equal(
    mcpInitializes,
    initializesBeforeContextChange,
    "live context changes must keep the pi session alive",
  );
  const changedUser = [...lastLlmMessages].reverse().find((message) => message.role === "user");
  assert.match(messageContent(changedUser), /inc-b/, "changed run context must reach the reused session");
  assert.doesNotMatch(systemPrompt, /inc-b/, "reused session system prompt must stay stable");

  const scopeChangedRun = {
    ...stableContextChanged,
    run_id: "run-context-scope-change",
    prompt: "context-scope-change",
    scope: { target_id: "tgt-b", namespace: "business" },
    mcp_token: "session-token-scope-b",
  };
  await runtime.startRun(scopeChangedRun);
  const scopeChangedSubscription = collectEvents();
  runtime.subscribeRunEvents(scopeChangedRun.run_id, scopeChangedSubscription.client);
  await waitForTerminal(scopeChangedSubscription, "scope changed run");
  assert.ok(
    JSON.stringify(lastLlmMessages).includes("context-stable-1"),
    "scope changes must preserve the existing pi session history",
  );
  assert.equal(
    lastMcpAuthorization,
    "Bearer session-token-scope-b",
    "MCP requests must use the refreshed session scope token",
  );
  assert.equal(
    mcpInitializes,
    initializesBeforeContextChange + 1,
    "refreshing the MCP token must reconnect the MCP server",
  );
  const scopeUser = [...lastLlmMessages].reverse().find((message) => message.role === "user");
  assert.match(messageContent(scopeUser), /目标 tgt-b/, "changed scope must reach the reused session");
  assert.doesNotMatch(messageContent(scopeUser), /tgt-a/, "stale scope must not be injected again");

  const timeoutRun = {
    run_id: "run-timeout",
    conversation_id: "conv-timeout",
    mode: "chat",
    prompt: "timeout-probe",
    user_id: "user-1",
    mcp_token: "session-token",
  };
  await runtime.startRun(timeoutRun);
  const timeoutSubscription = collectEvents();
  runtime.subscribeRunEvents(timeoutRun.run_id, timeoutSubscription.client);
  const timeout = await waitForTerminal(timeoutSubscription, "timeout run");
  assert.equal(timeout.terminal.type, "run.aborted");
  assert.match(String(timeout.terminal.data.reason), /3 分钟|自动中止/);

  const diagnoseRun = {
    run_id: "run-diagnose-retry",
    conversation_id: "conv-diagnose-retry",
    mode: "diagnose",
    prompt: "diagnose-probe diagnose-retry",
    user_id: "user-1",
    incident_id: "inc-diagnose",
    mcp_token: "session-token",
  };
  await runtime.startRun(diagnoseRun);
  const diagnoseSubscription = collectEvents();
  runtime.subscribeRunEvents(diagnoseRun.run_id, diagnoseSubscription.client);
  const diagnose = await waitForTerminal(diagnoseSubscription, "diagnose retry run");
  assert.equal(diagnose.terminal.type, "run.completed");
  assert.equal(diagnose.terminal.data.contract.summary, "retry contract passed");
  assert.equal("steps_taken" in diagnose.terminal.data.contract, false);
  assert.equal(diagnose.terminal.data.steps_taken, undefined);

  const submitCallsBefore = submitCalls;
  const diagnoseSubmitRun = {
    run_id: "run-diagnose-submit",
    conversation_id: "conv-diagnose-submit",
    mode: "diagnose",
    prompt: "diagnose-submit",
    user_id: "user-1",
    incident_id: "inc-submit",
    mcp_token: "session-token",
    context: {
      targets: [{ id: "tgt-business", name: "business", kind: "cluster", status: "connected" }],
      remediation_definitions: [{
        id: "restart-and-verify",
        title: "重启并验证",
        description: "滚动重启并验证恢复",
        tool: "restart_workload",
        params: { namespace: "business", workload: "checkout-api" },
        postconditions: [],
      }],
      incident: {
        id: "inc-submit",
        title: "checkout-api CrashLoopBackOff",
        status: "open",
        severity: "critical",
        namespace: "business",
        workload: "checkout-api",
        node: "k8s-worker1",
        signals: [{
          kind: "alert",
          name: "KubePodCrashLooping",
          message: "Pod 正在反复重启",
          labels: { alertname: "ContextLabel" },
          annotations: { summary: "ContextAnnotation" },
        }],
        diagnoses: [{
          id: "diag-existing",
          source: "rules",
          summary: "已有诊断上下文标记",
          root_causes: [],
          remediation: [],
        }],
        changes: [{
          id: "change-1",
          kind: "workload",
          object_kind: "Deployment",
          namespace: "business",
          name: "checkout-api",
          change_type: "updated",
          summary: "最近变更上下文标记",
          occurred_at: "2026-12-16T09:00:00Z",
        }],
        operations: [{
          id: "operation-1",
          tool: "k8s_get",
          status: "succeeded",
          result_summary: "已有操作上下文标记",
          params: { namespace: "business" },
        }],
      },
    },
  };
  await runtime.startRun(diagnoseSubmitRun);
  const submitSubscription = collectEvents();
  runtime.subscribeRunEvents(diagnoseSubmitRun.run_id, submitSubscription.client);
  const submit = await waitForTerminal(submitSubscription, "diagnose submit run");
  assert.equal(submit.terminal.type, "run.completed");
  assert.equal(submit.terminal.data.contract.summary, "submitted diagnosis summary");
  assert.equal(submitCalls - submitCallsBefore, 1);
  assert.ok(submit.events.some((event) => event.type === "tool.started" && event.data.tool === "submit_diagnosis"));
  const submitPrompt = JSON.stringify(lastLlmMessages);
  for (const expected of [
    "ContextLabel",
    "ContextAnnotation",
    "最近变更上下文标记",
    "已有诊断上下文标记",
    "已有操作上下文标记",
    "restart-and-verify",
    "起始对象：对象是 business/checkout-api",
    "停止规则：两个独立证据指向同一对象即停止并输出",
  ]) {
    assert.ok(submitPrompt.includes(expected), `missing diagnosis context: ${expected}`);
  }
  for (const skill of [
    "k8s-tools",
    "observability-tools",
    "middleware-tools",
    "diagnose-crashloop",
    "diagnose-image-pull",
    "diagnose-oom",
    "diagnose-hpa",
    "diagnose-pvc",
    "diagnose-middleware-lag",
    "diagnose-api-errors",
  ]) {
    assert.ok(systemPrompt.includes(skill), `system prompt missing packaged skill: ${skill}`);
  }
  assert.equal(systemPrompt.includes("先调用 list_remediation_definitions"), false);

  const correctionCallsBefore = submitCalls;
  await runtime.startRun({
    run_id: "run-submit-correct-once",
    conversation_id: "conv-submit-correct-once",
    mode: "diagnose",
    prompt: "submit-correct-once",
    user_id: "user-1",
    incident_id: "inc-submit-correct",
    mcp_token: "session-token",
  });
  const correctionSubscription = collectEvents();
  runtime.subscribeRunEvents("run-submit-correct-once", correctionSubscription.client);
  const correction = await waitForTerminal(correctionSubscription, "submit correction run");
  assert.equal(correction.terminal.type, "run.completed");
  assert.equal(submitCalls - correctionCallsBefore, 2);

  const failedSubmitCallsBefore = submitCalls;
  await runtime.startRun({
    run_id: "run-submit-fail-twice",
    conversation_id: "conv-submit-fail-twice",
    mode: "diagnose",
    prompt: "submit-fail-twice",
    user_id: "user-1",
    incident_id: "inc-submit-fail",
    mcp_token: "session-token",
  });
  const failedSubmitSubscription = collectEvents();
  runtime.subscribeRunEvents("run-submit-fail-twice", failedSubmitSubscription.client);
  const failedSubmit = await waitForTerminal(failedSubmitSubscription, "submit failure run");
  assert.equal(failedSubmit.terminal.type, "run.failed");
  assert.equal(failedSubmit.terminal.data.error, "diagnosis_contract_invalid");
  assert.match(String(failedSubmit.terminal.data.message), /连续两次|格式校验/);
  assert.equal(submitCalls - failedSubmitCallsBefore, 2);

  await runtime.startRun({
    ...diagnoseRun,
    run_id: "run-diagnose-audit-filter",
    conversation_id: "conv-diagnose-audit-filter",
    prompt: "diagnose-probe audit-filter",
  });
  const auditSubscription = collectEvents();
  runtime.subscribeRunEvents("run-diagnose-audit-filter", auditSubscription.client);
  const audit = await waitForTerminal(auditSubscription, "diagnose audit-filter run");
  assert.equal(audit.terminal.type, "run.completed");
  assert.equal(audit.terminal.data.steps_taken, undefined);

  await runtime.startRun({
    ...diagnoseRun,
    run_id: "run-diagnose-unassociated",
    conversation_id: "conv-diagnose-unassociated",
    incident_id: "inc-other",
    prompt: "diagnose-probe audit-global",
  });
  const unassociatedSubscription = collectEvents();
  runtime.subscribeRunEvents("run-diagnose-unassociated", unassociatedSubscription.client);
  const unassociated = await waitForTerminal(unassociatedSubscription, "diagnose unassociated run");
  assert.equal(unassociated.terminal.type, "run.completed");
  assert.equal(unassociated.terminal.data.steps_taken, undefined);

  const researchRun = {
    run_id: "run-research",
    conversation_id: "conv-research",
    mode: "research",
    prompt: "research-probe",
    user_id: "user-1",
    incident_id: "inc-research",
    mcp_token: "session-token",
  };
  await runtime.startRun(researchRun);
  const researchSubscription = collectEvents();
  runtime.subscribeRunEvents(researchRun.run_id, researchSubscription.client);
  const research = await waitForTerminal(researchSubscription, "research run");
  assert.equal(research.terminal.type, "run.completed");
  assert.equal(research.terminal.data.research_output.summary, "research probe passed");
  assert.equal(research.terminal.data.research_output.findings.length, 1);
  assert.match(systemPrompt, /<mode>research<\/mode>/);
  assert.match(systemPrompt, /研究子运行/);
  assert.match(systemPrompt, /每次只调用一个只读工具/);
  assert.match(systemPrompt, /建议总工具调用控制在 6 次以内（硬上限 8 次）/);
  assert.match(systemPrompt, /知识库与故障史/);

  const diagnoseLimitMcpBefore = mcpCalls;
  const diagnoseLimitRun = {
    run_id: "run-diagnose-limit",
    conversation_id: "conv-diagnose-limit",
    mode: "diagnose",
    prompt: "diagnose-limit-probe",
    user_id: "user-1",
    incident_id: "inc-limit",
    mcp_token: "session-token",
  };
  await runtime.startRun(diagnoseLimitRun);
  const diagnoseLimitSubscription = collectEvents();
  runtime.subscribeRunEvents(diagnoseLimitRun.run_id, diagnoseLimitSubscription.client);
  const diagnoseLimit = await waitForTerminal(diagnoseLimitSubscription, "diagnose limit run");
  assert.equal(diagnoseLimit.terminal.type, "run.completed");
  assert.equal(diagnoseLimit.terminal.data.contract.summary, "submitted diagnosis summary");
  assert.equal(
    diagnoseLimit.events.filter((event) =>
      event.type === "tool.started" && event.data.tool !== "submit_diagnosis").length,
    20,
  );
  assert.equal(
    diagnoseLimit.events.filter((event) =>
      event.type === "tool.started" && event.data.tool === "submit_diagnosis").length,
    1,
  );
  assert.equal(mcpCalls - diagnoseLimitMcpBefore, 20);
  assert.equal(diagnoseLimit.events.filter((event) => event.type === "run.aborted").length, 0);

  const parallelMcpBefore = mcpCalls;
  const parallelLimitRun = {
    run_id: "run-parallel-limit",
    conversation_id: "conv-parallel-limit",
    mode: "chat",
    prompt: "parallel-boundary-probe",
    user_id: "user-1",
    mcp_token: "session-token",
  };
  await runtime.startRun(parallelLimitRun);
  const parallelLimitSubscription = collectEvents();
  runtime.subscribeRunEvents(parallelLimitRun.run_id, parallelLimitSubscription.client);
  const parallelLimit = await waitForTerminal(parallelLimitSubscription, "parallel limit run");
  assert.equal(parallelLimit.terminal.type, "run.completed");
  assert.equal(parallelLimit.events.filter((event) => event.type === "tool.started").length, 20);
  assert.equal(mcpCalls - parallelMcpBefore, 20);
  const finishedToolCalls = new Map(
    parallelLimit.events
      .filter((event) => event.type === "tool.finished")
      .map((event) => [event.data.tool_call_id, event.data.status]),
  );
  for (const started of parallelLimit.events.filter((event) => event.type === "tool.started")) {
    assert.equal(
      finishedToolCalls.get(started.data.tool_call_id),
      "executed",
      `in-flight tool ${started.data.tool_call_id} was not allowed to finish`,
    );
  }

  const invalidMcpBefore = mcpCalls;
  const invalidLimitRun = {
    run_id: "run-invalid-limit",
    conversation_id: "conv-invalid-limit",
    mode: "chat",
    prompt: "invalid-boundary-probe",
    user_id: "user-1",
    mcp_token: "session-token",
  };
  await runtime.startRun(invalidLimitRun);
  const invalidLimitSubscription = collectEvents();
  runtime.subscribeRunEvents(invalidLimitRun.run_id, invalidLimitSubscription.client);
  const invalidLimit = await waitForTerminal(invalidLimitSubscription, "invalid argument limit run");
  assert.equal(invalidLimit.terminal.type, "run.completed");
  assert.equal(invalidLimit.events.filter((event) => event.type === "tool.started").length, 20);
  assert.ok(mcpCalls - invalidMcpBefore <= 20);

  console.log("runtime fake-LLM boundary tests passed");
} finally {
  llm.server.close();
  mcp.server.close();
}
