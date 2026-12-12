import { delay, http, HttpResponse, passthrough, type RequestHandler } from "msw";

import {
  isProtectedNamespace,
  getOperation,
  type MockHandlerOperationId,
  type OperationId,
} from "@/api/generated/operations";
import type {
  AgentRun,
  Conversation,
  CreateOperationRequest,
  CreateRunRequest,
  Incident,
  KnowledgeEntry,
  Message,
  Operation,
  Target,
  TargetWrite,
  User,
  CreateUserRequest,
  ResetPasswordRequest,
} from "@/api/types";
import { readMockSettingsForWorker, type MockDataState } from "@/api/mock/MockProvider";
import {
  demoConversations,
  demoInspectionReports,
  demoIncidents,
  demoKnowledgeEntries,
  demoLogs,
  demoMainSignals,
  demoMessages,
  demoMetrics,
  demoOperations,
  demoPendingOperationId,
  demoRuns,
  demoTargetStatuses,
  demoTargets,
  demoUsers,
  getIncidentDetail,
  nextId,
} from "@/api/mock/data";

type Gate = Response | undefined;

interface RequestState {
  mode: MockDataState;
}

export const mockRunContexts = new Map<string, CreateRunRequest>();
const mockUserPasswords = new Map<string, string>();

function currentSettings(): { disabled: OperationId[]; mode: MockDataState } {
  const settings = readMockSettingsForWorker();
  return {
    disabled: settings.disabled,
    mode: settings.state,
  };
}

function error(status: number, code: string, message: string) {
  return HttpResponse.json({ error: { code, message } }, { status });
}

async function gate(
  operationId: OperationId,
  auth = false,
): Promise<Gate> {
  const settings = currentSettings();
  if (settings.disabled.includes(operationId)) return passthrough();
  if (auth) return undefined;
  if (settings.mode === "loading") await delay(3200);
  if (settings.mode === "error") {
    return error(
      503,
      "backend_unavailable",
      "Mock 演示错误态：真实后端尚未就绪，请稍后重试。",
    );
  }
  return undefined;
}

function state(operationId: OperationId): RequestState {
  const settings = currentSettings();
  return {
    mode: settings.disabled.includes(operationId) ? "normal" : settings.mode,
  };
}

function page<T>(
  items: T[],
  pageNumber = 1,
  pageSize = 20,
  extra: Record<string, unknown> = {},
) {
  const safePage = Math.max(1, pageNumber);
  const start = (safePage - 1) * pageSize;
  return {
    items: items.slice(start, start + pageSize),
    total: items.length,
    page: safePage,
    page_size: pageSize,
    ...extra,
  };
}

function readUser(request: Request): User | undefined {
  const header = request.headers.get("authorization");
  const token = header?.startsWith("Bearer ") ? header.slice(7) : "";
  if (token.startsWith("mock-")) {
    return demoUsers.find((user) => user.id === token.slice("mock-".length));
  }
  return userFromJWT(token);
}

function userFromJWT(token: string): User | undefined {
  const parts = token.split(".");
  if (parts.length !== 3) return undefined;
  try {
    const normalized = parts[1].replace(/-/g, "+").replace(/_/g, "/");
    const padded = normalized.padEnd(
      Math.ceil(normalized.length / 4) * 4,
      "=",
    );
    const bytes = Uint8Array.from(atob(padded), (char) => char.charCodeAt(0));
    const payload = JSON.parse(new TextDecoder().decode(bytes)) as {
      sub?: string;
      email?: string;
      name?: string;
      role?: User["role"];
    };
    if (!payload.sub || !payload.role) return undefined;
    return {
      id: payload.sub,
      email: payload.email ?? "",
      display_name: payload.name ?? "",
      role: payload.role,
      created_at: new Date(0).toISOString(),
    };
  } catch {
    return undefined;
  }
}

function unauthorized() {
  return error(401, "unauthorized", "登录已过期，请重新登录。");
}

function forbidden(message = "当前角色没有此操作权限。") {
  return error(403, "forbidden", message);
}

function requireUser(request: Request): User | Response {
  const user = readUser(request);
  return user ?? unauthorized();
}

function isResponse(value: unknown): value is Response {
  return value instanceof Response;
}

function userSummary(user: User) {
  return {
    id: user.id,
    display_name: user.display_name,
    email: user.email,
    role: user.role,
  };
}

function updateMessageToolCall(
  operationId: string,
  status: "executed" | "rejected",
  summary: string,
) {
  for (const messages of Object.values(demoMessages)) {
    for (const message of messages) {
      for (const call of message.tool_calls ?? []) {
        if (call.operation_id === operationId) {
          call.status = status;
          call.result_summary = summary;
          call.finished_at = new Date().toISOString();
        }
      }
    }
  }
}

