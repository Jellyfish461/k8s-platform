import { request } from "@/api/client";
import type {
  AgentRun,
  ApprovalDecisionRequest,
  AuthBootstrap,
  AutoExecutionSettingRequest,
  CloseIncidentRequest,
  CreateDiagnosisRequest,
  CreateOperationRequest,
  CreateRunRequest,
  Diagnosis,
  Incident,
  IncidentDetail,
  IncidentLogs,
  IncidentMetrics,
  IncidentPage,
  InspectionReportDetail,
  InspectionReportPage,
  KnowledgeDraftFromIncidentRequest,
  KnowledgeEntry,
  KnowledgeEntryPage,
  KnowledgeEntryWrite,
  MessagePage,
  Operation,
  OperationPage,
  RegisterRequest,
  CreateUserRequest,
  ResetPasswordRequest,
  Role,
  Setting,
  SignalPage,
  Target,
  TargetConnectionResult,
  TargetPage,
  TargetStatus,
  TargetWrite,
  User,
  UserPage,
  Conversation,
  ConversationPage,
} from "@/api/types";
import type { paths } from "@/api/generated/schema";

type Query = Record<string, unknown>;

function qs(query?: Query): string {
  if (!query) return "";
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value === undefined || value === null || value === "") continue;
    if (Array.isArray(value)) {
      for (const item of value) {
        if (item !== undefined && item !== null && item !== "") {
          params.append(key, String(item));
        }
      }
      continue;
    }
    params.set(key, String(value));
  }
  const value = params.toString();
  return value ? `?${value}` : "";
}

export type IncidentListQuery = NonNullable<
  paths["/api/v1/incidents"]["get"]["parameters"]["query"]
>;
export type SignalListQuery = NonNullable<
  paths["/api/v1/signals"]["get"]["parameters"]["query"]
>;
export type OperationListQuery = NonNullable<
  paths["/api/v1/operations"]["get"]["parameters"]["query"]
>;
export type InspectionListQuery = NonNullable<
  paths["/api/v1/inspection-reports"]["get"]["parameters"]["query"]
>;
export type KnowledgeListQuery = NonNullable<
  paths["/api/v1/knowledge"]["get"]["parameters"]["query"]
>;
export type TargetListQuery = NonNullable<
  paths["/api/v1/targets"]["get"]["parameters"]["query"]
>;
export type ApprovalListQuery = NonNullable<
  paths["/api/v1/approvals"]["get"]["parameters"]["query"]
>;
export type IncidentLogsQuery = NonNullable<
  paths["/api/v1/incidents/{incidentId}/logs"]["get"]["parameters"]["query"]
>;
export type IncidentMetricsQuery = NonNullable<
  paths["/api/v1/incidents/{incidentId}/metrics"]["get"]["parameters"]["query"]
>;

