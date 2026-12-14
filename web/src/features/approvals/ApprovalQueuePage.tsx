import {
  AuditOutlined,
  CheckCircleOutlined,
  ClockCircleOutlined,
  CloseCircleOutlined,
  LinkOutlined,
  ReloadOutlined,
  RobotOutlined,
  SafetyCertificateOutlined,
  StopOutlined,
  ToolOutlined,
  UserOutlined,
  WarningOutlined,
} from "@ant-design/icons";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Alert, Button, Form, Input, Modal, message } from "antd";
import dayjs from "dayjs";
import { useEffect, useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";

import { ApiError } from "@/api/client";
import { protectedNamespaces } from "@/api/generated/operations";
import { api } from "@/api/endpoints";
import type { Operation, User } from "@/api/types";
import { useAuth } from "@/auth/AuthProvider";
import { JsonBlock } from "@/components/JsonBlock";
import {
  EmptyState,
  ErrorState,
  HelpHint,
  LoadingState,
  PageHead,
  StatusPill,
  exactTime,
  relativeTime,
  type Tone,
} from "@/components/Primitives";
import { StatStrip } from "@/components/StatStrip";
import { formatDuration } from "@/lib/format";

type OperationStatus = Operation["status"];
type DecisionAction = "approve" | "reject";

const toolLabels: Record<string, string> = {
  rollback_workload: "回滚工作负载",
  restart_workload: "重启工作负载",
  scale_workload: "扩缩容工作负载",
  delete_pod: "删除 Pod",
  exec_in_pod: "进入容器执行",
};

const statusMeta: Record<
  OperationStatus,
  { label: string; tone: Tone }
> = {
  pending_approval: { label: "待审批", tone: "warning" },
  approved: { label: "已批准", tone: "info" },
  rejected: { label: "已拒绝", tone: "neutral" },
  executing: { label: "收敛中", tone: "info" },
  succeeded: { label: "已执行", tone: "ok" },
  failed: { label: "执行失败", tone: "critical" },
  cancelled: { label: "已取消", tone: "neutral" },
};

const writeTools = new Set([
  "scale_workload",
  "restart_workload",
  "delete_pod",
  "rollback_workload",
  "exec_in_pod",
]);

function operationStatusFor(operation: Operation) {
  const base = statusMeta[operation.status];
  if (!writeTools.has(operation.tool)) return base;
  if (operation.status === "succeeded") return { label: "已收敛", tone: "ok" as Tone };
  if (operation.status === "failed") return { label: "卡住 / 失败", tone: "critical" as Tone };
  return base;
}

const decisionLabels: Record<string, string> = {
  pending: "等待决定",
  approved: "已批准",
  rejected: "已拒绝",
};

function toolLabel(tool: string): string {
  return toolLabels[tool] ?? tool;
}

function riskLabel(risk: Operation["risk"]): string {
  if (risk === "high_risk") return "高危";
  if (risk === "write") return "写入";
  return "只读";
}

function initiatorLabel(operation: Operation): string {
  if (operation.initiator_kind === "agent") {
    return operation.initiator_name ?? "Agent 会话";
  }
  if (operation.initiator_kind === "system") return "平台自身";
  return operation.initiator_name ?? operation.initiator;
}

function initiatorIcon(operation: Operation) {
  if (operation.initiator_kind === "agent") return <RobotOutlined />;
  if (operation.initiator_kind === "system") return <SafetyCertificateOutlined />;
  return <UserOutlined />;
}

function ageLabel(operation: Operation): string {
  return relativeTime(operation.created_at);
}

function isToday(value?: string): boolean {
  return Boolean(value && dayjs(value).isSame(dayjs(), "day"));
}

export function ApprovalQueuePage() {
  const { user } = useAuth();
  const queryClient = useQueryClient();
  const [searchParams, setSearchParams] = useSearchParams();
  const [action, setAction] = useState<DecisionAction | null>(null);
  const [formError, setFormError] = useState<string | null>(null);
  const [form] = Form.useForm<{ reason?: string }>();

  const pendingQuery = useQuery({
    queryKey: ["approvals", "pending"],
    queryFn: () => api.listApprovals({ page: 1, page_size: 50 }),
  });

  const historyQuery = useQuery({
    queryKey: ["operations", "recent"],
    queryFn: () => api.listOperations({ page: 1, page_size: 30 }),
  });

  const pending = pendingQuery.data?.items ?? [];
  const selectedId = searchParams.get("op");

  const operationQuery = useQuery({
    queryKey: ["operation", selectedId],
    queryFn: () => api.getOperation(selectedId!),
    enabled: Boolean(selectedId),
    placeholderData: pending.find((operation) => operation.id === selectedId),
  });

  const selected = operationQuery.data;

  useEffect(() => {
    if (!selectedId && pending.length > 0) {
      setSearchParams({ op: pending[0].id }, { replace: true });
    }
  }, [pending, selectedId, setSearchParams]);

  const recent = useMemo(() => {
    return (historyQuery.data?.items ?? []).filter(
      (operation) => operation.status !== "pending_approval",
    );
  }, [historyQuery.data]);

  const stats = useMemo(() => {
    const highRisk = pending.filter((operation) => operation.high_risk).length;
    const longWaiting = pending.filter(
      (operation) => dayjs().diff(dayjs(operation.created_at), "minute") >= 15,
    ).length;
    const decidedToday = recent.filter((operation) =>
      isToday(operation.approval?.decided_at),
    ).length;
    return { highRisk, longWaiting, decidedToday };
  }, [pending, recent]);

  const decisionMutation = useMutation({
    mutationFn: async ({
      operation,
      kind,
      reason,
    }: {
      operation: Operation;
      kind: DecisionAction;
      reason?: string;
    }) => {
      if (kind === "approve") {
        return api.approveOperation(operation.id, {
          decision: "approved",
          reason: reason?.trim() || undefined,
        });
      }
      return api.rejectOperation(operation.id, {
        decision: "rejected",
        reason: reason?.trim(),
      });
    },
    onSuccess: (operation, variables) => {
      void queryClient.invalidateQueries({ queryKey: ["approvals"] });
      void queryClient.invalidateQueries({ queryKey: ["operations"] });
      void queryClient.invalidateQueries({
        queryKey: ["operation", operation.id],
      });
      void queryClient.invalidateQueries({ queryKey: ["incidents"] });
      void queryClient.invalidateQueries({
        queryKey: ["incident", operation.incident_id],
      });
      message.success(
        variables.kind === "approve"
          ? "操作已批准，执行器将接手执行"
          : "操作已拒绝，未对集群产生变更",
      );
      setAction(null);
      setFormError(null);
      form.resetFields();
    },
    onError: (error) => {
      setFormError(
        error instanceof ApiError
          ? error.message
          : "审批决定提交失败，请稍后重试。",
      );
    },
  });

  const selectOperation = (operationId: string) => {
    const next = new URLSearchParams(searchParams);
    next.set("op", operationId);
    setSearchParams(next, { replace: true });
  };

  const openDecision = (kind: DecisionAction) => {
    form.resetFields();
    setFormError(null);
    setAction(kind);
  };

  const submitDecision = (values: { reason?: string }) => {
    if (!selected) return;
    if (action === "reject" && !values.reason?.trim()) {
      setFormError("拒绝操作必须填写理由。");
      return;
    }
    setFormError(null);
    decisionMutation.mutate({
      operation: selected,
      kind: action ?? "approve",
      reason: values.reason,
    });
  };

  const ownOperation = Boolean(
    selected &&
      user &&
      selected.initiator_kind === "user" &&
      selected.initiator === `user:${user.id}`,
  );

  const refreshAll = () => {
    void pendingQuery.refetch();
    void historyQuery.refetch();
    if (selectedId) void operationQuery.refetch();
  };

  return (
    <div className="approval-page">
      <PageHead
        kicker="APPROVALS / HUMAN IN THE LOOP"
        title="审批队列"
        description="所有写入操作在这里停下，等待一个人做决定。审批者不能审批自己发起的高危操作；受保护命名空间的写入由工具层硬拒绝，审批无法绕过。"
        actions={
          <Button icon={<ReloadOutlined />} onClick={refreshAll}>
            刷新
          </Button>
        }
      />

      <StatStrip
        items={[
          {
            label: "待审批",
            value: pendingQuery.isLoading ? "—" : pending.length,
            note: "所有高危操作默认进入队列",
            tone: pending.length ? "warning" : "ok",
          },
          {
            label: "高危操作",
            value: pendingQuery.isLoading ? "—" : stats.highRisk,
            note: "工具声明为 high_risk",
            tone: stats.highRisk ? "critical" : "neutral",
          },
          {
            label: "等待超过 15 分钟",
            value: pendingQuery.isLoading ? "—" : stats.longWaiting,
            note: "等待越长，故障暴露越久",
            tone: stats.longWaiting ? "warning" : "ok",
          },
          {
            label: "今日已决策",
            value: historyQuery.isLoading ? "—" : stats.decidedToday,
            note: "批准与拒绝均留痕",
            tone: "info",
          },
        ]}
      />

      {pendingQuery.isError ? (
        <div className="surface">
          <ErrorState
            title="审批队列暂时不可用"
            copy={
              pendingQuery.error instanceof ApiError
                ? pendingQuery.error.message
                : "平台没有返回待审批操作，请检查后端是否就绪。"
            }
            onRetry={() => void pendingQuery.refetch()}
          />
        </div>
      ) : pendingQuery.isLoading ? (
        <div className="surface">
          <LoadingState rows={7} />
        </div>
      ) : (
        <div className="approval-layout">
          <section className="split-pane approval-queue">
            <div className="split-pane-head">
              <div className="split-pane-title">
                <AuditOutlined />
                待审批
                <span className="approval-count">{pending.length}</span>
              </div>
              <div className="split-pane-tools">
                <span className="mono-meta">按等待时长</span>
                <HelpHint title="待审批">
                  所有写入操作先在这里停下。队列按等待时长排序，等待越久越靠前。
                </HelpHint>
              </div>
            </div>

            <div className="approval-list">
              {pending.map((operation) => (
                <button
                  key={operation.id}
                  type="button"
                  className={`approval-card${
                    operation.id === selected?.id ? " is-active" : ""
                  }`}
                  onClick={() => selectOperation(operation.id)}
                >
                  <div className="approval-card-top">
                    <span className="approval-card-tool">
                      {toolLabel(operation.tool)}
                    </span>
                    <span className="approval-risk" data-risk={operation.risk}>
                      {riskLabel(operation.risk)}
                    </span>
                  </div>
                  <div className="approval-card-meta">
                    <span className="mono">{operation.id}</span>
                    <span>{operation.target_name ?? "未指定目标"}</span>
                  </div>
                  <div className="approval-card-foot">
                    <span>
                      {initiatorIcon(operation)}
                      {initiatorLabel(operation)}
                    </span>
                    <span className="approval-age">
                      <ClockCircleOutlined />
                      {ageLabel(operation)}
                    </span>
                  </div>
                </button>
              ))}
              {pending.length === 0 ? (
                <div className="approval-list-empty">
                  <CheckCircleOutlined />
                  <strong>队列已清空</strong>
                  <span>没有等待人工决定的写入操作</span>
                </div>
              ) : null}
            </div>

            <div className="approval-history-head">
              <span>最近决策</span>
              <span className="mono-meta">审计留痕</span>
            </div>
            <div className="approval-history">
              {recent.slice(0, 6).map((operation) => {
                const meta = operationStatusFor(operation);
                return (
                  <button
                    key={operation.id}
                    type="button"
                    className={`approval-history-row${
                      operation.id === selected?.id ? " is-active" : ""
                    }`}
                    onClick={() => selectOperation(operation.id)}
                  >
                    <span className="approval-history-main">
                      <span className="mono">{operation.id}</span>
                      <span>{toolLabel(operation.tool)}</span>
                    </span>
                    <StatusPill tone={meta.tone}>{meta.label}</StatusPill>
                  </button>
                );
              })}
              {!historyQuery.isLoading && recent.length === 0 ? (
                <div className="approval-history-empty">还没有审批决定。</div>
              ) : null}
              {historyQuery.isLoading ? (
                <div className="approval-history-empty">正在读取决策记录…</div>
              ) : null}
            </div>
          </section>

          <section className="split-pane approval-detail">
            {operationQuery.isLoading ? (
              <LoadingState rows={9} />
            ) : operationQuery.isError ? (
              <ErrorState
                title="操作详情不可用"
                copy={
                  operationQuery.error instanceof ApiError
                    ? operationQuery.error.message
                    : "没有拿到该操作，可能已被清理。"
                }
                onRetry={() => void operationQuery.refetch()}
              />
            ) : selected ? (
              <OperationDetail
                operation={selected}
                currentUser={user}
                ownOperation={ownOperation}
                onApprove={() => openDecision("approve")}
                onReject={() => openDecision("reject")}
              />
            ) : (
              <EmptyState
                title="选择一条操作"
                copy="左侧选中待审批或最近决策，查看工具、参数、目标与发起者。"
              />
            )}
          </section>
        </div>
      )}

      <Modal
        open={Boolean(action)}
        title={action === "reject" ? "拒绝操作" : "批准操作"}
        okText={action === "reject" ? "确认拒绝" : "确认批准"}
        cancelText="取消"
        okButtonProps={{
          danger: action === "reject",
          icon:
            action === "reject" ? <CloseCircleOutlined /> : <CheckCircleOutlined />,
        }}
        confirmLoading={decisionMutation.isPending}
        onCancel={() => {
          if (!decisionMutation.isPending) {
            setAction(null);
            setFormError(null);
          }
        }}
        onOk={() => form.submit()}
        forceRender
      >
        {selected ? (
          <div className="decision-modal-summary">
            <div>
              <span className="mono">{selected.id}</span>
              <strong>{toolLabel(selected.tool)}</strong>
            </div>
            <span>{selected.target_name ?? "未指定目标"}</span>
          </div>
        ) : null}
        {formError ? (
          <Alert
            type="error"
            showIcon
            message={formError}
            style={{ marginBottom: 14 }}
          />
        ) : null}
        <Form
          form={form}
          layout="vertical"
          onFinish={submitDecision}
          requiredMark={false}
        >
          <Form.Item
            name="reason"
            label={action === "reject" ? "拒绝理由（必填）" : "批准说明（可选）"}
            rules={
              action === "reject"
                ? [{ required: true, message: "请填写拒绝理由" }]
                : []
            }
          >
            <Input.TextArea
              rows={4}
              maxLength={500}
              showCount
              placeholder={
                action === "reject"
                  ? "说明为什么不执行，例如：应先修复配置，避免无意义重启。"
                  : "补充执行前提或注意事项，例如：已确认 PodDisruptionBudget。"
              }
            />
          </Form.Item>
        </Form>
        <div className="decision-modal-note">
          <SafetyCertificateOutlined />
          <span>
            决定会写入操作与审批记录；批准后执行器执行前仍会做一次护栏校验。
          </span>
        </div>
      </Modal>
    </div>
  );
}

function OperationDetail({
  operation,
  currentUser,
  ownOperation,
  onApprove,
  onReject,
}: {
  operation: Operation;
  currentUser: User | null;
  ownOperation: boolean;
  onApprove: () => void;
  onReject: () => void;
}) {
  const meta = operationStatusFor(operation);
  const pending = operation.status === "pending_approval";
  const approval = operation.approval;
  const canDecide = pending && !ownOperation && Boolean(currentUser);
  const requiresApproval = approval?.required ?? operation.high_risk;
  const target = operation.target_name ?? operation.target_id ?? "未指定目标";
  const createdAt = operation.approval?.created_at ?? operation.created_at;

  return (
    <div className="approval-detail-inner">
      <header className="approval-detail-head">
        <div className="approval-detail-kicker">
          <span className="mono">{operation.id}</span>
          <span className="topbar-slash">/</span>
          <span>{operation.auto ? "自动执行" : "人工审批"}</span>
        </div>
        <div className="approval-detail-title-row">
          <div>
            <div className="approval-detail-title">
              <ToolOutlined />
              {toolLabel(operation.tool)}
            </div>
            <div className="approval-detail-sub">
              <span className="mono">{operation.tool}</span>
              <span className="meta-chip">{target}</span>
              <span className="approval-risk" data-risk={operation.risk}>
                {riskLabel(operation.risk)}
              </span>
              {operation.effectiveness ? (
                <span className="meta-chip">
                  {operation.effectiveness === "effective"
                    ? "有效"
                    : operation.effectiveness === "ineffective"
                      ? "无效"
                      : "无法判断"}
                </span>
              ) : null}
              {operation.policy_note ? (
                <span className="meta-chip">{operation.policy_note}</span>
              ) : null}
            </div>
          </div>
          <div className="approval-detail-actions">
            <StatusPill tone={meta.tone}>{meta.label}</StatusPill>
            <HelpHint title="操作详情">
              {pending
                ? "这是一条等待人工决定的写入操作。请在批准前核对参数、目标与发起者。"
                : "这条操作已经完成决策，下面保留完整的参数、审批与执行结果。"}
            </HelpHint>
          </div>
        </div>
      </header>

      <div className="approval-facts">
        <div className="approval-fact">
          <span>发起者</span>
          <strong>
            {initiatorIcon(operation)}
            {initiatorLabel(operation)}
          </strong>
          <em className="mono">
            {operation.initiator}
            {operation.initiator_kind === "agent" && operation.conversation_id
              ? ` · ${operation.conversation_id}`
              : ""}
          </em>
        </div>
        <div className="approval-fact">
          <span>关联故障</span>
          <strong>
            {operation.incident_id ? (
              <Link to={`/incidents/${operation.incident_id}`}>
                {operation.incident_id} <LinkOutlined />
              </Link>
            ) : (
              "未关联故障"
            )}
          </strong>
          <em>操作上下文随故障留痕</em>
        </div>
        <div className="approval-fact">
          <span>发起时间</span>
          <strong>{relativeTime(createdAt)}</strong>
          <em className="mono">{exactTime(createdAt)}</em>
        </div>
        <div className="approval-fact">
          <span>护栏</span>
          <strong>
            <StatusPill
              tone={operation.guardrail_status === "passed" ? "ok" : "critical"}
            >
              {operation.guardrail_status === "passed"
                ? "校验通过"
                : operation.guardrail_status === "blocked"
                  ? "已拦截"
                  : "无需校验"}
            </StatusPill>
          </strong>
          <em>{operation.guardrail_reason ?? "写入执行前会再次校验"}</em>
        </div>
        <div className="approval-fact">
          <span>审批要求</span>
          <strong>{requiresApproval ? "必须人工审批" : "无需人工审批"}</strong>
          <em>{operation.high_risk ? "工具声明为 high_risk" : "工具声明为非高危"}</em>
        </div>
        <div className="approval-fact">
          <span>执行模式</span>
          <strong>{operation.auto ? "白名单自动执行" : "人工批准后执行"}</strong>
          <em>{operation.auto ? "仍记录为操作并标记 auto" : "执行器在批准后接手"}</em>
        </div>
      </div>

      <section className="approval-section">
        <div className="approval-section-title">
          <span>工具参数</span>
          <span className="mono-meta">params</span>
        </div>
        <JsonBlock value={operation.params} title={`${operation.tool} 参数`} />
      </section>

      <section className="approval-section">
        <div className="approval-section-title">
          <span>审批记录</span>
          <span className="mono-meta">
            {decisionLabels[approval?.decision ?? "pending"]}
          </span>
        </div>
        <div className="approval-decision">
          <div className="approval-decision-step is-done">
            <span className="approval-decision-dot" />
            <div>
              <strong>操作发起</strong>
              <span className="mono">{exactTime(operation.created_at)}</span>
              <em>{initiatorLabel(operation)}</em>
            </div>
          </div>
          <div
            className={`approval-decision-step${
              approval?.decision && approval.decision !== "pending"
                ? " is-done"
                : ""
            }`}
          >
            <span className="approval-decision-dot" />
            <div>
              <strong>
                {approval?.decision === "approved"
                  ? "审批通过"
                  : approval?.decision === "rejected"
                    ? "审批拒绝"
                    : "等待审批者决定"}
              </strong>
              <span className="mono">
                {approval?.decided_at
                  ? exactTime(approval.decided_at)
                  : "尚未产生决定"}
              </span>
              <em>
                {approval?.approver
                  ? `${approval.approver.display_name} · ${approval.approver.role}`
                  : "需要一名非发起者审批"}
              </em>
            </div>
          </div>
          {approval?.reason ? (
            <div className="approval-decision-reason">
              <span>理由</span>
              <p>{approval.reason}</p>
            </div>
          ) : null}
        </div>
      </section>

      {operation.result ? (
        <section className="approval-section">
          <div className="approval-section-title">
            <span>执行结果</span>
            <span className="mono-meta">
              {operation.result.finished_at
                ? formatDuration(
                    new Date(operation.result.finished_at).getTime() -
                      new Date(
                        operation.result.started_at ?? operation.created_at,
                      ).getTime(),
                  )
                : "—"}
            </span>
          </div>
          <div
            className={`approval-result${
              operation.status === "failed" ? " is-error" : ""
            }`}
          >
            <strong>{operation.result.summary}</strong>
            {operation.result.error ? (
              <span>{operation.result.error}</span>
            ) : null}
          </div>
        </section>
      ) : null}

      <section className="approval-section approval-section--last">
        <div className="approval-guardrail-note">
          <SafetyCertificateOutlined />
          <div>
            <strong>护栏在审批之后仍然生效</strong>
            <p>
              {protectedNamespaces.join(" 与 ")} 的写入在工具层硬拒绝。批准不会改变这个结果，
              审批也无法绕过护栏。
            </p>
          </div>
        </div>
      </section>

      <footer className="approval-actions">
        <div className="approval-actions-copy">
          {ownOperation ? (
            <>
              <WarningOutlined />
              <span>你是该操作的发起者，不能审批自己的操作。</span>
            </>
          ) : pending ? (
            <>
              <ClockCircleOutlined />
              <span>决定会立即写回操作与故障时间线。</span>
            </>
          ) : (
            <>
              <StopOutlined />
              <span>该操作已离开待审批队列，不可再次决策。</span>
            </>
          )}
        </div>
        {pending ? (
          <div className="approval-action-buttons">
            <Button
              danger
              icon={<CloseCircleOutlined />}
              onClick={onReject}
              disabled={!canDecide}
            >
              拒绝
            </Button>
            <Button
              type="primary"
              icon={<CheckCircleOutlined />}
              onClick={onApprove}
              disabled={!canDecide}
            >
              批准并执行
            </Button>
          </div>
        ) : null}
      </footer>
    </div>
  );
}
