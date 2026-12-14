import type { components } from "@/api/generated/schema";

type Schemas = components["schemas"];

export type User = Schemas["User"];
export type Role = User["role"];
export type UserPage = Schemas["UserPage"];
export type LoginRequest = Schemas["LoginRequest"];
export type LoginResponse = Schemas["LoginResponse"];
export type AuthBootstrap = Schemas["AuthBootstrap"];
export type RegisterRequest = Schemas["RegisterRequest"];
export type RoleUpdateRequest = Schemas["RoleUpdateRequest"];
export type CreateUserRequest = Schemas["CreateUserRequest"];
export type ResetPasswordRequest = Schemas["ResetPasswordRequest"];

export type Incident = Schemas["Incident"];
export type IncidentPage = Schemas["IncidentPage"];
export type IncidentDetail = Schemas["IncidentDetail"];
export type IncidentTimelineEntry = Schemas["IncidentTimelineEntry"];
export type Signal = Schemas["Signal"];
export type SignalPage = Schemas["SignalPage"];
export type Diagnosis = Schemas["Diagnosis"];
export type ChangeEvent = Schemas["ChangeEvent"];
export type ChangePage = Schemas["ChangePage"];

export type Operation = Schemas["Operation"];
export type OperationPage = Schemas["OperationPage"];
export type Approval = Schemas["Approval"];
export type ApprovalDecisionRequest = Schemas["ApprovalDecisionRequest"];
export type NotificationSettings = Schemas["NotificationSettings"];
export type ChangePolicy = Schemas["ChangePolicy"];
export type FreezeWindow = Schemas["FreezeWindow"];

export type Target = Schemas["Target"];
export type TargetPage = Schemas["TargetPage"];
export type TargetStatus = Schemas["TargetStatus"];
export type TargetCheck = Schemas["TargetCheck"];
export type TargetConnectionResult = Schemas["TargetConnectionResult"];
export type TargetWrite = Schemas["TargetWrite"];
export type TargetAlertIngress = Schemas["TargetAlertIngress"];
export type SituationalCard = Schemas["SituationalCard"];
export type SituationalCardPage = Schemas["SituationalCardPage"];

export type InspectionReport = Schemas["InspectionReport"];
export type InspectionReportDetail = Schemas["InspectionReportDetail"];
export type InspectionReportPage = Schemas["InspectionReportPage"];
export type InspectionCheck = Schemas["InspectionCheck"];

export type KnowledgeEntry = Schemas["KnowledgeEntry"];
export type KnowledgeEntryPage = Schemas["KnowledgeEntryPage"];
export type KnowledgeEntryWrite = Schemas["KnowledgeEntryWrite"];

export type Setting = Schemas["Setting"];
export type AutoExecutionSettingRequest = Schemas["AutoExecutionSettingRequest"];

export type Conversation = Schemas["Conversation"];
export type ConversationPage = Schemas["ConversationPage"];
export type Message = Schemas["Message"];
export type MessagePage = Schemas["MessagePage"];
export type AgentRun = Schemas["AgentRun"];
export type CreateRunRequest = Schemas["CreateRunRequest"];
export type RunEvent = Schemas["RunEvent"];
export type CreateOperationRequest = Schemas["CreateOperationRequest"];
export type ToolCall = Schemas["ToolCall"];
export type ToolCallStatus = ToolCall["status"];
export type PageContext = Schemas["PageContext"];
export type IncidentLogs = Schemas["IncidentLogs"];
export type IncidentMetrics = Schemas["IncidentMetrics"];
export type MetricSeries = Schemas["MetricSeries"];
export type CloseIncidentRequest = Schemas["CloseIncidentRequest"];
export type CreateDiagnosisRequest = Schemas["CreateDiagnosisRequest"];
export type KnowledgeDraftFromIncidentRequest = Schemas["KnowledgeDraftFromIncidentRequest"];

export type ErrorResponse = Schemas["ErrorResponse"];
export type ReleaseRecord = Schemas["ReleaseRecord"];
export type ReleaseRecordPage = Schemas["ReleaseRecordPage"];
export type ReleaseStartRequest = Schemas["ReleaseStartRequest"];
export type ReleaseFinishRequest = Schemas["ReleaseFinishRequest"];

export interface Health {
  status: string;
  service: string;
  version: string;
  commit: string;
}
