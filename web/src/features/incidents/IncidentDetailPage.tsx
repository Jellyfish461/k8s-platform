import {
  AlertOutlined,
  ArrowRightOutlined,
  ArrowLeftOutlined,
  AuditOutlined,
  BulbOutlined,
  CheckCircleOutlined,
  ClockCircleOutlined,
  CloseCircleOutlined,
  FileTextOutlined,
  MessageOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  RobotOutlined,
  SafetyCertificateOutlined,
  ThunderboltOutlined,
  ToolOutlined,
} from "@ant-design/icons";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Alert,
  Button,
  Checkbox,
  Input,
  Modal,
  Segmented,
  Table,
  Tooltip,
  message as antdMessage,
} from "antd";
import type { ColumnsType } from "antd/es/table";
import dayjs from "dayjs";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useLocation, useParams } from "react-router-dom";

import { api } from "@/api/endpoints";
import { writeOperationOutcome } from "@/api/operationStatus";
import {
  isProtectedNamespace as isProtectedNamespaceValue,
  operationTools,
  protectedNamespaces,
  type OperationTool,
} from "@/api/generated/operations";
import type {
  Diagnosis,
  Incident,
  IncidentDetail,
  IncidentLogs,
  IncidentMetrics,
  KnowledgeEntry,
  Operation,
  Signal,
} from "@/api/types";
import { useAuth } from "@/auth/AuthProvider";
import { MetricCard } from "@/components/Charts";
import { JsonBlock } from "@/components/JsonBlock";
import {
  ConfidenceBar,
  EmptyState,
  ErrorState,
  HelpHint,
  IncidentStatusPill,
  LoadingState,
  Section,
  SeverityMark,
  StatusPill,
  SuccessNote,
  exactTime,
  relativeTime,
  type Tone,
} from "@/components/Primitives";
import { StatStrip } from "@/components/StatStrip";
import { ToolCallCard } from "@/components/ToolCallCard";
import { useChatUi } from "@/features/chat/ChatContext";
import { useAgentRun } from "@/features/chat/useAgentRun";
import { formatDuration, formatNumber } from "@/lib/format";

type Remediation = Diagnosis["remediation"][number];

const sourceLabels: Record<Signal["source"], string> = {
  alertmanager: "Alertmanager",
  kubernetes: "Kubernetes",
  inspection: "巡检",
};

const kindLabels: Record<Signal["kind"], string> = {
  alert: "告警",
  event: "事件",
  finding: "巡检发现",
};

const operationStatus: Record<string, { label: string; tone: Tone }> = {
  pending_approval: { label: "等待审批", tone: "warning" },
  approved: { label: "已批准", tone: "info" },
  rejected: { label: "已拒绝", tone: "neutral" },
  executing: { label: "收敛中", tone: "info" },
  succeeded: { label: "已执行", tone: "ok" },
  failed: { label: "执行失败", tone: "critical" },
};

function operationStatusFor(operation: { status: string; tool: string }) {
  const base = operationStatus[operation.status] ?? {
    label: operation.status,
    tone: "neutral" as Tone,
  };
  const outcome = writeOperationOutcome(operation.tool, operation.status);
  if (outcome === "converged") {
    return { label: "已收敛", tone: "ok" as Tone };
  }
  if (outcome === "stuck") {
    return { label: "卡住 / 失败", tone: "critical" as Tone };
  }
  return base;
}

const remediationStatus: Record<string, { label: string; tone: Tone }> = {
  proposed: { label: "建议", tone: "neutral" },
  started: { label: "已发起", tone: "info" },
  executed: { label: "已执行", tone: "ok" },
  rejected: { label: "已拒绝", tone: "neutral" },
  failed: { label: "失败", tone: "critical" },
};

function asOperationTool(value?: string): OperationTool | undefined {
  return operationTools.find((tool) => tool === value);
}

function isProtectedNamespace(params: Record<string, unknown>): boolean {
  return isProtectedNamespaceValue(String(params.namespace ?? ""));
}

function DetailMeta({
  label,
  children,
  mono = false,
}: {
  label: string;
  children: React.ReactNode;
  mono?: boolean;
}) {
  return (
    <div className="detail-meta-item">
      <span className="detail-meta-label">{label}</span>
      <span className={`detail-meta-value${mono ? " mono" : ""}`}>
        {children}
      </span>
    </div>
  );
}

function SignalsSection({ signals }: { signals: Signal[] }) {
  const suppressed = signals.filter((signal) => signal.suppressed).length;
  const columns: ColumnsType<Signal> = [
    {
      title: "类型",
      dataIndex: "kind",
      width: 94,
      render: (kind: Signal["kind"], signal) => (
        <div className="signal-kind-cell">
          <span className="signal-kind-label">{kindLabels[kind]}</span>
          <span className="mono">{sourceLabels[signal.source]}</span>
        </div>
      ),
    },
    {
      title: "信号",
      dataIndex: "name",
      render: (_, signal) => (
        <div className="signal-main-cell">
          <div className="signal-name-row">
            <strong>{signal.name}</strong>
            {signal.suppressed ? (
              <span className="suppressed-pill">已抑制</span>
            ) : null}
          </div>
          <p>{signal.message}</p>
          <Tooltip title={signal.fingerprint}>
            <code className="signal-fingerprint">{signal.fingerprint}</code>
          </Tooltip>
        </div>
      ),
    },
    {
      title: "级别",
      dataIndex: "severity",
      width: 82,
      render: (severity: Signal["severity"]) => (
        <SeverityMark severity={severity} compact />
      ),
    },
    {
      title: "次数",
      dataIndex: "count",
      width: 64,
      render: (count: number) => (
        <span className="signal-count">{formatNumber(count)}</span>
      ),
    },
    {
      title: "首次",
      dataIndex: "first_seen",
      width: 92,
      render: (value: string) => (
        <Tooltip title={exactTime(value)}>
          <span className="mono-meta">{relativeTime(value)}</span>
        </Tooltip>
      ),
    },
    {
      title: "末次",
      dataIndex: "last_seen",
      width: 92,
      render: (value: string) => (
        <Tooltip title={exactTime(value)}>
          <span className="mono-meta">{relativeTime(value)}</span>
        </Tooltip>
      ),
    },
    {
      title: "状态",
      dataIndex: "status",
      width: 88,
      render: (status: Signal["status"], signal) =>
        signal.suppressed ? (
          <Tooltip
            title={
              signal.suppression_reason ??
              "该信号被上游根因信号抑制，保留但不参与主视图。"
            }
          >
            <span className="suppressed-status">
              <ClockCircleOutlined /> 时间窗内抑制
            </span>
          </Tooltip>
        ) : (
          <StatusPill
            tone={
              status === "resolved"
                ? "ok"
                : signal.severity === "critical"
                  ? "critical"
                  : signal.severity === "warning"
                    ? "warning"
                    : "info"
            }
            dot
          >
            {status === "resolved" ? "已恢复" : "活跃"}
          </StatusPill>
        ),
    },
  ];

  return (
    <Section
      title={
        <>
          <AlertOutlined /> 信号
        </>
      }
      aside={`${signals.length} 条 · ${suppressed} 条抑制`}
      helpTitle="信号"
      help="告警、事件与巡检发现会按故障归并；重复信号只保留一处并累计次数，被上游根因抑制的信号会保留但弱化显示。"
      className="signals-section"
    >
      {signals.length ? (
        <Table<Signal>
          className="ops-table signal-table"
          size="small"
          rowKey="id"
          columns={columns}
          dataSource={signals}
          pagination={false}
          rowClassName={(signal) =>
            signal.suppressed ? "signal-row signal-row--suppressed" : "signal-row"
          }
        />
      ) : (
        <EmptyState
          title="还没有信号"
          copy="这个故障尚未聚合任何告警、事件或巡检发现。"
        />
      )}
    </Section>
  );
}

