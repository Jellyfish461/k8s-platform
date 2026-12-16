import { API_BASE, getToken, request, requestAbsolute } from "@/api/client";
import {
  operationInit,
  operationPath,
  type OperationId,
} from "@/api/generated/operations";
import type {
  AgentRun,
  ApprovalDecisionRequest,
  AuthBootstrap,
  AutoExecutionSettingRequest,
  ChangePolicy,
  ChangePage,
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
  NotificationSettings,
  MessagePage,
  Operation,
  OperationPage,
  LoginResponse,
  RegisterRequest,
  CreateUserRequest,
  ResetPasswordRequest,
  Role,
  Setting,
  SignalPage,
  SituationalCard,
  SituationalCardPage,
  Target,
  TargetAlertIngress,
  TargetConnectionResult,
  TargetPage,
  TargetStatus,
  TargetWrite,
  User,
  UserPage,
  Conversation,
  ConversationPage,
  Health,
  ReleaseRecord,
  ReleaseRecordPage,
  ReleaseStartRequest,
  ReleaseFinishRequest,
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

function requestOperation<T>(
  operationId: OperationId,
  init: RequestInit = {},
  parameters: Record<string, string | number> = {},
  query?: Query,
) {
  const path = `${operationPath(operationId, parameters)}${qs(query)}`;
  const requestInit = operationInit(operationId, init);
  if (path === API_BASE || path.startsWith(`${API_BASE}/`)) {
    return request<T>(path.slice(API_BASE.length), requestInit, operationId);
  }
  return requestAbsolute<T>(path, requestInit, operationId);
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
export type ChangeListQuery = NonNullable<
  paths["/api/v1/changes"]["get"]["parameters"]["query"]
>;

export const api = {
  healthz() {
    return requestOperation<Health>("healthz");
  },

  login(email: string, password: string) {
    return requestOperation<LoginResponse>(
      "login",
      { body: JSON.stringify({ email, password }) },
    );
  },

  getAuthBootstrap() {
    return requestOperation<AuthBootstrap>("getAuthBootstrap");
  },

  register(body: RegisterRequest) {
    return requestOperation<LoginResponse>(
      "register",
      { body: JSON.stringify(body) },
    );
  },

  getCurrentUser() {
    return requestOperation<User>("getCurrentUser");
  },

  logout() {
    return requestOperation<void>("logout");
  },

  listUsers(query?: { page?: number; page_size?: number }) {
    return requestOperation<UserPage>("listUsers", {}, {}, query);
  },

  createUser(body: CreateUserRequest) {
    return requestOperation<User>(
      "createUser",
      { body: JSON.stringify(body) },
    );
  },

  updateUserRole(userId: string, role: Role) {
    return requestOperation<User>(
      "updateUserRole",
      { body: JSON.stringify({ role }) },
      { userId },
    );
  },

  resetUserPassword(userId: string, body: ResetPasswordRequest) {
    return requestOperation<User>(
      "resetUserPassword",
      { body: JSON.stringify(body) },
      { userId },
    );
  },

  listIncidents(query?: IncidentListQuery) {
    return requestOperation<IncidentPage>("listIncidents", {}, {}, query);
  },

  listChanges(query?: ChangeListQuery) {
    return requestOperation<ChangePage>("listChanges", {}, {}, query);
  },

  getIncident(incidentId: string) {
    return requestOperation<IncidentDetail>(
      "getIncident",
      {},
      { incidentId },
    );
  },

  closeIncident(incidentId: string, body: CloseIncidentRequest) {
    return requestOperation<Incident>(
      "closeIncident",
      { body: JSON.stringify(body) },
      { incidentId },
    );
  },

  createIncidentCaseDraft(
    incidentId: string,
    body: Partial<Omit<KnowledgeDraftFromIncidentRequest, "incident_id">> = {},
  ) {
    return requestOperation<KnowledgeEntry>(
      "createIncidentCaseDraft",
      {
        body: JSON.stringify({
          incident_id: incidentId,
          include_signals: true,
          include_diagnoses: true,
          include_operations: true,
          ...body,
        }),
      },
      { incidentId },
    );
  },

  createDiagnosis(incidentId: string, body: CreateDiagnosisRequest) {
    return requestOperation<Diagnosis>(
      "createDiagnosis",
      { body: JSON.stringify(body) },
      { incidentId },
    );
  },

  getIncidentLogs(incidentId: string, query?: IncidentLogsQuery) {
    return requestOperation<IncidentLogs>(
      "getIncidentLogs",
      {},
      { incidentId },
      query,
    );
  },

  getIncidentMetrics(incidentId: string, query?: IncidentMetricsQuery) {
    return requestOperation<IncidentMetrics>(
      "getIncidentMetrics",
      {},
      { incidentId },
      query,
    );
  },

  listSignals(query: SignalListQuery) {
    return requestOperation<SignalPage>("listSignals", {}, {}, query);
  },

  listTargets(query?: TargetListQuery) {
    return requestOperation<TargetPage>("listTargets", {}, {}, query);
  },

  getTarget(targetId: string) {
    return requestOperation<Target>("getTarget", {}, { targetId });
  },

  createTarget(body: TargetWrite) {
    return requestOperation<Target>(
      "createTarget",
      { body: JSON.stringify(body) },
    );
  },

  updateTarget(targetId: string, body: TargetWrite) {
    return requestOperation<Target>(
      "updateTarget",
      { body: JSON.stringify(body) },
      { targetId },
    );
  },

  deleteTarget(targetId: string) {
    return requestOperation<void>("deleteTarget", {}, { targetId });
  },

  testTargetConnection(targetId: string) {
    return requestOperation<TargetConnectionResult>(
      "testTargetConnection",
      {},
      { targetId },
    );
  },

  rotateTargetAlertIngress(targetId: string) {
    return requestOperation<TargetAlertIngress>(
      "rotateTargetAlertIngress",
      {},
      { targetId },
    );
  },

  getTargetStatus(targetId: string) {
    return requestOperation<TargetStatus>(
      "getTargetStatus",
      {},
      { targetId },
    );
  },

  listSituationalCards() {
    return requestOperation<SituationalCardPage>("listSituationalCards");
  },

  getSituationalCard(targetId: string) {
    return requestOperation<SituationalCard>(
      "getSituationalCard",
      {},
      { targetId },
    );
  },

  listOperations(query?: OperationListQuery) {
    return requestOperation<OperationPage>("listOperations", {}, {}, query);
  },

  getOperation(operationId: string) {
    return requestOperation<Operation>("getOperation", {}, { operationId });
  },

  createRemediationOperation(body: CreateOperationRequest) {
    return requestOperation<Operation>(
      "createRemediationOperation",
      { body: JSON.stringify(body) },
    );
  },

  approveOperation(operationId: string, body: ApprovalDecisionRequest) {
    return requestOperation<Operation>(
      "approveOperation",
      { body: JSON.stringify(body) },
      { operationId },
    );
  },

  rejectOperation(operationId: string, body: ApprovalDecisionRequest) {
    return requestOperation<Operation>(
      "rejectOperation",
      { body: JSON.stringify(body) },
      { operationId },
    );
  },

  listApprovals(query?: ApprovalListQuery) {
    return requestOperation<OperationPage>("listApprovals", {}, {}, query);
  },

  getAutoExecutionSetting() {
    return requestOperation<Setting>("getAutoExecutionSetting");
  },

  updateAutoExecutionSetting(body: AutoExecutionSettingRequest) {
    return requestOperation<Setting>(
      "updateAutoExecutionSetting",
      { body: JSON.stringify(body) },
    );
  },

  getNotificationSettings() {
    return requestOperation<NotificationSettings>("getNotificationSettings");
  },

  updateNotificationSettings(body: NotificationSettings) {
    return requestOperation<NotificationSettings>(
      "updateNotificationSettings",
      { body: JSON.stringify(body) },
    );
  },

  getChangePolicy() {
    return requestOperation<ChangePolicy>("getChangePolicy");
  },

  updateChangePolicy(body: ChangePolicy) {
    return requestOperation<ChangePolicy>(
      "updateChangePolicy",
      { body: JSON.stringify(body) },
    );
  },

  notificationAction(token: string, body?: { reason?: string }) {
    return requestOperation<Operation>(
      "notificationAction",
      body ? { body: JSON.stringify(body) } : {},
      { token },
    );
  },

  listInspectionReports(query?: InspectionListQuery) {
    return requestOperation<InspectionReportPage>(
      "listInspectionReports",
      {},
      {},
      query,
    );
  },

  getInspectionReport(reportId: string) {
    return requestOperation<InspectionReportDetail>(
      "getInspectionReport",
      {},
      { reportId },
    );
  },

  listKnowledgeEntries(query?: KnowledgeListQuery) {
    return requestOperation<KnowledgeEntryPage>(
      "listKnowledgeEntries",
      {},
      {},
      query,
    );
  },

  getKnowledgeEntry(entryId: string) {
    return requestOperation<KnowledgeEntry>(
      "getKnowledgeEntry",
      {},
      { entryId },
    );
  },

  createKnowledgeEntry(body: KnowledgeEntryWrite) {
    return requestOperation<KnowledgeEntry>(
      "createKnowledgeEntry",
      { body: JSON.stringify(body) },
    );
  },

  updateKnowledgeEntry(entryId: string, body: KnowledgeEntryWrite) {
    return requestOperation<KnowledgeEntry>(
      "updateKnowledgeEntry",
      { body: JSON.stringify(body) },
      { entryId },
    );
  },

  deleteKnowledgeEntry(entryId: string) {
    return requestOperation<void>("deleteKnowledgeEntry", {}, { entryId });
  },

  searchKnowledge(body: {
    q?: string;
    type?: KnowledgeEntry["type"];
    tag?: string;
    middleware_type?: KnowledgeEntry["middleware_type"];
    incident_ref?: string;
    incident_id?: string;
    target_id?: string;
    environment?: string;
    alert_names?: string[];
    keywords?: string[];
    root_cause_tags?: string[];
    page?: number;
    page_size?: number;
  }) {
    return requestOperation<KnowledgeEntryPage>(
      "searchKnowledge",
      { body: JSON.stringify(body) },
    );
  },

  listConversations(page = 1, pageSize = 30) {
    return requestOperation<ConversationPage>(
      "listConversations",
      {},
      {},
      { page, page_size: pageSize },
    );
  },

  createConversation(body: {
    title?: string;
    mode?: Conversation["mode"];
    page_context?: Conversation["page_context"];
  }) {
    return requestOperation<Conversation>(
      "createConversation",
      { body: JSON.stringify(body) },
    );
  },

  getConversation(conversationId: string) {
    return requestOperation<Conversation>(
      "getConversation",
      {},
      { conversationId },
    );
  },

  listConversationMessages(conversationId: string, page = 1, pageSize = 100) {
    return requestOperation<MessagePage>(
      "listConversationMessages",
      {},
      { conversationId },
      { page, page_size: pageSize },
    );
  },

  startAgentRun(body: CreateRunRequest) {
    return requestOperation<AgentRun>(
      "startAgentRun",
      { body: JSON.stringify(body) },
    );
  },

  getAgentRun(runId: string) {
    return requestOperation<AgentRun>("getAgentRun", {}, { runId });
  },

  abortAgentRun(runId: string) {
    return requestOperation<AgentRun>("abortAgentRun", {}, { runId });
  },

  listReleases(query?: { kind?: string; page?: number; page_size?: number }) {
    return requestOperation<ReleaseRecordPage>("listReleases", {}, {}, query);
  },

  startRelease(body: ReleaseStartRequest) {
    return requestOperation<ReleaseRecord>(
      "startRelease",
      { body: JSON.stringify(body) },
    );
  },

  finishRelease(releaseId: string, body: ReleaseFinishRequest) {
    return requestOperation<ReleaseRecord>(
      "finishRelease",
      { body: JSON.stringify(body) },
      { releaseId },
    );
  },

  streamAgentRunEvents(
    runId: string,
    signal?: AbortSignal,
    lastEventId?: string,
  ) {
    const token = getToken();
    return fetch(operationPath("streamAgentRunEvents", { runId }), {
      signal,
      headers: {
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
        ...(lastEventId ? { "Last-Event-ID": lastEventId } : {}),
      },
    });
  },
};

const endpointContract = api satisfies Record<
  OperationId,
  (...args: never[]) => Promise<unknown> | Response
>;

export type Endpoints = typeof endpointContract;