function filterIncidents(url: URL): Incident[] {
  const status = url.searchParams.getAll("status");
  const severity = url.searchParams.getAll("severity");
  const namespaces = url.searchParams.getAll("namespace");
  const workloads = url.searchParams.getAll("workload");
  const nodes = url.searchParams.getAll("node");
  const kinds = url.searchParams.getAll("signal_kind");
  const sources = url.searchParams.getAll("source");
  const tags = url.searchParams.getAll("root_cause_tag");
  const targetId = url.searchParams.get("target_id");
  const from = url.searchParams.get("from");
  const to = url.searchParams.get("to");
  const query = (url.searchParams.get("q") ?? "").toLowerCase();
  const sort = url.searchParams.get("sort") ?? "opened_at_desc";

  const filtered = demoIncidents.filter((incident) => {
    if (status.length && !status.includes(incident.status)) return false;
    if (severity.length && !severity.includes(incident.severity)) return false;
    if (namespaces.length && !namespaces.includes(incident.namespace ?? "")) {
      return false;
    }
    if (workloads.length && !workloads.includes(incident.workload ?? "")) {
      return false;
    }
    if (nodes.length && !nodes.includes(incident.node ?? "")) return false;
    if (targetId && incident.target_id !== targetId) return false;
    if (tags.length && !incident.root_cause_tags.some((tag) => tags.includes(tag))) {
      return false;
    }
    const signals = incidentSignals(incident.id);
    if (kinds.length && !signals.some((signal) => kinds.includes(signal.kind))) {
      return false;
    }
    if (
      sources.length &&
      !signals.some((signal) => sources.includes(signal.source))
    ) {
      return false;
    }
    if (from && incident.opened_at < from) return false;
    if (to && incident.opened_at > to) return false;
    if (query) {
      const haystack =
        `${incident.id} ${incident.title} ${incident.namespace} ${incident.workload} ${incident.summary ?? ""} ${incident.root_cause_tags.join(" ")}`.toLowerCase();
      if (!haystack.includes(query)) return false;
    }
    return true;
  });

  return filtered.sort((a, b) => {
    if (sort === "opened_at_asc") return a.opened_at.localeCompare(b.opened_at);
    if (sort === "severity_desc") {
      const rank = { critical: 3, warning: 2, info: 1 };
      return rank[b.severity] - rank[a.severity];
    }
    if (sort === "last_signal_at_desc") {
      return b.last_signal_at.localeCompare(a.last_signal_at);
    }
    return b.opened_at.localeCompare(a.opened_at);
  });
}

function incidentSignals(incidentId: string) {
  if (incidentId === "inc-20261208-0042") return demoMainSignals;
  return [];
}

export function incidentCounts() {
  const base = {
    total: demoIncidents.length,
    open: 0,
    diagnosed: 0,
    closed: 0,
    critical: 0,
    warning: 0,
    info: 0,
  };
  for (const incident of demoIncidents) {
    base[incident.status] += 1;
    base[incident.severity] += 1;
  }
  return base;
}