export const api = {
  getAuthBootstrap() {
    return request<AuthBootstrap>("/auth/bootstrap", {}, "getAuthBootstrap");
  },

  register(body: RegisterRequest) {
    return request<{ token: string; expires_at: string; user: User }>(
      "/auth/register",
      { method: "POST", body: JSON.stringify(body) },
      "register",
    );
  },

  listUsers(query?: { page?: number; page_size?: number }) {
    return request<UserPage>(`/users${qs(query)}`, {}, "listUsers");
  },

  createUser(body: CreateUserRequest) {
    return request<User>(
      "/users",
      { method: "POST", body: JSON.stringify(body) },
      "createUser",
    );
  },

  updateUserRole(userId: string, role: Role) {
    return request<User>(
      `/users/${encodeURIComponent(userId)}/role`,
      { method: "PATCH", body: JSON.stringify({ role }) },
      "updateUserRole",
    );
  },

  resetUserPassword(userId: string, body: ResetPasswordRequest) {
    return request<User>(
      `/users/${encodeURIComponent(userId)}/password`,
      { method: "POST", body: JSON.stringify(body) },
      "resetUserPassword",
    );
  },

  listIncidents(query?: IncidentListQuery) {
    return request<IncidentPage>(`/incidents${qs(query)}`, {}, "listIncidents");
  },

  getIncident(incidentId: string) {
    return request<IncidentDetail>(
      `/incidents/${encodeURIComponent(incidentId)}`,
      {},
      "getIncident",
    );
  },

  closeIncident(incidentId: string, body: CloseIncidentRequest) {
    return request<Incident>(
      `/incidents/${encodeURIComponent(incidentId)}/close`,
      { method: "POST", body: JSON.stringify(body) },
      "closeIncident",
    );
  },

  createCaseDraft(
    incidentId: string,
    body: Partial<Omit<KnowledgeDraftFromIncidentRequest, "incident_id">> = {},
  ) {
    return request<KnowledgeEntry>(
      `/incidents/${encodeURIComponent(incidentId)}/case-draft`,
      {
        method: "POST",
        body: JSON.stringify({
          incident_id: incidentId,
          include_signals: true,
          include_diagnoses: true,
          include_operations: true,
          ...body,
        }),
      },
      "createIncidentCaseDraft",
    );
  },

  createDiagnosis(incidentId: string, body: CreateDiagnosisRequest) {
    return request<Diagnosis>(
      `/incidents/${encodeURIComponent(incidentId)}/diagnoses`,
      { method: "POST", body: JSON.stringify(body) },
      "createDiagnosis",
    );
  },

  getIncidentLogs(incidentId: string, query?: IncidentLogsQuery) {
    return request<IncidentLogs>(
      `/incidents/${encodeURIComponent(incidentId)}/logs${qs(query)}`,
      {},
      "getIncidentLogs",
    );
  },

  getIncidentMetrics(incidentId: string, query?: IncidentMetricsQuery) {
    return request<IncidentMetrics>(
      `/incidents/${encodeURIComponent(incidentId)}/metrics${qs(query)}`,
      {},
      "getIncidentMetrics",
    );
  },

  listSignals(query: SignalListQuery) {
    return request<SignalPage>(`/signals${qs(query)}`, {}, "listSignals");
  },

  listTargets(query?: TargetListQuery) {
    return request<TargetPage>(`/targets${qs(query)}`, {}, "listTargets");
  },

  getTarget(targetId: string) {
    return request<Target>(
      `/targets/${encodeURIComponent(targetId)}`,
      {},
      "getTarget",
    );
  },

  createTarget(body: TargetWrite) {
    return request<Target>(
      "/targets",
      { method: "POST", body: JSON.stringify(body) },
      "createTarget",
    );
  },

  updateTarget(targetId: string, body: TargetWrite) {
    return request<Target>(
      `/targets/${encodeURIComponent(targetId)}`,
      { method: "PATCH", body: JSON.stringify(body) },
      "updateTarget",
    );
  },

  deleteTarget(targetId: string) {
    return request<void>(
      `/targets/${encodeURIComponent(targetId)}`,
      { method: "DELETE" },
      "deleteTarget",
    );
  },

  testTargetConnection(targetId: string) {
    return request<TargetConnectionResult>(
      `/targets/${encodeURIComponent(targetId)}/test-connection`,
      { method: "POST" },
      "testTargetConnection",
    );
  },

  getTargetStatus(targetId: string) {
    return request<TargetStatus>(
      `/targets/${encodeURIComponent(targetId)}/status`,
      {},
      "getTargetStatus",
    );
  },

  listOperations(query?: OperationListQuery) {
    return request<OperationPage>(`/operations${qs(query)}`, {}, "listOperations");
  },

  getOperation(operationId: string) {
    return request<Operation>(
      `/operations/${encodeURIComponent(operationId)}`,
      {},
      "getOperation",
    );
  },

  createRemediationOperation(body: CreateOperationRequest) {
    return request<Operation>(
      "/operations/remediation",
      { method: "POST", body: JSON.stringify(body) },
      "createRemediationOperation",
    );
  },

  approveOperation(operationId: string, body: ApprovalDecisionRequest) {
    return request<Operation>(
      `/operations/${encodeURIComponent(operationId)}/approve`,
      { method: "POST", body: JSON.stringify(body) },
      "approveOperation",
    );
  },

  rejectOperation(operationId: string, body: ApprovalDecisionRequest) {
    return request<Operation>(
      `/operations/${encodeURIComponent(operationId)}/reject`,
      { method: "POST", body: JSON.stringify(body) },
      "rejectOperation",
    );
  },

  listApprovals(query?: ApprovalListQuery) {
    return request<OperationPage>(
      `/approvals${qs(query)}`,
      {},
      "listApprovals",
    );
  },

  getAutoExecutionSetting() {
    return request<Setting>(
      "/settings/auto-execution",
      {},
      "getAutoExecutionSetting",
    );
  },

  updateAutoExecutionSetting(body: AutoExecutionSettingRequest) {
    return request<Setting>(
      "/settings/auto-execution",
      { method: "PUT", body: JSON.stringify(body) },
      "updateAutoExecutionSetting",
    );
  },

  listInspectionReports(query?: InspectionListQuery) {
    return request<InspectionReportPage>(
      `/inspection-reports${qs(query)}`,
      {},
      "listInspectionReports",
    );
  },

  getInspectionReport(reportId: string) {
    return request<InspectionReportDetail>(
      `/inspection-reports/${encodeURIComponent(reportId)}`,
      {},
      "getInspectionReport",
    );
  },

  listKnowledgeEntries(query?: KnowledgeListQuery) {
    return request<KnowledgeEntryPage>(
      `/knowledge${qs(query)}`,
      {},
      "listKnowledgeEntries",
    );
  },

  getKnowledgeEntry(entryId: string) {
    return request<KnowledgeEntry>(
      `/knowledge/${encodeURIComponent(entryId)}`,
      {},
      "getKnowledgeEntry",
    );
  },

  createKnowledgeEntry(body: KnowledgeEntryWrite) {
    return request<KnowledgeEntry>(
      "/knowledge",
      { method: "POST", body: JSON.stringify(body) },
      "createKnowledgeEntry",
    );
  },

  updateKnowledgeEntry(entryId: string, body: KnowledgeEntryWrite) {
    return request<KnowledgeEntry>(
      `/knowledge/${encodeURIComponent(entryId)}`,
      { method: "PUT", body: JSON.stringify(body) },
      "updateKnowledgeEntry",
    );
  },

  deleteKnowledgeEntry(entryId: string) {
    return request<void>(
      `/knowledge/${encodeURIComponent(entryId)}`,
      { method: "DELETE" },
      "deleteKnowledgeEntry",
    );
  },

  searchKnowledge(body: {
    q?: string;
    type?: KnowledgeEntry["type"];
    tag?: string;
    middleware_type?: KnowledgeEntry["middleware_type"];
    incident_ref?: string;
    page?: number;
    page_size?: number;
  }) {
    return request<KnowledgeEntryPage>(
      "/knowledge/search",
      { method: "POST", body: JSON.stringify(body) },
      "searchKnowledge",
    );
  },

  listConversations(page = 1, pageSize = 30) {
    return request<ConversationPage>(
      `/conversations${qs({ page, page_size: pageSize })}`,
      {},
      "listConversations",
    );
  },

  createConversation(body: {
    title?: string;
    mode?: Conversation["mode"];
    page_context?: Conversation["page_context"];
  }) {
    return request<Conversation>(
      "/conversations",
      { method: "POST", body: JSON.stringify(body) },
      "createConversation",
    );
  },

  listMessages(conversationId: string, page = 1, pageSize = 100) {
    return request<MessagePage>(
      `/conversations/${encodeURIComponent(conversationId)}/messages${qs({
        page,
        page_size: pageSize,
      })}`,
      {},
      "listConversationMessages",
    );
  },

  startRun(body: CreateRunRequest) {
    return request<AgentRun>(
      "/runs",
      { method: "POST", body: JSON.stringify(body) },
      "startAgentRun",
    );
  },

  getRun(runId: string) {
    return request<AgentRun>(
      `/runs/${encodeURIComponent(runId)}`,
      {},
      "getAgentRun",
    );
  },

  abortRun(runId: string) {
    return request<AgentRun>(
      `/runs/${encodeURIComponent(runId)}/abort`,
      { method: "POST" },
      "abortAgentRun",
    );
  },
};
