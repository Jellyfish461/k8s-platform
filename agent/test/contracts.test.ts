import assert from "node:assert/strict";

import { DEFAULT_COMPACTION_SETTINGS, shouldCompact } from "@earendil-works/pi-coding-agent";

import { validateAgentRunRequest } from "../src/api/generated/contracts.js";
import { COMPACTION_SETTINGS, jsonContract, normalizeLLMBaseURL, researchJsonContract } from "../src/runtime.js";

const validRequest = {
  run_id: "run-contract",
  conversation_id: "conv-contract",
  mode: "chat",
  prompt: "检查 checkout-api",
  user_id: "user-1",
  user_role: "admin",
  incident_id: "inc-1",
  page_context: { route: "/incidents/inc-1", page_title: "故障详情" },
  context: {
    targets: [{ id: "tgt-business", name: "business", kind: "cluster", status: "connected" }],
    namespaces: ["business"],
    incident: {
      id: "inc-1",
      title: "checkout-api CrashLoopBackOff",
      status: "open",
      severity: "critical",
      namespace: "business",
      workload: "checkout-api",
      node: "k8s-worker1",
      summary: "12 次重启",
      signals: [{ kind: "alert", message: "CrashLoopBackOff" }],
      rule_diagnosis: { summary: "配置引用缺失" },
      timeline: [{ title: "告警触发" }],
      knowledge_refs: [{ ref: "kb-sop-crashloop", body: "先检查 envFrom" }],
    },
    page_context: { route: "/incidents/inc-1", page_title: "故障详情" },
  },
  mcp_token: "mcp-token",
  mcp_token_expires_at: "2026-12-12T10:00:00Z",
  previous: [{ role: "user", content: "上一轮问题" }],
};

assert.equal(validateAgentRunRequest(validRequest).ok, true);
assert.equal(validateAgentRunRequest({ ...validRequest, mode: "research" }).ok, true);
assert.deepEqual(COMPACTION_SETTINGS, DEFAULT_COMPACTION_SETTINGS);
const contextWindow = 200_000;
assert.equal(
  shouldCompact(contextWindow - COMPACTION_SETTINGS.reserveTokens - 1, contextWindow, COMPACTION_SETTINGS),
  false,
);
assert.equal(
  shouldCompact(contextWindow - COMPACTION_SETTINGS.reserveTokens + 1, contextWindow, COMPACTION_SETTINGS),
  true,
);

assert.equal(normalizeLLMBaseURL(), "https://api.deepseek.com/v1");
assert.equal(normalizeLLMBaseURL("https://llm.example.invalid"), "https://llm.example.invalid/v1");
assert.equal(normalizeLLMBaseURL("https://llm.example.invalid/"), "https://llm.example.invalid/v1");
assert.equal(normalizeLLMBaseURL("https://llm.example.invalid/v1/"), "https://llm.example.invalid/v1");

const validContract = {
  root_causes: [{ cause: "synthetic signal", confidence: 0.8, evidence: [] }],
  remediation: [],
  summary: "诊断契约可从说明文字中恢复",
};
assert.deepEqual(
  jsonContract(`结论已${JSON.stringify(validContract)}`),
  validContract,
);
assert.deepEqual(
  jsonContract(JSON.stringify({
    ...validContract,
    steps_taken: [{ order: 1, title: "模型不应复述的步骤", status: "completed" }],
  })),
  validContract,
);
const stringEvidenceContract = {
  ...validContract,
  root_causes: [{
    cause: "synthetic signal",
    confidence: 0.8,
    evidence: ["Pod 状态为 CrashLoopBackOff", { kind: "event", summary: "BackOff 事件" }],
  }],
};
assert.deepEqual(jsonContract(JSON.stringify(stringEvidenceContract)), {
  ...validContract,
  root_causes: [{
    cause: "synthetic signal",
    confidence: 0.8,
    evidence: [
      { kind: "resource", summary: "Pod 状态为 CrashLoopBackOff" },
      { kind: "event", summary: "BackOff 事件" },
    ],
  }],
});
assert.deepEqual(
  jsonContract(`结论 \`\`\`json\n${JSON.stringify(validContract)}\n\`\`\``),
  validContract,
);
assert.equal(jsonContract("not json"), undefined);
assert.equal(
  jsonContract(`结论 ${JSON.stringify({ summary: "", root_causes: [], remediation: [] })}`),
  undefined,
);

const validResearch = {
  summary: "Redis 连接拒绝与副本链路断开相关",
  findings: [{
    claim: "先检查副本链路",
    evidence: "故障信号显示 replication link down",
    knowledge_entry_ids: ["kb-redis-sop"],
    incident_ids: ["inc-1"],
  }],
};
assert.deepEqual(researchJsonContract(`研究 ${JSON.stringify(validResearch)}`), validResearch);
assert.equal(
  researchJsonContract(JSON.stringify({
    summary: "无引用",
    findings: [{
      claim: "结论",
      evidence: "证据",
      knowledge_entry_ids: [],
      incident_ids: [],
    }],
  })),
  undefined,
);
assert.equal(
  researchJsonContract(JSON.stringify({ summary: "没有发现", findings: [] })),
  undefined,
);
assert.equal(
  researchJsonContract(JSON.stringify({
    summary: "缺少证据",
    findings: [{
      claim: "结论",
      knowledge_entry_ids: ["kb-redis-sop"],
      incident_ids: ["inc-1"],
    }],
  })),
  undefined,
);

const cases = [
  { path: "run_id" },
  { path: "conversation_id" },
  { path: "mode" },
  { path: "prompt" },
  { path: "user_id" },
  { path: "mcp_token" },
] as const;

for (const { path } of cases) {
  const request = structuredClone(validRequest) as Record<string, unknown>;
  delete request[path];
  const result = validateAgentRunRequest(request);
  assert.equal(result.ok, false);
  assert.ok(result.ok === false && result.message.includes(`request.${path} is required`));
}

const invalidCases = [
  {
    name: "mode enum",
    request: { ...validRequest, mode: "inspect" },
    expected: "request.mode must be one of chat, diagnose, research",
  },
  {
    name: "empty prompt",
    request: { ...validRequest, prompt: "" },
    expected: "request.prompt must be at least 1 characters",
  },
  {
    name: "unknown top-level field",
    request: { ...validRequest, internal_flag: true },
    expected: "request.internal_flag is unknown",
  },
  {
    name: "unknown context field",
    request: {
      ...validRequest,
      context: { ...validRequest.context, hidden_token: "value" },
    },
    expected: "request.context.hidden_token is unknown",
  },
] as const;

for (const { name, request, expected } of invalidCases) {
  const result = validateAgentRunRequest(request);
  assert.equal(result.ok, false, name);
  assert.ok(result.ok === false && result.message.includes(expected), name);
}

console.log("agent run request contract table tests passed");