export const handlers = [
  http.get("*/healthz", async () => {
    const result = await gate("healthz", true);
    if (result) return result;
    return HttpResponse.json({
      status: "ok",
      service: "platform",
      mode: "mock",
      version: "0.1.0",
    });
  }),

  http.get("*/api/v1/auth/bootstrap", async () => {
    const result = await gate("getAuthBootstrap", true);
    if (result) return result;
    return HttpResponse.json({
      initialized: demoUsers.length > 0,
      registration_open: true,
      first_registration_admin: demoUsers.length === 0,
      registration_default_role: "viewer",
    });
  }),

  http.post("*/api/v1/auth/register", async ({ request }) => {
    const result = await gate("register", true);
    if (result) return result;
    const body = (await request.json()) as CreateUserRequest;
    const email = body.email?.trim().toLowerCase();
    if (
      !email ||
      !body.password ||
      body.password.length < 10 ||
      demoUsers.some((candidate) => candidate.email.toLowerCase() === email)
    ) {
      return error(409, "email_taken", "该邮箱已注册。");
    }
    const displayName = body.display_name?.trim() || email.split("@")[0];
    const user: User = {
      id: nextId("usr"),
      email,
      display_name: displayName,
      role: "viewer",
      created_at: new Date().toISOString(),
    };
    demoUsers.push(user);
    mockUserPasswords.set(user.id, body.password);
    return HttpResponse.json(
      {
        token: `mock-${user.id}`,
        expires_at: new Date(Date.now() + 8 * 60 * 60 * 1000).toISOString(),
        user,
      },
      { status: 201 },
    );
  }),

  http.post("*/api/v1/auth/login", async ({ request }) => {
    const result = await gate("login", true);
    if (result) return result;
    const body = (await request.json()) as { email?: string; password?: string };
    const user = demoUsers.find(
      (candidate) =>
        candidate.email === body.email &&
        (body.password === "demo-pass" ||
          (candidate.id && mockUserPasswords.get(candidate.id) === body.password)),
    );
    if (!user) {
      return error(401, "invalid_credentials", "邮箱或密码不正确。");
    }
    return HttpResponse.json({
      token: `mock-${user.id}`,
      expires_at: new Date(Date.now() + 8 * 60 * 60 * 1000).toISOString(),
      user,
    });
  }),

  http.get("*/api/v1/auth/me", async ({ request }) => {
    const result = await gate("getCurrentUser", true);
    if (result) return result;
    const user = readUser(request);
    return user ? HttpResponse.json(user) : unauthorized();
  }),

  http.post("*/api/v1/auth/logout", async () => {
    const result = await gate("logout", true);
    if (result) return result;
    return new HttpResponse(null, { status: 204 });
  }),

  http.get("*/api/v1/users", async ({ request }) => {
    const result = await gate("listUsers");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (user.role !== "admin") return forbidden();
    return HttpResponse.json(page(demoUsers, 1, 50));
  }),

  http.post("*/api/v1/users", async ({ request }) => {
    const result = await gate("createUser");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (user.role !== "admin") return forbidden();
    const body = (await request.json()) as CreateUserRequest;
    const email = body.email?.trim().toLowerCase();
    const displayName = body.display_name?.trim();
    if (
      !email ||
      !displayName ||
      displayName.length > 80 ||
      !body.password ||
      body.password.length < 10 ||
      !["admin", "approver", "viewer"].includes(body.role)
    ) {
      return error(400, "invalid_request", "请输入成员邮箱、显示名、口令和角色。");
    }
    if (demoUsers.some((candidate) => candidate.email.toLowerCase() === email)) {
      return error(409, "email_taken", "该邮箱已注册。");
    }
    const created: User = {
      id: nextId("usr"),
      email,
      display_name: displayName,
      role: body.role,
      created_at: new Date().toISOString(),
    };
    demoUsers.push(created);
    mockUserPasswords.set(created.id, body.password);
    return HttpResponse.json(created, { status: 201 });
  }),

  http.patch("*/api/v1/users/:userId/role", async ({ request, params }) => {
    const result = await gate("updateUserRole");
    if (result) return result;
    const current = requireUser(request);
    if (isResponse(current)) return current;
    if (current.role !== "admin") return forbidden();
    const body = (await request.json()) as { role?: User["role"] };
    const target = demoUsers.find((candidate) => candidate.id === params.userId);
    if (!target) return error(404, "not_found", "用户不存在。");
    if (!["admin", "approver", "viewer"].includes(body.role ?? "")) {
      return error(400, "invalid_request", "角色取值不合法。");
    }
    if (
      target.role === "admin" &&
      body.role !== "admin" &&
      demoUsers.filter((candidate) => candidate.role === "admin").length === 1
    ) {
      return error(409, "last_admin", "至少需要保留一名管理员。");
    }
    target.role = body.role!;
    return HttpResponse.json(target);
  }),

  http.post("*/api/v1/users/:userId/password", async ({ request, params }) => {
    const result = await gate("resetUserPassword");
    if (result) return result;
    const current = requireUser(request);
    if (isResponse(current)) return current;
    if (current.role !== "admin") return forbidden();
    const body = (await request.json()) as ResetPasswordRequest;
    if (!body.password || body.password.length < 10) {
      return error(400, "invalid_request", "新口令至少 10 位。");
    }
    const target = demoUsers.find((candidate) => candidate.id === params.userId);
    if (!target) return error(404, "not_found", "用户不存在。");
    mockUserPasswords.set(target.id, body.password);
    return HttpResponse.json(target);
  }),

  http.get("*/api/v1/incidents", async ({ request }) => {
    const result = await gate("listIncidents");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const url = new URL(request.url);
    if (state("listIncidents").mode === "empty") {
      return HttpResponse.json(
        page([], 1, Number(url.searchParams.get("page_size") ?? 20), {
          counts: incidentCounts(),
        }),
      );
    }
    const items = filterIncidents(url);
    return HttpResponse.json(
      page(
        items,
        Number(url.searchParams.get("page") ?? 1),
        Number(url.searchParams.get("page_size") ?? 20),
        { counts: incidentCounts() },
      ),
    );
  }),

  http.get("*/api/v1/incidents/:incidentId", async ({ request, params }) => {
    const result = await gate("getIncident");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const detail = getIncidentDetail(
      String(params.incidentId),
      state("getIncident").mode === "empty",
    );
    return detail
      ? HttpResponse.json(detail)
      : error(404, "not_found", "故障不存在。");
  }),

  http.post(
    "*/api/v1/incidents/:incidentId/close",
    async ({ request, params }) => {
      const result = await gate("closeIncident");
      if (result) return result;
      const user = requireUser(request);
      if (isResponse(user)) return user;
      if (user.role === "viewer") return forbidden();
      const incident = demoIncidents.find(
        (item) => item.id === String(params.incidentId),
      );
      if (!incident) return error(404, "not_found", "故障不存在。");
      const body = (await request.json()) as { conclusion?: string };
      if (!body.conclusion?.trim()) {
        return error(400, "invalid_request", "手动关闭必须填写结论。");
      }
      incident.status = "closed";
      incident.closed_at = new Date().toISOString();
      incident.closed_by = userSummary(user);
      incident.resolution = body.conclusion.trim();
      return HttpResponse.json(incident);
    },
  ),

  http.post(
    "*/api/v1/incidents/:incidentId/case-draft",
    async ({ request, params }) => {
      const result = await gate("createIncidentCaseDraft");
      if (result) return result;
      const user = requireUser(request);
      if (isResponse(user)) return user;
      if (user.role === "viewer") return forbidden();
      const incident = demoIncidents.find(
        (item) => item.id === String(params.incidentId),
      );
      if (!incident) return error(404, "not_found", "故障不存在。");
      if (incident.status !== "closed") {
        return error(409, "incident_not_closed", "故障尚未关闭，不能沉淀案例。");
      }
      const body = (await request.json()) as { title?: string };
      const entry: KnowledgeEntry = {
        id: nextId("kb-case"),
        type: "case",
        title: body.title ?? `案例：${incident.title}`,
        summary: incident.summary ?? incident.resolution ?? "",
        body: `# ${incident.title}\n\n## 结论\n\n${incident.resolution ?? "待补充"}\n\n## 时间线\n\n- ${incident.opened_at}\n- ${incident.closed_at}\n`,
        tags: ["case", ...incident.root_cause_tags],
        incident_ref: incident.id,
        status: "draft",
        embedding_status: "pending",
        created_by: userSummary(user),
        created_at: new Date().toISOString(),
        updated_at: new Date().toISOString(),
      };
      demoKnowledgeEntries.unshift(entry);
      return HttpResponse.json(entry, { status: 201 });
    },
  ),

  http.post(
    "*/api/v1/incidents/:incidentId/diagnoses",
    async ({ request, params }) => {
      const result = await gate("createDiagnosis");
      if (result) return result;
      const user = requireUser(request);
      if (isResponse(user)) return user;
      const detail = getIncidentDetail(String(params.incidentId));
      if (!detail) return error(404, "not_found", "故障不存在。");
      const body = (await request.json()) as Record<string, unknown>;
      const diagnosis = {
        id: nextId("diag"),
        incident_id: String(params.incidentId),
        created_at: new Date().toISOString(),
        ...body,
      };
      return HttpResponse.json(diagnosis, { status: 201 });
    },
  ),

  http.get(
    "*/api/v1/incidents/:incidentId/logs",
    async ({ request, params }) => {
      const result = await gate("getIncidentLogs");
      if (result) return result;
      const user = requireUser(request);
      if (isResponse(user)) return user;
      const detail = getIncidentDetail(String(params.incidentId));
      if (!detail) return error(404, "not_found", "故障不存在。");
      if (state("getIncidentLogs").mode === "empty") {
        return HttpResponse.json({
          ...demoLogs,
          entries: [],
          message: "当前时间窗没有匹配日志。",
        });
      }
      return HttpResponse.json(demoLogs);
    },
  ),

  http.get(
    "*/api/v1/incidents/:incidentId/metrics",
    async ({ request, params }) => {
      const result = await gate("getIncidentMetrics");
      if (result) return result;
      const user = requireUser(request);
      if (isResponse(user)) return user;
      const detail = getIncidentDetail(String(params.incidentId));
      if (!detail) return error(404, "not_found", "故障不存在。");
      if (state("getIncidentMetrics").mode === "empty") {
        return HttpResponse.json({
          ...demoMetrics,
          series: [],
          message: "当前时间窗没有指标数据。",
        });
      }
      return HttpResponse.json(demoMetrics);
    },
  ),

  http.get("*/api/v1/signals", async ({ request }) => {
    const result = await gate("listSignals");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const url = new URL(request.url);
    const incidentId = url.searchParams.get("incident_id");
    const signals = incidentId ? incidentSignals(incidentId) : [];
    return HttpResponse.json(page(signals, 1, 100));
  }),

  http.get("*/api/v1/targets", async ({ request }) => {
    const result = await gate("listTargets");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const url = new URL(request.url);
    if (state("listTargets").mode === "empty") {
      return HttpResponse.json(page([]));
    }
    let items = [...demoTargets];
    const kind = url.searchParams.get("kind");
    const type = url.searchParams.get("middleware_type");
    const status = url.searchParams.get("status");
    if (kind) items = items.filter((target) => target.kind === kind);
    if (type) items = items.filter((target) => target.type === type);
    if (status) items = items.filter((target) => target.status === status);
    return HttpResponse.json(page(items, 1, 50));
  }),

  http.post("*/api/v1/targets", async ({ request }) => {
    const result = await gate("createTarget");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (user.role !== "admin") return forbidden();
    const body = (await request.json()) as TargetWrite;
    const target: Target = {
      id: nextId("tgt"),
      name: body.name,
      kind: body.kind,
      type: body.type,
      address: body.address,
      port: body.port,
      secret_ref: body.secret_ref,
      kubeconfig_path: body.kubeconfig_path,
      prometheus_url: body.prometheus_url,
      loki_url: body.loki_url,
      status: "unknown",
      last_checked_at: undefined,
      labels: body.labels,
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    };
    demoTargets.push(target);
    return HttpResponse.json(target, { status: 201 });
  }),

  http.get("*/api/v1/targets/:targetId", async ({ request, params }) => {
    const result = await gate("getTarget");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const target = demoTargets.find((item) => item.id === String(params.targetId));
    return target
      ? HttpResponse.json(target)
      : error(404, "not_found", "目标不存在。");
  }),

  http.patch("*/api/v1/targets/:targetId", async ({ request, params }) => {
    const result = await gate("updateTarget");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (user.role !== "admin") return forbidden();
    const target = demoTargets.find((item) => item.id === String(params.targetId));
    if (!target) return error(404, "not_found", "目标不存在。");
    const body = (await request.json()) as TargetWrite;
    Object.assign(target, body, { updated_at: new Date().toISOString() });
    return HttpResponse.json(target);
  }),

  http.delete("*/api/v1/targets/:targetId", async ({ request, params }) => {
    const result = await gate("deleteTarget");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (user.role !== "admin") return forbidden();
    const index = demoTargets.findIndex(
      (item) => item.id === String(params.targetId),
    );
    if (index < 0) return error(404, "not_found", "目标不存在。");
    demoTargets.splice(index, 1);
    return new HttpResponse(null, { status: 204 });
  }),

  http.post(
    "*/api/v1/targets/:targetId/test-connection",
    async ({ request, params }) => {
      const result = await gate("testTargetConnection");
      if (result) return result;
      const user = requireUser(request);
      if (isResponse(user)) return user;
      const target = demoTargets.find(
        (item) => item.id === String(params.targetId),
      );
      if (!target) return error(404, "not_found", "目标不存在。");
      target.status = target.type === "kafka" ? "degraded" : "connected";
      target.last_checked_at = new Date().toISOString();
      return HttpResponse.json({
        target_id: target.id,
        ok: target.status === "connected",
        status: target.status,
        checked_at: target.last_checked_at,
        latency_ms: target.type === "kafka" ? 2014 : 18,
        message:
          target.status === "connected"
            ? "连接测试通过"
            : "连接成功，但采集器延迟超过阈值",
      });
    },
  ),

  http.get(
    "*/api/v1/targets/:targetId/status",
    async ({ request, params }) => {
      const result = await gate("getTargetStatus");
      if (result) return result;
      const user = requireUser(request);
      if (isResponse(user)) return user;
      const status = demoTargetStatuses[String(params.targetId)];
      return status
        ? HttpResponse.json(status)
        : error(404, "not_found", "目标状态不存在。");
    },
  ),

  http.get("*/api/v1/operations", async ({ request }) => {
    const result = await gate("listOperations");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const url = new URL(request.url);
    const statuses = url.searchParams.getAll("status");
    const tool = url.searchParams.get("tool");
    const incidentId = url.searchParams.get("incident_id");
    let items = [...demoOperations];
    if (statuses.length) {
      items = items.filter((item) => statuses.includes(item.status));
    }
    if (tool) items = items.filter((item) => item.tool === tool);
    if (incidentId) {
      items = items.filter((item) => item.incident_id === incidentId);
    }
    return HttpResponse.json(page(items, 1, 50));
  }),

  http.get("*/api/v1/operations/:operationId", async ({ request, params }) => {
    const result = await gate("getOperation");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const operation = demoOperations.find(
      (item) => item.id === String(params.operationId),
    );
    return operation
      ? HttpResponse.json(operation)
      : error(404, "not_found", "操作不存在。");
  }),

  http.post("*/api/v1/operations/remediation", async ({ request }) => {
    const result = await gate("createRemediationOperation");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (user.role === "viewer") return forbidden();
    const body = (await request.json()) as CreateOperationRequest;
    if (isProtectedNamespace(String(body.params.namespace ?? ""))) {
      return error(409, "guardrail_blocked", "受保护命名空间禁止写入。");
    }
    const operation: Operation = {
      id: nextId("op"),
      tool: body.tool,
      risk: "high_risk",
      high_risk: true,
      status: "pending_approval",
      target_id: body.target_id,
      target_name: demoTargets.find((target) => target.id === body.target_id)?.name,
      incident_id: body.incident_id,
      params: body.params,
      initiator: `user:${user.id}`,
      initiator_kind: "user",
      initiator_name: user.display_name,
      initiator_user: userSummary(user),
      approval: {
        id: nextId("apr"),
        operation_id: "",
        required: true,
        decision: "pending",
        created_at: new Date().toISOString(),
      },
      auto: false,
      guardrail_status: "passed",
      diagnosis_id: body.diagnosis_id,
      remediation_index: body.remediation_index,
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    };
    operation.approval!.operation_id = operation.id;
    demoOperations.unshift(operation);
    return HttpResponse.json(operation, { status: 201 });
  }),

  http.post(
    "*/api/v1/operations/:operationId/approve",
    async ({ request, params }) => {
      const result = await gate("approveOperation");
      if (result) return result;
      const user = requireUser(request);
      if (isResponse(user)) return user;
      if (user.role !== "admin" && user.role !== "approver") return forbidden();
      const operation = demoOperations.find(
        (item) => item.id === String(params.operationId),
      );
      if (!operation) return error(404, "not_found", "操作不存在。");
      if (operation.status !== "pending_approval") {
        return error(409, "invalid_state", "操作不在待审批状态。");
      }
      if (operation.initiator === `user:${user.id}`) {
        return forbidden("发起者不能审批自己的操作。");
      }
      const body = (await request.json()) as { reason?: string };
      const now = new Date().toISOString();
      operation.status = "succeeded";
      operation.approval = {
        id: operation.approval?.id ?? nextId("apr"),
        operation_id: operation.id,
        required: true,
        decision: "approved",
        approver: userSummary(user),
        reason: body.reason,
        created_at: operation.approval?.created_at ?? now,
        decided_at: now,
      };
      operation.result = {
        summary: `${operation.tool} 已执行完成，目标已恢复`,
        started_at: now,
        finished_at: now,
      };
      operation.updated_at = now;
      updateMessageToolCall(operation.id, "executed", operation.result.summary);
      return HttpResponse.json(operation);
    },
  ),

  http.post(
    "*/api/v1/operations/:operationId/reject",
    async ({ request, params }) => {
      const result = await gate("rejectOperation");
      if (result) return result;
      const user = requireUser(request);
      if (isResponse(user)) return user;
      if (user.role !== "admin" && user.role !== "approver") return forbidden();
      const operation = demoOperations.find(
        (item) => item.id === String(params.operationId),
      );
      if (!operation) return error(404, "not_found", "操作不存在。");
      if (operation.status !== "pending_approval") {
        return error(409, "invalid_state", "操作不在待审批状态。");
      }
      if (operation.initiator === `user:${user.id}`) {
        return forbidden("发起者不能审批自己的操作。");
      }
      const body = (await request.json()) as { reason?: string };
      if (!body.reason?.trim()) {
        return error(400, "reason_required", "拒绝操作必须填写理由。");
      }
      const now = new Date().toISOString();
      operation.status = "rejected";
      operation.approval = {
        id: operation.approval?.id ?? nextId("apr"),
        operation_id: operation.id,
        required: true,
        decision: "rejected",
        approver: userSummary(user),
        reason: body.reason.trim(),
        created_at: operation.approval?.created_at ?? now,
        decided_at: now,
      };
      operation.result = {
        summary: "审批被拒绝，未执行",
        error: body.reason.trim(),
        finished_at: now,
      };
      operation.updated_at = now;
      updateMessageToolCall(operation.id, "rejected", operation.result.summary);
      return HttpResponse.json(operation);
    },
  ),

  http.get("*/api/v1/approvals", async ({ request }) => {
    const result = await gate("listApprovals");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (user.role === "viewer") return forbidden();
    if (state("listApprovals").mode === "empty") {
      return HttpResponse.json(page([]));
    }
    const pending = demoOperations.filter(
      (operation) => operation.status === "pending_approval",
    );
    return HttpResponse.json(page(pending, 1, 50));
  }),

  http.get("*/api/v1/settings/auto-execution", async ({ request }) => {
    const result = await gate("getAutoExecutionSetting");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (user.role !== "admin") return forbidden();
    return HttpResponse.json(demoAutoSetting);
  }),

  http.put("*/api/v1/settings/auto-execution", async ({ request }) => {
    const result = await gate("updateAutoExecutionSetting");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (user.role !== "admin") return forbidden();
    const body = (await request.json()) as typeof demoAutoSetting;
    demoAutoSetting.auto_execution_enabled = Boolean(
      body.auto_execution_enabled,
    );
    if (Array.isArray(body.whitelist)) {
      demoAutoSetting.whitelist = body.whitelist;
    }
    demoAutoSetting.updated_at = new Date().toISOString();
    demoAutoSetting.updated_by = userSummary(user);
    return HttpResponse.json(demoAutoSetting);
  }),

  http.get("*/api/v1/inspection-reports", async ({ request }) => {
    const result = await gate("listInspectionReports");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (state("listInspectionReports").mode === "empty") {
      return HttpResponse.json(page([]));
    }
    const url = new URL(request.url);
    const statuses = url.searchParams.getAll("status");
    const targetId = url.searchParams.get("target_id");
    let items = [...demoInspectionReports];
    if (statuses.length) {
      items = items.filter((report) => statuses.includes(report.status));
    }
    if (targetId) {
      items = items.filter((report) => report.target_id === targetId);
    }
    return HttpResponse.json(page(items, 1, 50));
  }),

  http.get(
    "*/api/v1/inspection-reports/:reportId",
    async ({ request, params }) => {
      const result = await gate("getInspectionReport");
      if (result) return result;
      const user = requireUser(request);
      if (isResponse(user)) return user;
      const report = demoInspectionReports.find(
        (item) => item.id === String(params.reportId),
      );
      return report
        ? HttpResponse.json(report)
        : error(404, "not_found", "巡检报告不存在。");
    },
  ),

  http.get("*/api/v1/knowledge", async ({ request }) => {
    const result = await gate("listKnowledgeEntries");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (state("listKnowledgeEntries").mode === "empty") {
      return HttpResponse.json(page([]));
    }
    const url = new URL(request.url);
    const query = (url.searchParams.get("q") ?? "").toLowerCase();
    const type = url.searchParams.get("type");
    const tag = url.searchParams.get("tag");
    const middleware = url.searchParams.get("middleware_type");
    const incidentRef = url.searchParams.get("incident_ref");
    let items = [...demoKnowledgeEntries].filter((entry) => {
      if (type && entry.type !== type) return false;
      if (tag && !entry.tags.includes(tag)) return false;
      if (middleware && entry.middleware_type !== middleware) return false;
      if (incidentRef && entry.incident_ref !== incidentRef) return false;
      if (query) {
        const haystack =
          `${entry.title} ${entry.summary} ${entry.body} ${entry.tags.join(" ")}`.toLowerCase();
        if (!haystack.includes(query)) return false;
      }
      return true;
    });
    items = items.sort((a, b) => b.updated_at.localeCompare(a.updated_at));
    return HttpResponse.json(page(items, 1, 50));
  }),

  http.post("*/api/v1/knowledge", async ({ request }) => {
    const result = await gate("createKnowledgeEntry");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (user.role === "viewer") return forbidden();
    const body = (await request.json()) as Partial<KnowledgeEntry>;
    const entry: KnowledgeEntry = {
      id: nextId("kb"),
      type: body.type ?? "sop",
      title: body.title ?? "未命名条目",
      summary: body.summary ?? "",
      body: body.body ?? "",
      tags: body.tags ?? [],
      middleware_type: body.middleware_type,
      incident_ref: body.incident_ref,
      status: body.status ?? "draft",
      embedding_status: "pending",
      created_by: userSummary(user),
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    };
    demoKnowledgeEntries.unshift(entry);
    return HttpResponse.json(entry, { status: 201 });
  }),

  http.get("*/api/v1/knowledge/:entryId", async ({ request, params }) => {
    const result = await gate("getKnowledgeEntry");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const entry = demoKnowledgeEntries.find(
      (item) => item.id === String(params.entryId),
    );
    return entry
      ? HttpResponse.json(entry)
      : error(404, "not_found", "知识条目不存在。");
  }),

  http.put("*/api/v1/knowledge/:entryId", async ({ request, params }) => {
    const result = await gate("updateKnowledgeEntry");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (user.role === "viewer") return forbidden();
    const entry = demoKnowledgeEntries.find(
      (item) => item.id === String(params.entryId),
    );
    if (!entry) return error(404, "not_found", "知识条目不存在。");
    const body = (await request.json()) as Partial<KnowledgeEntry>;
    Object.assign(entry, body, {
      updated_at: new Date().toISOString(),
      embedding_status: "pending",
    });
    return HttpResponse.json(entry);
  }),

  http.delete("*/api/v1/knowledge/:entryId", async ({ request, params }) => {
    const result = await gate("deleteKnowledgeEntry");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (user.role !== "admin" && user.role !== "approver") return forbidden();
    const index = demoKnowledgeEntries.findIndex(
      (item) => item.id === String(params.entryId),
    );
    if (index < 0) return error(404, "not_found", "知识条目不存在。");
    demoKnowledgeEntries.splice(index, 1);
    return new HttpResponse(null, { status: 204 });
  }),

  http.post("*/api/v1/knowledge/search", async ({ request }) => {
    const result = await gate("searchKnowledge");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const body = (await request.json()) as { q?: string; type?: string };
    const query = (body.q ?? "").toLowerCase();
    const items = demoKnowledgeEntries.filter((entry) => {
      if (body.type && entry.type !== body.type) return false;
      if (!query) return true;
      return `${entry.title} ${entry.summary} ${entry.body} ${entry.tags.join(" ")}`
        .toLowerCase()
        .includes(query);
    });
    return HttpResponse.json(page(items, 1, 50));
  }),

  http.get("*/api/v1/conversations", async ({ request }) => {
    const result = await gate("listConversations");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    if (state("listConversations").mode === "empty") {
      return HttpResponse.json(page([]));
    }
    const items = demoConversations.filter(
      (conversation) => conversation.user_id === user.id,
    );
    return HttpResponse.json(page(items, 1, 30));
  }),

  http.post("*/api/v1/conversations", async ({ request }) => {
    const result = await gate("createConversation");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const body = (await request.json()) as {
      title?: string;
      mode?: Conversation["mode"];
      page_context?: Conversation["page_context"];
    };
    const conversation: Conversation = {
      id: nextId("conv"),
      title: body.title ?? "新的排障会话",
      user_id: user.id,
      mode: body.mode ?? "chat",
      page_context: body.page_context,
      status: "active",
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
      message_count: 0,
    };
    demoConversations.unshift(conversation);
    demoMessages[conversation.id] = [];
    return HttpResponse.json(conversation, { status: 201 });
  }),

  http.get(
    "*/api/v1/conversations/:conversationId",
    async ({ request, params }) => {
      const result = await gate("getConversation");
      if (result) return result;
      const user = requireUser(request);
      if (isResponse(user)) return user;
      const conversation = demoConversations.find(
        (item) => item.id === String(params.conversationId),
      );
      return conversation
        ? HttpResponse.json(conversation)
        : error(404, "not_found", "会话不存在。");
    },
  ),

  http.get(
    "*/api/v1/conversations/:conversationId/messages",
    async ({ request, params }) => {
      const result = await gate("listConversationMessages");
      if (result) return result;
      const user = requireUser(request);
      if (isResponse(user)) return user;
      if (state("listConversationMessages").mode === "empty") {
        return HttpResponse.json(page([]));
      }
      const messages = demoMessages[String(params.conversationId)] ?? [];
      return HttpResponse.json(page(messages, 1, 100));
    },
  ),

  http.post("*/api/v1/runs", async ({ request }) => {
    const result = await gate("startAgentRun");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const body = (await request.json()) as CreateRunRequest;
    let conversation = body.conversation_id
      ? demoConversations.find((item) => item.id === body.conversation_id)
      : undefined;
    let createdConversation = false;
    const now = new Date().toISOString();
    if (!conversation) {
      createdConversation = true;
      conversation = {
        id: nextId("conv"),
        title: body.prompt.slice(0, 24),
        user_id: user.id,
        mode: body.mode,
        page_context: body.page_context,
        status: "active",
        created_at: now,
        updated_at: now,
        message_count: 1,
        last_message_at: now,
      };
      demoConversations.unshift(conversation);
      demoMessages[conversation.id] = [
        {
          id: nextId("msg"),
          conversation_id: conversation.id,
          role: "user",
          content: body.prompt,
          status: "complete",
          created_at: now,
        },
      ];
    }
    const run: AgentRun = {
      id: nextId("run"),
      conversation_id: conversation.id,
      mode: body.mode,
      status: "queued",
      prompt: body.prompt,
      created_at: now,
      tool_call_count: 0,
    };
    if (!createdConversation && conversation) {
      demoMessages[conversation.id] = [
        ...(demoMessages[conversation.id] ?? []),
        {
          id: nextId("msg"),
          conversation_id: conversation.id,
          role: "user",
          content: body.prompt,
          status: "complete",
          created_at: now,
        },
      ];
      conversation.message_count += 1;
    }
    if (conversation) {
      conversation.active_run_id = run.id;
      conversation.last_message_at = now;
      conversation.updated_at = now;
    }
    mockRunContexts.set(run.id, body);
    demoRuns.unshift(run);
    return HttpResponse.json(run, { status: 202 });
  }),

  http.get("*/api/v1/runs/:runId", async ({ request, params }) => {
    const result = await gate("getAgentRun");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const run = demoRuns.find((item) => item.id === String(params.runId));
    return run
      ? HttpResponse.json(run)
      : error(404, "not_found", "运行不存在。");
  }),

  http.post("*/api/v1/runs/:runId/abort", async ({ request, params }) => {
    const result = await gate("abortAgentRun");
    if (result) return result;
    const user = requireUser(request);
    if (isResponse(user)) return user;
    const run = demoRuns.find((item) => item.id === String(params.runId));
    if (!run) return error(404, "not_found", "运行不存在。");
    if (run.status === "queued" || run.status === "running") {
      const now = new Date().toISOString();
      const conversation = demoConversations.find(
        (item) => item.id === run.conversation_id,
      );
      demoMessages[run.conversation_id] = [
        ...(demoMessages[run.conversation_id] ?? []),
        {
          id: nextId("msg"),
          conversation_id: run.conversation_id,
          role: "assistant",
          content: "运行已中止：用户中止",
          status: "aborted",
          created_at: now,
          run_id: run.id,
        },
      ];
      if (conversation) {
        conversation.message_count += 1;
        conversation.active_run_id = undefined;
        conversation.last_message_at = now;
        conversation.updated_at = now;
      }
    }
    run.status = "aborted";
    run.finished_at = new Date().toISOString();
    run.aborted_reason = "用户中止";
    return HttpResponse.json(run);
  }),
];