function DiagnosisCard({
  diagnosis,
  incident,
  canWrite,
  onRemediate,
}: {
  diagnosis?: Diagnosis;
  incident: Incident;
  canWrite: boolean;
  onRemediate: (
    diagnosis: Diagnosis,
    remediation: Remediation,
    index: number,
  ) => void;
}) {
  if (!diagnosis) {
    return (
      <div className="diagnosis-card diagnosis-card--empty">
        <EmptyState
          title="还没有这类诊断"
          copy="规则诊断会随故障自动生成；Agent 诊断需要先执行一次只读一键诊断。"
        />
      </div>
    );
  }

  const isRules = diagnosis.source === "rules";
  return (
    <div
      className={`diagnosis-card diagnosis-card--${diagnosis.source}`}
      data-source={diagnosis.source}
    >
      <div className="diagnosis-card-head">
        <div className="diagnosis-source">
          <span className="diagnosis-icon">
            {isRules ? <AuditOutlined /> : <RobotOutlined />}
          </span>
          <span>
            <strong>{isRules ? "规则诊断" : "Agent 诊断"}</strong>
            <em>
              {isRules
                ? "故障创建与信号变化时自动求值"
                : `${diagnosis.model ?? "pi agent"} · run ${diagnosis.run_id ?? "—"}`}
            </em>
          </span>
        </div>
        <span className="mono-meta">
          <Tooltip title={exactTime(diagnosis.created_at)}>
            {relativeTime(diagnosis.created_at)}
          </Tooltip>
        </span>
      </div>

      <p className="diagnosis-summary">{diagnosis.summary}</p>

      <div className="diagnosis-block">
        <div className="diagnosis-block-title">根因候选</div>
        {diagnosis.root_causes.length ? (
          <div className="root-cause-list">
            {diagnosis.root_causes.map((cause, index) => (
              <div className="root-cause" key={`${cause.cause}-${index}`}>
                <div className="root-cause-head">
                  <span className="root-cause-index">
                    {String(index + 1).padStart(2, "0")}
                  </span>
                  <strong>{cause.cause}</strong>
                  <ConfidenceBar value={cause.confidence} />
                </div>
                {cause.evidence.length ? (
                  <ul className="evidence-list">
                    {cause.evidence.map((evidence, evidenceIndex) => (
                      <li key={`${evidence.summary}-${evidenceIndex}`}>
                        <span className="evidence-kind">{evidence.kind}</span>
                        <span>{evidence.summary}</span>
                        {evidence.observed_at ? (
                          <em>{relativeTime(evidence.observed_at)}</em>
                        ) : null}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <div className="diagnosis-muted">暂无支撑证据</div>
                )}
              </div>
            ))}
          </div>
        ) : (
          <div className="diagnosis-muted">
            原因未知。按通用排查步骤收集指标、日志与资源状态后再判断。
          </div>
        )}
      </div>

      <div className="diagnosis-block">
        <div className="diagnosis-block-title">排查步骤</div>
        {diagnosis.steps.length ? (
          <ol className="diagnosis-steps">
            {diagnosis.steps.map((step) => (
              <li key={`${step.order}-${step.title}`} data-status={step.status}>
                <span className="step-marker">
                  {step.status === "completed" ? (
                    <CheckCircleOutlined />
                  ) : step.status === "failed" ? (
                    <CloseCircleOutlined />
                  ) : (
                    <ClockCircleOutlined />
                  )}
                </span>
                <span className="step-copy">
                  <strong>{step.title}</strong>
                  {step.detail ? <span>{step.detail}</span> : null}
                  {step.tool ? (
                    <code className="step-tool">{step.tool}</code>
                  ) : null}
                </span>
              </li>
            ))}
          </ol>
        ) : (
          <div className="diagnosis-muted">未记录排查步骤。</div>
        )}
      </div>

      <div className="diagnosis-block">
        <div className="diagnosis-block-title">处置建议</div>
        {diagnosis.remediation.length ? (
          <div className="remediation-list">
            {diagnosis.remediation.map((remediation, index) => {
              const tool = asOperationTool(remediation.tool);
              const alreadyStarted =
                ["started", "executed", "accepted"].includes(
                  remediation.status ?? "",
                ) || Boolean(remediation.operation_id);
              const blocked = isProtectedNamespace(remediation.params ?? {});
              const status = remediationStatus[remediation.status ?? "proposed"];
              return (
                <div className="remediation" key={remediation.id ?? index}>
                  <div className="remediation-head">
                    <strong>{remediation.title}</strong>
                    <span className="remediation-risk" data-risk={remediation.risk}>
                      {remediation.risk === "high_risk"
                        ? "HIGH RISK"
                        : (remediation.risk ?? "建议").toUpperCase()}
                    </span>
                    {status ? (
                      <StatusPill tone={status.tone}>{status.label}</StatusPill>
                    ) : null}
                  </div>
                  {remediation.description ? (
                    <p>{remediation.description}</p>
                  ) : null}
                  {remediation.tool ? (
                    <div className="remediation-tool-line">
                      <ToolOutlined />
                      <code>{remediation.tool}</code>
                      {remediation.params ? (
                        <span className="mono-meta">
                          {JSON.stringify(remediation.params)}
                        </span>
                      ) : null}
                    </div>
                  ) : null}

                  <div className="remediation-actions">
                    {remediation.operation_id ? (
                      <Link
                        className="remediation-operation-link"
                        to={`/approvals?op=${remediation.operation_id}`}
                      >
                        已发起操作 {remediation.operation_id}
                      </Link>
                    ) : null}
                    {remediation.requires_approval ? (
                      <span className="remediation-gate">
                        <SafetyCertificateOutlined /> 需人工审批
                      </span>
                    ) : null}
                    {!alreadyStarted && tool && canWrite ? (
                      <Button
                        size="small"
                        type={isRules ? "default" : "primary"}
                        icon={<ThunderboltOutlined />}
                        disabled={blocked}
                        onClick={() => onRemediate(diagnosis, remediation, index)}
                      >
                        发起处置
                      </Button>
                    ) : null}
                    {!tool && !remediation.requires_approval ? (
                      <span className="remediation-readonly">只读建议</span>
                    ) : null}
                  </div>
                  {blocked ? (
                    <div className="remediation-blocked">
                      目标 namespace 属于受保护命名空间，护栏会硬拒绝该写入。
                    </div>
                  ) : null}
                </div>
              );
            })}
          </div>
        ) : (
          <div className="diagnosis-muted">没有处置建议。</div>
        )}
      </div>

      {diagnosis.kb_refs?.length ? (
        <div className="diagnosis-kb">
          <span className="diagnosis-block-title">引用知识</span>
          <div className="tag-list">
            {diagnosis.kb_refs.map((ref) => (
              <Link className="kb-ref" to={`/knowledge?q=${encodeURIComponent(ref)}`} key={ref}>
                <FileTextOutlined /> {ref}
              </Link>
            ))}
          </div>
        </div>
      ) : null}

      {isRules ? (
        <div className="diagnosis-baseline">
          <div className="diagnosis-baseline-head">
            <BulbOutlined />
            <span>基线的下一步</span>
          </div>
          <p>
            规则引擎先给出秒级、可解释的起点；Agent 再按需用日志、指标与资源描述确认或推翻，
            写回后两种诊断并列保留。
          </p>
          <div className="diagnosis-baseline-flow">
            <span>规则诊断</span>
            <ArrowRightOutlined />
            <span>Agent 复核</span>
            <ArrowRightOutlined />
            <span>人工处置</span>
          </div>
        </div>
      ) : null}

      {incident.status === "closed" ? (
        <div className="diagnosis-closed-note">故障已关闭，处置仅作历史记录。</div>
      ) : null}
    </div>
  );
}

function TimelineSection({ detail }: { detail: IncidentDetail }) {
  const entries = [...detail.timeline].sort((a, b) =>
    a.at.localeCompare(b.at),
  );
  const iconFor = (type: IncidentDetail["timeline"][number]["type"]) => {
    switch (type) {
      case "signal":
        return <AlertOutlined />;
      case "diagnosis":
        return <AuditOutlined />;
      case "operation":
        return <ToolOutlined />;
      case "approval":
        return <SafetyCertificateOutlined />;
      case "run":
        return <PlayCircleOutlined />;
      case "change":
        return <ThunderboltOutlined />;
      case "closure":
        return <CheckCircleOutlined />;
      default:
        return <MessageOutlined />;
    }
  };

  return (
    <Section
      title="时间线"
      aside={`${entries.length} 个事件`}
      helpTitle="时间线"
      help="按时间汇总信号、变更、诊断、操作、审批与关闭记录，用来还原故障从发现到处置的完整过程。"
      className="timeline-section"
    >
      {entries.length ? (
        <ol className="incident-timeline">
          {entries.map((entry, index) => (
            <li key={entry.id} data-type={entry.type}>
              <span className="timeline-rail">
                <span className="timeline-node">{iconFor(entry.type)}</span>
                {index < entries.length - 1 ? (
                  <span className="timeline-line" />
                ) : null}
              </span>
              <span className="timeline-copy">
                <span className="timeline-head">
                  <strong>{entry.title}</strong>
                  <Tooltip title={exactTime(entry.at)}>
                    <em>{relativeTime(entry.at)}</em>
                  </Tooltip>
                </span>
                {entry.detail ? <span>{entry.detail}</span> : null}
                <span className="timeline-meta">
                  <span className="timeline-type">{entry.type}</span>
                  {entry.actor ? <span>actor {entry.actor}</span> : null}
                  {entry.status ? <span>{entry.status}</span> : null}
                  {entry.ref_id ? (
                    <code>{entry.ref_id}</code>
                  ) : null}
                </span>
              </span>
            </li>
          ))}
        </ol>
      ) : (
        <EmptyState
          title="没有时间线记录"
          copy="信号、变更、诊断、操作与审批的变化会按时间写入这里。"
        />
      )}
    </Section>
  );
}

function OperationsSection({
  operations,
  canOpenApprovals,
}: {
  operations: Operation[];
  canOpenApprovals: boolean;
}) {
  return (
    <Section
      title="相关操作"
      aside={`${operations.length} 条`}
      helpTitle="相关操作"
      help="与当前故障关联的只读工具与写入操作。写入操作会经历审批、执行与结果回写，审批不可绕过护栏。"
      className="operations-section"
    >
      {operations.length ? (
        <div className="operation-list">
          {operations.map((operation) => {
            const status = operationStatusFor(operation);
            const effectiveness =
              operation.effectiveness === "effective"
                ? { label: "有效", tone: "ok" as Tone }
                : operation.effectiveness === "ineffective"
                  ? { label: "无效", tone: "critical" as Tone }
                  : operation.effectiveness === "unknown"
                    ? { label: "无法判断", tone: "warning" as Tone }
                    : null;
            const suggestion =
              typeof operation.effectiveness_detail?.suggestion === "string"
                ? operation.effectiveness_detail.suggestion
                : "";
            return (
              <div className="operation-card" key={operation.id}>
                <div className="operation-head">
                  <code className="operation-id">{operation.id}</code>
                  <span className="operation-tool">{operation.tool}</span>
                  <StatusPill tone={status.tone} dot>
                    {status.label}
                  </StatusPill>
                  {operation.risk === "high_risk" ? (
                    <span className="operation-risk">HIGH RISK</span>
                  ) : null}
                  {effectiveness ? (
                    <StatusPill tone={effectiveness.tone} dot>
                      {effectiveness.label}
                    </StatusPill>
                  ) : null}
                  {operation.policy_note ? (
                    <span className="operation-risk">{operation.policy_note}</span>
                  ) : null}
                </div>
                <div className="operation-meta">
                  <span>
                    发起者 <strong>{operation.initiator_name ?? operation.initiator}</strong>
                  </span>
                  <span>
                    目标 <strong>{operation.target_name ?? "—"}</strong>
                  </span>
                  <span>
                    发起 <strong>{relativeTime(operation.created_at)}</strong>
                  </span>
                </div>
                <details className="operation-params">
                  <summary>参数</summary>
                  <pre>{JSON.stringify(operation.params, null, 2)}</pre>
                </details>
                {operation.approval ? (
                  <div className="operation-approval">
                    <span>
                      审批 {operation.approval.decision}
                      {operation.approval.approver
                        ? ` · ${operation.approval.approver.display_name}`
                        : ""}
                    </span>
                    {operation.approval.reason ? (
                      <em>{operation.approval.reason}</em>
                    ) : null}
                  </div>
                ) : null}
                {operation.result?.summary ? (
                  <div className="operation-result">
                    {operation.result.summary}
                  </div>
                ) : null}
                {operation.result?.error ? (
                  <div className="operation-error">
                    {operation.result.error}
                  </div>
                ) : null}
                {suggestion ? (
                  <div className="operation-error">{suggestion}</div>
                ) : null}
                <div className="operation-foot">
                  {canOpenApprovals ? (
                    <Link to={`/approvals?op=${operation.id}`}>
                      在审批队列中查看 <ArrowLeftOutlined rotate={180} />
                    </Link>
                  ) : (
                    <span className="mono-meta">操作历史只读</span>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      ) : (
        <EmptyState
          title="还没有操作"
          copy="Agent 或人发起的处置会先进入审批队列，再回写到这里。"
        />
      )}
    </Section>
  );
}

function LogsSection({
  incidentId,
  namespace,
  openedAt,
}: {
  incidentId: string;
  namespace?: string;
  openedAt: string;
}) {
  const [windowKey, setWindowKey] = useState<"30m" | "1h" | "3h">("1h");
  const minutes = windowKey === "30m" ? 30 : windowKey === "3h" ? 180 : 60;
  const hasNamespace = Boolean(namespace?.trim());
  const logsQuery = useQuery({
    queryKey: ["incident", incidentId, "logs", windowKey],
    enabled: hasNamespace,
    queryFn: () =>
      api.getIncidentLogs(incidentId, {
        from: dayjs(openedAt).subtract(minutes, "minute").toISOString(),
        to: dayjs(openedAt).add(minutes, "minute").toISOString(),
        limit: 500,
      }),
  });

  const columns: ColumnsType<IncidentLogs["entries"][number]> = [
    {
      title: "时间",
      dataIndex: "timestamp",
      width: 80,
      render: (value: string) => (
        <span className="mono-meta">{dayjs(value).format("HH:mm:ss")}</span>
      ),
    },
    {
      title: "Pod",
      dataIndex: "pod",
      width: 196,
      render: (value: string) => (
        <span className="log-pod mono" title={value}>
          {value}
        </span>
      ),
    },
    {
      title: "日志",
      dataIndex: "line",
      render: (value: string) => <code className="log-line">{value}</code>,
    },
  ];

  return (
    <Section
      title="相关日志"
      aside={
        <div className="section-aside-stack">
          <Segmented
            size="small"
            options={[
              { label: "30m", value: "30m" },
              { label: "1h", value: "1h" },
              { label: "3h", value: "3h" },
            ]}
            value={windowKey}
            onChange={(value) => setWindowKey(value as typeof windowKey)}
            disabled={!hasNamespace}
          />
          <Button
            size="small"
            type="text"
            icon={<ReloadOutlined />}
            loading={logsQuery.isFetching}
            disabled={!hasNamespace}
            onClick={() => void logsQuery.refetch()}
          />
        </div>
      }
      helpTitle="相关日志"
      help="按 Pod 与时间窗查询 Loki 日志，用于核对崩溃、重启或异常退出前的最后输出。"
      className="logs-section"
    >
      {!hasNamespace ? (
        <EmptyState
          title="缺少命名空间，日志查询不可用"
          copy="该故障未关联命名空间，平台不会发送 Loki 日志查询。"
        />
      ) : logsQuery.isLoading ? (
        <LoadingState rows={4} />
      ) : logsQuery.isError ? (
        <ErrorState
          title="日志查询失败"
          copy={
            logsQuery.error instanceof Error
              ? logsQuery.error.message
              : "Loki 暂不可达。"
          }
          onRetry={() => void logsQuery.refetch()}
        />
      ) : logsQuery.data ? (
        <>
          <div className="log-query-line">
            <span className="mono-label">LogQL</span>
            <code>{logsQuery.data.query}</code>
            <span className="mono-meta">
              {relativeTime(logsQuery.data.from)} → {relativeTime(logsQuery.data.to)}
            </span>
          </div>
          {logsQuery.data.entries.length ? (
            <Table<IncidentLogs["entries"][number]>
              className="ops-table log-table"
              size="small"
              rowKey={(entry) => `${entry.timestamp}-${entry.line}`}
              columns={columns}
              dataSource={logsQuery.data.entries}
              pagination={false}
            />
          ) : (
            <EmptyState
              title="时间窗内没有日志"
              copy={logsQuery.data.message ?? "换一个时间窗或检查 Loki 查询。"}
            />
          )}
        </>
      ) : null}
    </Section>
  );
}

function MetricsSection({
  incidentId,
  namespace,
  openedAt,
}: {
  incidentId: string;
  namespace?: string;
  openedAt: string;
}) {
  const [windowKey, setWindowKey] = useState<"30m" | "1h" | "3h">("1h");
  const minutes = windowKey === "30m" ? 30 : windowKey === "3h" ? 180 : 60;
  const hasNamespace = Boolean(namespace?.trim());
  const metricsQuery = useQuery({
    queryKey: ["incident", incidentId, "metrics", windowKey],
    enabled: hasNamespace,
    queryFn: () =>
      api.getIncidentMetrics(incidentId, {
        from: dayjs(openedAt).subtract(minutes, "minute").toISOString(),
        to: dayjs(openedAt).add(minutes, "minute").toISOString(),
        step: windowKey === "3h" ? "5m" : "1m",
      }),
  });

  return (
    <Section
      title="关键指标"
      aside={
        <div className="section-aside-stack">
          <Segmented
            size="small"
            options={[
              { label: "30m", value: "30m" },
              { label: "1h", value: "1h" },
              { label: "3h", value: "3h" },
            ]}
            value={windowKey}
            onChange={(value) => setWindowKey(value as typeof windowKey)}
            disabled={!hasNamespace}
          />
          <Button
            size="small"
            type="text"
            icon={<ReloadOutlined />}
            loading={metricsQuery.isFetching}
            disabled={!hasNamespace}
            onClick={() => void metricsQuery.refetch()}
          />
        </div>
      }
      helpTitle="关键指标"
      help="展示与故障最相关的 Prometheus 指标。时间窗切换只影响当前面板，不改变诊断结论。"
      className="metrics-section"
    >
      {!hasNamespace ? (
        <EmptyState
          title="缺少命名空间，指标查询不可用"
          copy="该故障未关联命名空间，平台不会发送 Prometheus 指标查询。"
        />
      ) : metricsQuery.isLoading ? (
        <LoadingState rows={4} />
      ) : metricsQuery.isError ? (
        <ErrorState
          title="指标查询失败"
          copy={
            metricsQuery.error instanceof Error
              ? metricsQuery.error.message
              : "Prometheus 暂不可达。"
          }
          onRetry={() => void metricsQuery.refetch()}
        />
      ) : metricsQuery.data ? (
        metricsQuery.data.series.length ? (
          <div className="chart-grid">
            {metricsQuery.data.series.map((series) => (
              <MetricCard
                series={series}
                key={series.key}
                tone={
                  series.key.includes("restart")
                    ? "critical"
                    : series.key.includes("memory")
                      ? "info"
                      : "teal"
                }
              />
            ))}
          </div>
        ) : (
          <EmptyState
            title="没有指标数据"
            copy={metricsQuery.data.message ?? "当前时间窗没有匹配的序列。"}
          />
        )
      ) : null}
    </Section>
  );
}

function CloseIncidentModal({
  incidentId,
  knowledgeRefs,
  open,
  onClose,
}: {
  incidentId: string;
  knowledgeRefs: NonNullable<IncidentDetail["knowledge_refs"]>;
  open: boolean;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const [conclusion, setConclusion] = useState("");
  const [diagnosisConfirmed, setDiagnosisConfirmed] = useState<"unset" | "yes" | "no">("unset");
  const [diagnosisNote, setDiagnosisNote] = useState("");
  const [knowledgeUseful, setKnowledgeUseful] = useState<Record<string, boolean>>({});
  const [generateCaseDraft, setGenerateCaseDraft] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const mutation = useMutation({
    mutationFn: () =>
      api.closeIncident(incidentId, {
        conclusion,
        diagnosis_confirmed:
          diagnosisConfirmed === "unset" ? undefined : diagnosisConfirmed === "yes",
        diagnosis_note: diagnosisNote.trim() || undefined,
        knowledge_useful: Object.keys(knowledgeUseful).length
          ? Object.entries(knowledgeUseful).map(([key, useful]) => {
              const [source, entryId] = key.split("\u0000");
              return {
                entry_id: entryId ?? "",
                source: source === "rule" ? ("rule" as const) : ("agent_search" as const),
                useful,
              };
            })
          : undefined,
        generate_case_draft: generateCaseDraft,
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["incident", incidentId] });
      void queryClient.invalidateQueries({ queryKey: ["incidents"] });
      antdMessage.success("故障已关闭");
      setConclusion("");
      setDiagnosisConfirmed("unset");
      setDiagnosisNote("");
      setKnowledgeUseful({});
      setGenerateCaseDraft(false);
      setError(null);
      onClose();
    },
    onError: (reason) => {
      setError(reason instanceof Error ? reason.message : "关闭失败");
    },
  });

  useEffect(() => {
    if (open) {
      setConclusion("");
      setDiagnosisConfirmed("unset");
      setDiagnosisNote("");
      setKnowledgeUseful({});
      setGenerateCaseDraft(false);
      setError(null);
    }
  }, [open]);

  return (
    <Modal
      title="手动关闭故障"
      open={open}
      onCancel={onClose}
      okText="关闭故障"
      cancelText="取消"
      confirmLoading={mutation.isPending}
      okButtonProps={{ disabled: !conclusion.trim() }}
      onOk={() => mutation.mutate()}
    >
      <p className="modal-copy">
        关闭后该故障不再计入未关闭列表。请填写结论，说明恢复方式或为何可以结束排障。
      </p>
      <Input.TextArea
        rows={4}
        value={conclusion}
        onChange={(event) => setConclusion(event.target.value)}
        placeholder="例：回滚后连续 10 分钟无新告警，Pod 已恢复 Ready。"
        maxLength={500}
        showCount
      />
      <div className="modal-block">
        <div className="modal-copy">诊断结论是否确认？</div>
        <Segmented
          value={diagnosisConfirmed}
          onChange={(value) => setDiagnosisConfirmed(value as "unset" | "yes" | "no")}
          options={[
            { label: "未标记", value: "unset" },
            { label: "已确认", value: "yes" },
            { label: "未确认", value: "no" },
          ]}
        />
        <Input
          style={{ marginTop: 8 }}
          value={diagnosisNote}
          onChange={(event) => setDiagnosisNote(event.target.value)}
          placeholder="诊断反馈备注（可选）"
          maxLength={300}
        />
      </div>
      {knowledgeRefs.length ? (
        <div className="modal-block">
          <div className="modal-copy">本次排障引用的知识是否有用？</div>
          {knowledgeRefs.map((ref) => (
            <div className="kb-feedback-row" key={`${ref.source}-${ref.entry_id}`}>
              <span>
                <span className="mono">{ref.entry_id}</span>
                {ref.title ? ` · ${ref.title}` : ""}
                <span className="quiet">（{ref.source === "rule" ? "规则引用" : "Agent 检索"}）</span>
              </span>
              <Segmented
                size="small"
                value={
                  knowledgeUseful[`${ref.source}\u0000${ref.entry_id}`] === undefined
                    ? "unset"
                    : knowledgeUseful[`${ref.source}\u0000${ref.entry_id}`]
                      ? "useful"
                      : "useless"
                }
                onChange={(value) =>
                  setKnowledgeUseful((current) => {
                    const next = { ...current };
                    const key = `${ref.source}\u0000${ref.entry_id}`;
                    if (value === "unset") delete next[key];
                    else next[key] = value === "useful";
                    return next;
                  })
                }
                options={[
                  { label: "未标记", value: "unset" },
                  { label: "有用", value: "useful" },
                  { label: "没用", value: "useless" },
                ]}
              />
            </div>
          ))}
        </div>
      ) : null}
      <Checkbox
        checked={generateCaseDraft}
        onChange={(event) => setGenerateCaseDraft(event.target.checked)}
      >
        关闭后生成结构化案例草稿（不自动发布）
      </Checkbox>
      {error ? <Alert type="error" showIcon message={error} /> : null}
    </Modal>
  );
}

function CaseDraftModal({
  incident,
  open,
  onClose,
}: {
  incident: Incident;
  open: boolean;
  onClose: () => void;
}) {
  const [title, setTitle] = useState(`案例：${incident.title}`);
  const [includeSignals, setIncludeSignals] = useState(true);
  const [includeDiagnoses, setIncludeDiagnoses] = useState(true);
  const [includeOperations, setIncludeOperations] = useState(true);
  const [created, setCreated] = useState<KnowledgeEntry | null>(null);
  const [error, setError] = useState<string | null>(null);
  const mutation = useMutation({
    mutationFn: () =>
      api.createIncidentCaseDraft(incident.id, {
        title,
        include_signals: includeSignals,
        include_diagnoses: includeDiagnoses,
        include_operations: includeOperations,
      }),
    onSuccess: (entry) => {
      setCreated(entry);
      setError(null);
    },
    onError: (reason) => {
      setError(reason instanceof Error ? reason.message : "沉淀失败");
    },
  });

  useEffect(() => {
    if (open) {
      setCreated(null);
      setError(null);
      setTitle(`案例：${incident.title}`);
    }
  }, [incident.title, open]);

  return (
    <Modal
      title="沉淀为案例"
      open={open}
      onCancel={() => {
        setCreated(null);
        onClose();
      }}
      footer={
        created
          ? [
              <Button key="close" onClick={onClose}>
                关闭
              </Button>,
              <Link key="open" to={`/knowledge?q=${encodeURIComponent(created.id)}`}>
                <Button type="primary" onClick={onClose}>
                  打开知识库
                </Button>
              </Link>,
            ]
          : undefined
      }
      okText="生成案例草稿"
      cancelText="取消"
      confirmLoading={mutation.isPending}
      okButtonProps={{ disabled: !title.trim() }}
      onOk={() => mutation.mutate()}
    >
      {created ? (
        <SuccessNote>
          案例草稿已创建：{created.title}。它已关联原故障 {incident.id}。
        </SuccessNote>
      ) : (
        <>
          <p className="modal-copy">
            将故障结论、诊断与操作整理为案例草稿，后续可在知识库补充正文与标签。
          </p>
          <label className="modal-field">
            <span>标题</span>
            <Input
              value={title}
              onChange={(event) => setTitle(event.target.value)}
              maxLength={120}
            />
          </label>
          <div className="modal-checks">
            <Checkbox
              checked={includeSignals}
              onChange={(event) => setIncludeSignals(event.target.checked)}
            >
              包含信号
            </Checkbox>
            <Checkbox
              checked={includeDiagnoses}
              onChange={(event) => setIncludeDiagnoses(event.target.checked)}
            >
              包含诊断
            </Checkbox>
            <Checkbox
              checked={includeOperations}
              onChange={(event) => setIncludeOperations(event.target.checked)}
            >
              包含操作
            </Checkbox>
          </div>
          {error ? <Alert type="error" showIcon message={error} /> : null}
        </>
      )}
    </Modal>
  );
}

interface RemediationTarget {
  diagnosis: Diagnosis;
  remediation: Remediation;
  index: number;
}

function RemediationModal({
  incident,
  target,
  onClose,
}: {
  incident: Incident;
  target: RemediationTarget | null;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const [created, setCreated] = useState<Operation | null>(null);
  const [error, setError] = useState<string | null>(null);
  const tool = asOperationTool(target?.remediation.tool);
  const params = target?.remediation.params ?? {};
  const blocked = isProtectedNamespace(params);
  const mutation = useMutation({
    mutationFn: () => {
      if (!target || !tool) throw new Error("处置缺少可执行的工具或参数");
      return api.createRemediationOperation({
        incident_id: incident.id,
        diagnosis_id: target.diagnosis.id,
        remediation_index: target.index,
        tool,
        target_id: incident.target_id,
        params,
        expected_effect: target.remediation.description,
      });
    },
    onSuccess: (operation) => {
      setCreated(operation);
      setError(null);
      void queryClient.invalidateQueries({ queryKey: ["incident", incident.id] });
      void queryClient.invalidateQueries({ queryKey: ["approvals"] });
    },
    onError: (reason) => {
      setError(reason instanceof Error ? reason.message : "发起处置失败");
    },
  });

  useEffect(() => {
    if (target) {
      setCreated(null);
      setError(null);
    }
  }, [target]);

  return (
    <Modal
      title="发起处置"
      open={Boolean(target)}
      onCancel={() => {
        setCreated(null);
        onClose();
      }}
      footer={
        created
          ? [
              <Button key="close" onClick={onClose}>
                关闭
              </Button>,
              <Link key="approval" to={`/approvals?op=${created.id}`}>
                <Button type="primary" onClick={onClose}>
                  打开审批队列
                </Button>
              </Link>,
            ]
          : undefined
      }
      okText="创建待审批操作"
      cancelText="取消"
      confirmLoading={mutation.isPending}
      okButtonProps={{ disabled: !tool || blocked }}
      onOk={() => mutation.mutate()}
    >
      {created ? (
        <div className="remediation-created">
          <SuccessNote>
            操作 {created.id} 已创建，正在等待审批。批准前不会对集群产生任何变更。
          </SuccessNote>
          <div className="remediation-created-meta">
            <span>工具 <code>{created.tool}</code></span>
            <span>状态 <StatusPill tone="warning" dot>等待审批</StatusPill></span>
            <span>目标 <strong>{created.target_name ?? "—"}</strong></span>
          </div>
        </div>
      ) : target ? (
        <>
          <p className="modal-copy">
            该操作会创建一条待审批记录。审批通过后由平台执行器执行；发起者不能审批自己的操作。
          </p>
          <div className="remediation-modal-summary">
            <div>
              <span className="mono-label">工具</span>
              <code>{target.remediation.tool ?? "—"}</code>
            </div>
            <div>
              <span className="mono-label">关联诊断</span>
              <span>{target.diagnosis.source === "rules" ? "规则诊断" : "Agent 诊断"}</span>
            </div>
            <div>
              <span className="mono-label">目标</span>
              <span>{incident.target_name ?? "—"}</span>
            </div>
          </div>
          <p className="remediation-modal-title">{target.remediation.title}</p>
          <JsonBlock value={params} title="操作参数" maxHeight={220} />
          {blocked ? (
            <Alert
              type="error"
              showIcon
              message="受保护命名空间，护栏会拒绝该操作"
              description={`${protectedNamespaces.join(" 与 ")} 的写入在工具层硬编码禁止，无法通过审批绕过。`}
            />
          ) : (
            <Alert
              type="warning"
              showIcon
              message="尚未执行"
              description="创建后仅进入审批队列；在审批者批准前，集群不会发生变化。"
            />
          )}
          {error ? <Alert type="error" showIcon message={error} /> : null}
        </>
      ) : null}
    </Modal>
  );
}

function ResearchNotesSection({
  notes,
}: {
  notes: NonNullable<IncidentDetail["research_notes"]>;
}) {
  if (!notes.length) return null;
  return (
    <Section
      title={
        <>
          <FileTextOutlined /> 研究笔记
          <span className="run-mode-chip">{notes.length} 条</span>
        </>
      }
      helpTitle="研究笔记"
      help="一键诊断前由只读研究子运行检索知识库与故障史生成；每条发现必须带知识条目或故障引用。"
      className="research-notes-section"
    >
      <div className="research-notes">
        {notes.map((note) => (
          <article className="research-note" key={note.id}>
            <div className="research-note-head">
              <span>{exactTime(note.created_at)}</span>
              <span className="mono">{note.id}</span>
            </div>
            <p className="research-note-summary">{note.summary}</p>
            <ul className="research-note-findings">
              {note.findings.map((finding, index) => (
                <li key={`${note.id}-${index}`}>
                  <strong>{finding.claim}</strong>
                  <p>{finding.evidence}</p>
                  <div className="research-note-refs">
                    {finding.knowledge_entry_ids.length ? (
                      <span>
                        知识：
                        {finding.knowledge_entry_ids.map((entryId) => (
                          <Link
                            key={entryId}
                            to={`/knowledge?entry=${encodeURIComponent(entryId)}`}
                          >
                            {entryId}
                          </Link>
                        ))}
                      </span>
                    ) : null}
                    {finding.incident_ids.length ? (
                      <span>
                        故障：
                        {finding.incident_ids.map((incidentId) => (
                          <Link
                            key={incidentId}
                            to={`/incidents/${incidentId}`}
                          >
                            {incidentId}
                          </Link>
                        ))}
                      </span>
                    ) : null}
                  </div>
                </li>
              ))}
            </ul>
          </article>
        ))}
      </div>
    </Section>
  );
}

function RunPanel({
  run,
  onStart,
  disabled,
}: {
  run: ReturnType<typeof useAgentRun>;
  onStart: () => void;
  disabled: boolean;
}) {
  if (run.phase === "idle") return null;
  const starting = run.phase === "starting";
  const researchLinked = Boolean(run.run?.research_run_id);
  const runGuide = starting
    ? "一键诊断只读排查；若显式开启研究子运行，会先检索知识库与故障史并把带引用的笔记交给诊断主运行，研究失败时直接降级。"
    : researchLinked
      ? "本次一键诊断已关联只读研究子运行：研究先检索知识库与故障史，再把有效的带引用笔记交给只读诊断主运行；研究失败时直接降级。"
      : "本次一键诊断未关联研究子运行；研究子运行仅在显式开启时启用。";
  const runHelpSuffix = "运行中的文本与工具卡片实时出现，结果会写回为 Agent 诊断；写入建议仍需另走审批。";
  const statusLabel: Record<string, string> = {
    starting: "启动中",
    running: "正在运行",
    completed: "已完成",
    aborted: "已中止",
    failed: "失败",
  };
  return (
    <Section
      title={
        <>
          <RobotOutlined /> Agent 运行
          <span className="run-mode-chip">
            {researchLinked ? "research + diagnose · 只读工具" : "diagnose · 只读工具"}
          </span>
        </>
      }
      helpTitle="Agent 运行"
      help={`${runGuide}${runHelpSuffix}`}
      aside={
        <div className="run-head-actions">
          <span className="run-status" data-phase={run.phase}>
            {run.running ? <span className="run-pulse" /> : null}
            {statusLabel[run.phase] ?? run.phase}
          </span>
          {run.phase === "running" && run.run ? (
            <Button
              size="small"
              danger
              icon={<CloseCircleOutlined />}
              onClick={() => void run.abort()}
            >
              中止
            </Button>
          ) : run.phase === "starting" ? null : (
            <Button size="small" onClick={onStart} disabled={disabled}>
              再次诊断
            </Button>
          )}
        </div>
      }
      className="run-section"
    >
      <div className="run-body">
        <div className="run-meta">
          <span>run {run.run?.id ?? "—"}</span>
          <span>tool calls {run.tools.length}</span>
          {run.statusMessage ? <span>{run.statusMessage}</span> : null}
          {run.error ? <span className="text-critical">{run.error}</span> : null}
        </div>
        {run.text ? (
          <div className="run-text">{run.text}</div>
        ) : run.running ? (
          <div className="run-thinking">
            <span className="dot dot--live" />
            Agent 正在读取故障上下文并调用只读工具…
          </div>
        ) : null}
        {run.tools.length ? (
          <div className="run-tools">
            {run.tools.map((tool) => (
              <ToolCallCard call={tool} key={tool.id} />
            ))}
          </div>
        ) : null}
        {run.phase === "completed" && run.diagnosis ? (
          <div className="run-completed-note">
            <CheckCircleOutlined /> Agent 诊断已写回故障，处置提议已更新。
            {run.summary ? <span>{run.summary}</span> : null}
          </div>
        ) : null}
      </div>
    </Section>
  );
}

export function IncidentDetailPage() {
  const { incidentId = "" } = useParams();
  const location = useLocation();
  const queryClient = useQueryClient();
  const { user } = useAuth();
  const { openChat, setContext } = useChatUi();
  const canWrite = user?.role !== "viewer";
  const canOpenApprovals = user?.role === "admin" || user?.role === "approver";

  const [closeOpen, setCloseOpen] = useState(false);
  const [caseOpen, setCaseOpen] = useState(false);
  const [remediationTarget, setRemediationTarget] =
    useState<RemediationTarget | null>(null);

  const detailQuery = useQuery({
    queryKey: ["incident", incidentId],
    queryFn: () => api.getIncident(incidentId),
    enabled: Boolean(incidentId),
    refetchInterval: (query) => {
      const detail = query.state.data as IncidentDetail | undefined;
      return detail?.incident.status === "closed" ? false : 30_000;
    },
  });

  const refreshDetail = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: ["incident", incidentId] });
    void queryClient.invalidateQueries({ queryKey: ["incidents"] });
  }, [incidentId, queryClient]);

  const run = useAgentRun({
    onCompleted: () => {
      window.setTimeout(refreshDetail, 150);
    },
    onDiagnosis: () => {
      window.setTimeout(refreshDetail, 150);
    },
  });

  const pendingOperationIds = useMemo(
    () =>
      (detailQuery.data?.operations ?? [])
        .filter((operation) => operation.status === "pending_approval")
        .map((operation) => operation.id),
    [detailQuery.data?.operations],
  );
  const pendingOperationsQuery = useQuery({
    queryKey: ["operations", "incident-live", pendingOperationIds],
    queryFn: () =>
      Promise.all(pendingOperationIds.map((operationId) => api.getOperation(operationId))),
    enabled: pendingOperationIds.length > 0,
    refetchInterval: 3_000,
  });
  const settledOperations = useRef(new Set<string>());
  useEffect(() => {
    const live = pendingOperationsQuery.data;
    if (!live?.length) return;
    const finished = live.filter(
      (operation) =>
        operation.status !== "pending_approval" &&
        operation.status !== "executing" &&
        !settledOperations.current.has(operation.id),
    );
    if (!finished.length) return;
    finished.forEach((operation) => settledOperations.current.add(operation.id));
    window.setTimeout(refreshDetail, 150);
  }, [pendingOperationsQuery.data, refreshDetail]);
  const detail = useMemo(() => {
    const base = detailQuery.data;
    if (!base || !pendingOperationsQuery.data) return base;
    const live = new Map(pendingOperationsQuery.data.map((operation) => [operation.id, operation]));
    return {
      ...base,
      operations: base.operations.map((operation) => live.get(operation.id) ?? operation),
    };
  }, [detailQuery.data, pendingOperationsQuery.data]);
  const incident = detail?.incident;

  useEffect(() => {
    if (!incident) return;
    setContext({
      type: "incident",
      id: incident.id,
      label: `当前针对故障 #${incident.id}`,
    });
    return () => {
      setContext({ type: "none", label: "工作台" });
    };
  }, [incident?.id, setContext]);

  const diagnoses = useMemo(() => {
    if (!detail) return { rules: undefined, agent: undefined, count: 0 };
    const merged = [...detail.diagnoses];
    if (run.diagnosis && !merged.some((item) => item.id === run.diagnosis?.id)) {
      merged.push(run.diagnosis);
    }
    const sorted = merged.sort((a, b) =>
      b.created_at.localeCompare(a.created_at),
    );
    return {
      rules: sorted.find((diagnosis) => diagnosis.source === "rules"),
      agent: sorted.find((diagnosis) => diagnosis.source === "agent"),
      count: merged.length,
    };
  }, [detail, run.diagnosis]);

  const startDiagnosis = () => {
    if (!incident) return;
    void run
      .start({
        mode: "diagnose",
        prompt: `请对故障 ${incident.id}（${incident.title}）执行只读一键诊断，给出根因候选、排查步骤与处置建议。`,
        incident_id: incident.id,
        page_context: {
          route: location.pathname,
          page_title: `故障 ${incident.id}`,
          incident_id: incident.id,
          summary: `当前针对故障 #${incident.id}`,
        },
      })
      .catch(() => undefined);
  };

  const openChatForIncident = () => {
    if (!incident) return;
    openChat({
      type: "incident",
      id: incident.id,
      label: `当前针对故障 #${incident.id}`,
    });
  };

  if (detailQuery.isLoading) {
    return (
      <div className="incidents-page incident-detail-page">
        <Link className="detail-back" to="/incidents">
          <ArrowLeftOutlined /> 返回故障列表
        </Link>
        <div className="surface">
          <LoadingState rows={10} />
        </div>
      </div>
    );
  }

  if (detailQuery.isError || !detail || !incident) {
    return (
      <div className="incidents-page incident-detail-page">
        <Link className="detail-back" to="/incidents">
          <ArrowLeftOutlined /> 返回故障列表
        </Link>
        <div className="surface">
          <ErrorState
            title="故障详情暂时不可用"
            copy={
              detailQuery.error instanceof Error
                ? detailQuery.error.message
                : "无法读取这个故障。"
            }
            onRetry={() => void detailQuery.refetch()}
          />
        </div>
      </div>
    );
  }

  const suppressed = detail.signals.filter((signal) => signal.suppressed).length;
  const activeSignals = detail.signals.filter(
    (signal) => signal.status === "active" && !signal.suppressed,
  ).length;
  const pendingOperations = detail.operations.filter(
    (operation) => operation.status === "pending_approval",
  ).length;

  return (
    <div className="incidents-page incident-detail-page">
      <Link className="detail-back" to="/incidents">
        <ArrowLeftOutlined /> 返回故障列表
      </Link>

      <header className="incident-detail-head">
        <div className="detail-kicker-row">
          <span className="page-kicker">INCIDENT</span>
          <span className="mono detail-id">{incident.id}</span>
          <SeverityMark severity={incident.severity} />
          <IncidentStatusPill status={incident.status} />
          {incident.links_to_previous.length ? (
            <span className="recurrence-mark">
              复发自{" "}
              {incident.links_to_previous.map((id, index) => (
                <span key={id}>
                  {index ? "、" : ""}
                  <Link to={`/incidents/${id}`}>{id}</Link>
                </span>
              ))}
            </span>
          ) : null}
        </div>
        <div className="detail-title-area">
          <div>
            <h1>{incident.title}</h1>
            {incident.summary ? <p>{incident.summary}</p> : null}
          </div>
          <div className="detail-actions">
            <Button icon={<MessageOutlined />} onClick={openChatForIncident}>
              问 Agent
            </Button>
            <Button
              type="primary"
              icon={<ThunderboltOutlined />}
              disabled={run.running || incident.status === "closed"}
              loading={run.phase === "starting"}
              onClick={startDiagnosis}
            >
              {run.running ? "正在诊断" : "一键诊断"}
            </Button>
            {incident.status !== "closed" && canWrite ? (
              <Button onClick={() => setCloseOpen(true)}>关闭故障</Button>
            ) : null}
            {incident.status === "closed" && canWrite ? (
              <Button onClick={() => setCaseOpen(true)}>沉淀为案例</Button>
            ) : null}
            {incident.status === "closed" && !canWrite ? (
              <Button disabled title="只有管理员或审批者可以沉淀案例">
                沉淀为案例
              </Button>
            ) : null}
            <Tooltip title="刷新详情">
              <Button
                icon={<ReloadOutlined />}
                loading={detailQuery.isFetching}
                onClick={() => void detailQuery.refetch()}
              />
            </Tooltip>
            <HelpHint title="故障详情">
              同时查看信号、规则诊断与 Agent 诊断。一键诊断只运行只读工具；
              处置提议必须发起为操作并经人工审批。
            </HelpHint>
          </div>
        </div>

        <div className="detail-meta-grid">
          <DetailMeta label="namespace" mono>
            {incident.namespace ?? "—"}
          </DetailMeta>
          <DetailMeta label="workload" mono>
            {incident.workload ?? "—"}
          </DetailMeta>
          <DetailMeta label="node" mono>
            {incident.node ?? "—"}
          </DetailMeta>
          <DetailMeta label="目标">{incident.target_name ?? "—"}</DetailMeta>
          <DetailMeta label="开启">
            <Tooltip title={exactTime(incident.opened_at)}>
              {relativeTime(incident.opened_at)}
            </Tooltip>
          </DetailMeta>
          <DetailMeta label="最近信号">
            <Tooltip title={exactTime(incident.last_signal_at)}>
              {relativeTime(incident.last_signal_at)}
            </Tooltip>
          </DetailMeta>
        </div>
          <div className="detail-group-key">
            <span className="detail-meta-label">group_key</span>
            <code>{incident.group_key}</code>
          </div>
      </header>

      {incident.status === "closed" ? (
        <div className="incident-closed-banner">
          <CheckCircleOutlined />
          <div>
            <strong>
              故障已关闭
              {incident.close_method === "manual"
                ? " · 手动关闭"
                : incident.close_method === "automatic"
                  ? " · 自动关闭"
                  : ""}
              {incident.closed_by
                ? ` · ${incident.closed_by.display_name}`
                : ""}
              {incident.closed_at ? ` · ${exactTime(incident.closed_at)}` : ""}
            </strong>
            <p>{incident.resolution ?? "未记录关闭结论。"}</p>
          </div>
        </div>
      ) : null}

      <StatStrip
        items={[
          {
            label: "聚合信号",
            value: formatNumber(detail.signals.length),
            note: `${activeSignals} 条活跃 · ${suppressed} 条抑制`,
            tone: "critical",
          },
          {
            label: "诊断",
            value: formatNumber(diagnoses.count),
            note: `${diagnoses.rules ? "规则" : "无规则"} / ${diagnoses.agent ? "Agent" : "无 Agent"}`,
            tone: "info",
          },
          {
            label: "相关操作",
            value: formatNumber(detail.operations.length),
            note: `${pendingOperations} 条等待审批`,
            tone: "warning",
          },
          {
            label: "持续时间",
            value: formatDuration(
              (incident.closed_at ? dayjs(incident.closed_at) : dayjs()).diff(
                dayjs(incident.opened_at),
              ),
            ),
            note: incident.closed_at ? "已封口" : "持续收敛中",
            tone: "neutral",
          },
        ]}
      />

      <SignalsSection signals={detail.signals} />

      <div className="diagnosis-layout">
        <div className="diagnosis-column">
          <div className="diagnosis-column-head">
            <span className="diagnosis-column-kicker">BASELINE</span>
            <strong>规则诊断</strong>
            <HelpHint title="规则诊断">
              规则随故障创建与信号变化自动求值；零命中也会产出“原因未知 + 通用步骤”兜底。
            </HelpHint>
          </div>
          <DiagnosisCard
            diagnosis={diagnoses.rules}
            incident={incident}
            canWrite={canWrite}
            onRemediate={(diagnosis, remediation, index) =>
              setRemediationTarget({ diagnosis, remediation, index })
            }
          />
        </div>
        <div className="diagnosis-column">
          <div className="diagnosis-column-head">
            <span className="diagnosis-column-kicker">PI AGENT</span>
            <strong>Agent 诊断</strong>
            <HelpHint title="Agent 诊断">
              只读工具排查；diagnose 模式下写入工具不可见，结果会与规则诊断并列写回故障。
            </HelpHint>
          </div>
          <DiagnosisCard
            diagnosis={diagnoses.agent}
            incident={incident}
            canWrite={canWrite}
            onRemediate={(diagnosis, remediation, index) =>
              setRemediationTarget({ diagnosis, remediation, index })
            }
          />
        </div>
      </div>

      {detail.research_notes?.length ? (
        <ResearchNotesSection notes={detail.research_notes} />
      ) : null}

      <RunPanel
        run={run}
        onStart={startDiagnosis}
        disabled={incident.status === "closed"}
      />

      <div className="observability-grid">
        <LogsSection
          incidentId={incident.id}
          namespace={incident.namespace}
          openedAt={incident.opened_at}
        />
        <MetricsSection
          incidentId={incident.id}
          namespace={incident.namespace}
          openedAt={incident.opened_at}
        />
      </div>

      <div className="detail-bottom-grid">
        <TimelineSection detail={detail} />
        <OperationsSection
          operations={detail.operations}
          canOpenApprovals={canOpenApprovals}
        />
      </div>

      <div className="detail-foot">
        <span className="mono">incident {incident.id}</span>
      </div>

      <CloseIncidentModal
        incidentId={incident.id}
        knowledgeRefs={detail.knowledge_refs ?? []}
        open={closeOpen}
        onClose={() => setCloseOpen(false)}
      />
      <CaseDraftModal
        incident={incident}
        open={caseOpen}
        onClose={() => setCaseOpen(false)}
      />
      <RemediationModal
        incident={incident}
        target={remediationTarget}
        onClose={() => setRemediationTarget(null)}
      />
    </div>
  );
}
