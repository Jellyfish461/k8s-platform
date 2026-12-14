import {
  CheckCircleOutlined,
  ClockCircleOutlined,
  CloseCircleOutlined,
  LoadingOutlined,
  StopOutlined,
  ToolOutlined,
} from "@ant-design/icons";
import { Link } from "react-router-dom";

import type { ToolCallStatus } from "@/api/types";
import { formatDuration, formatTime } from "@/lib/format";

export interface ToolCardData {
  id: string;
  tool: string;
  params: Record<string, unknown>;
  status: ToolCallStatus;
  risk?: string;
  summary?: string;
  error?: string;
  operationId?: string;
  startedAt?: string;
  finishedAt?: string;
}

const statusMeta: Record<
  ToolCallStatus,
  { label: string; tone: string; icon: typeof CheckCircleOutlined }
> = {
  running: { label: "运行中", tone: "running", icon: LoadingOutlined },
  approved: { label: "已批准", tone: "approved", icon: CheckCircleOutlined },
  waiting_approval: {
    label: "等待审批",
    tone: "waiting",
    icon: ClockCircleOutlined,
  },
  executed: { label: "已执行", tone: "executed", icon: CheckCircleOutlined },
  executing: { label: "收敛中", tone: "running", icon: LoadingOutlined },
  succeeded: { label: "已执行", tone: "executed", icon: CheckCircleOutlined },
  rejected: { label: "已拒绝", tone: "rejected", icon: StopOutlined },
  failed: { label: "失败", tone: "failed", icon: CloseCircleOutlined },
};

const writeTools = new Set([
  "scale_workload",
  "restart_workload",
  "delete_pod",
  "rollback_workload",
  "exec_in_pod",
]);

function statusLabel(tool: string, status: ToolCallStatus): string {
  const base = statusMeta[status].label;
  if (!writeTools.has(tool)) return base;
  if (status === "succeeded") return "已收敛";
  if (status === "failed") return "卡住 / 失败";
  return base;
}

function elapsed(startedAt?: string, finishedAt?: string): number | undefined {
  if (!startedAt || !finishedAt) return undefined;
  return new Date(finishedAt).getTime() - new Date(startedAt).getTime();
}

export function ToolCallCard({
  call,
  compact = false,
  linkOperations = true,
}: {
  call: ToolCardData;
  compact?: boolean;
  linkOperations?: boolean;
}) {
  const meta = statusMeta[call.status];
  const Icon = meta.icon;
  const duration = elapsed(call.startedAt, call.finishedAt);
  return (
    <div
      className={`tool-card${compact ? " tool-card--compact" : ""}`}
      data-status={meta.tone}
    >
      <div className="tool-card-head">
        <span className="tool-card-icon">
          <ToolOutlined />
        </span>
        <span className="tool-card-name mono">{call.tool}</span>
        {call.risk ? (
          <span className="tool-risk" data-risk={call.risk}>
            {call.risk === "high_risk" ? "HIGH RISK" : call.risk.toUpperCase()}
          </span>
        ) : null}
        <span className="tool-status" data-tone={meta.tone}>
          <Icon spin={call.status === "running" || call.status === "executing"} />
          {statusLabel(call.tool, call.status)}
        </span>
      </div>

      {Object.keys(call.params ?? {}).length ? (
        <pre className="tool-params">
          <code>{JSON.stringify(call.params, null, 2)}</code>
        </pre>
      ) : null}

      {call.summary ? <div className="tool-summary">{call.summary}</div> : null}
      {call.error ? <div className="tool-error">{call.error}</div> : null}

      <div className="tool-card-foot">
        <span>
          {call.startedAt ? `开始 ${formatTime(call.startedAt)}` : "等待工具返回"}
        </span>
        {duration !== undefined ? <span>{formatDuration(duration)}</span> : null}
        {call.operationId && linkOperations ? (
          <Link className="tool-operation-link" to={`/approvals?op=${call.operationId}`}>
            操作 {call.operationId}
          </Link>
        ) : call.operationId ? (
          <span className="tool-operation-link">操作 {call.operationId}</span>
        ) : null}
      </div>
    </div>
  );
}

export function toolCallToCard(call: {
  id: string;
  tool: string;
  args: Record<string, unknown>;
  status: ToolCallStatus;
  risk?: string;
  result_summary?: string;
  error?: string;
  operation_id?: string;
  started_at?: string;
  finished_at?: string;
}): ToolCardData {
  return {
    id: call.id,
    tool: call.tool,
    params: call.args,
    status: call.status,
    risk: call.risk,
    summary: call.result_summary,
    error: call.error,
    operationId: call.operation_id,
    startedAt: call.started_at,
    finishedAt: call.finished_at,
  };
}