function handlerFor(operationId: MockHandlerOperationId): RequestHandler {
  const operation = getOperation(operationId);
  const path = `*/${operation.path
    .replace(/^\//, "")
    .replace(/\{([^}]+)\}/g, ":$1")}`;
  const handler = handlers.find(
    (candidate) =>
      candidate.info.method === operation.method && candidate.info.path === path,
  );
  if (!handler) throw new Error(`missing mock handler: ${operationId}`);
  return handler;
}

export const mockHandlers = {
  healthz: handlerFor("healthz"),
  login: handlerFor("login"),
  getAuthBootstrap: handlerFor("getAuthBootstrap"),
  register: handlerFor("register"),
  getCurrentUser: handlerFor("getCurrentUser"),
  logout: handlerFor("logout"),
  listUsers: handlerFor("listUsers"),
  createUser: handlerFor("createUser"),
  updateUserRole: handlerFor("updateUserRole"),
  resetUserPassword: handlerFor("resetUserPassword"),
  listIncidents: handlerFor("listIncidents"),
  getIncident: handlerFor("getIncident"),
  closeIncident: handlerFor("closeIncident"),
  createIncidentCaseDraft: handlerFor("createIncidentCaseDraft"),
  createDiagnosis: handlerFor("createDiagnosis"),
  getIncidentLogs: handlerFor("getIncidentLogs"),
  getIncidentMetrics: handlerFor("getIncidentMetrics"),
  listSignals: handlerFor("listSignals"),
  listTargets: handlerFor("listTargets"),
  createTarget: handlerFor("createTarget"),
  getTarget: handlerFor("getTarget"),
  updateTarget: handlerFor("updateTarget"),
  deleteTarget: handlerFor("deleteTarget"),
  testTargetConnection: handlerFor("testTargetConnection"),
  getTargetStatus: handlerFor("getTargetStatus"),
  listOperations: handlerFor("listOperations"),
  getOperation: handlerFor("getOperation"),
  createRemediationOperation: handlerFor("createRemediationOperation"),
  approveOperation: handlerFor("approveOperation"),
  rejectOperation: handlerFor("rejectOperation"),
  listApprovals: handlerFor("listApprovals"),
  getAutoExecutionSetting: handlerFor("getAutoExecutionSetting"),
  updateAutoExecutionSetting: handlerFor("updateAutoExecutionSetting"),
  listInspectionReports: handlerFor("listInspectionReports"),
  getInspectionReport: handlerFor("getInspectionReport"),
  listKnowledgeEntries: handlerFor("listKnowledgeEntries"),
  createKnowledgeEntry: handlerFor("createKnowledgeEntry"),
  getKnowledgeEntry: handlerFor("getKnowledgeEntry"),
  updateKnowledgeEntry: handlerFor("updateKnowledgeEntry"),
  deleteKnowledgeEntry: handlerFor("deleteKnowledgeEntry"),
  searchKnowledge: handlerFor("searchKnowledge"),
  listConversations: handlerFor("listConversations"),
  createConversation: handlerFor("createConversation"),
  getConversation: handlerFor("getConversation"),
  listConversationMessages: handlerFor("listConversationMessages"),
  startAgentRun: handlerFor("startAgentRun"),
  getAgentRun: handlerFor("getAgentRun"),
  abortAgentRun: handlerFor("abortAgentRun"),
} satisfies Record<MockHandlerOperationId, RequestHandler>;

const demoAutoSetting = {
  auto_execution_enabled: false,
  whitelist: [
    {
      id: "wl-1",
      tool: "restart_workload",
      param_pattern: "namespace=business;workload=load-gen",
      description: "仅允许重启无状态压测流量生成器",
      enabled: true,
      created_at: "2026-12-03T08:00:00Z",
    },
    {
      id: "wl-2",
      tool: "delete_pod",
      param_pattern: "namespace=business;workload=podinfo",
      description: "podinfo 为可丢弃演示应用",
      enabled: false,
      created_at: "2026-12-03T08:05:00Z",
    },
  ],
  updated_at: new Date(Date.now() - 320 * 60_000).toISOString(),
  updated_by: userSummary(demoUsers[0]),
};
