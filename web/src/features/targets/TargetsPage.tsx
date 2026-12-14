import {
  ApiOutlined,
  CheckCircleOutlined,
  ClusterOutlined,
  DatabaseOutlined,
  DeleteOutlined,
  EditOutlined,
  GlobalOutlined,
  LinkOutlined,
  MessageOutlined,
  PlusOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  ThunderboltOutlined,
} from "@ant-design/icons";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Button,
  Drawer,
  Form,
  Input,
  InputNumber,
  Modal,
  Segmented,
  Select,
  Spin,
  message,
} from "antd";
import { useEffect, useMemo, useState } from "react";

import { api } from "@/api/endpoints";
import type {
  Target,
  TargetCheck,
  TargetConnectionResult,
  TargetWrite,
} from "@/api/types";
import { hasRole, useAuth } from "@/auth/AuthProvider";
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
import { JsonBlock } from "@/components/JsonBlock";
import { StatStrip } from "@/components/StatStrip";
import { useChatUi } from "@/features/chat/ChatContext";
import { formatDuration } from "@/lib/format";

type TargetKind = Target["kind"];
type MiddlewareType = NonNullable<Target["type"]>;
type ConnectionStatus = Target["status"];

interface TargetFormValues {
  name: string;
  kind: TargetKind;
  type?: MiddlewareType;
  address?: string;
  port?: number;
  kubeconfig_path?: string;
  kube_context?: string;
  cluster_id?: string;
  prometheus_url?: string;
  loki_url?: string;
  secret_namespace?: string;
  secret_name?: string;
  secret_keys?: string;
  secret_description?: string;
  labels_text?: string;
  profile_purpose?: string;
  profile_environment?: string;
  profile_owner?: string;
  profile_oncall?: string;
  profile_key_workloads?: string;
  profile_dependencies?: string;
  profile_dependency_edges?: string;
  profile_known_quirks?: string;
  profile_maintenance_plan?: string;
}

const connectionMeta: Record<
  ConnectionStatus,
  { label: string; tone: Tone; dot: string }
> = {
  connected: { label: "已连接", tone: "ok", dot: "live" },
  degraded: { label: "降级", tone: "warning", dot: "warn" },
  unreachable: { label: "不可达", tone: "critical", dot: "crit" },
  unknown: { label: "未知", tone: "neutral", dot: "muted" },
};

const targetTypeLabel: Record<MiddlewareType, string> = {
  redis: "Redis",
  kafka: "Kafka",
  mysql: "MySQL",
  nginx: "Nginx",
};

function TargetIcon({ target }: { target: Target }) {
  if (target.kind === "cluster") {
    return <ClusterOutlined />;
  }
  if (target.type === "redis" || target.type === "mysql") {
    return <DatabaseOutlined />;
  }
  if (target.type === "nginx") {
    return <GlobalOutlined />;
  }
  return <ApiOutlined />;
}

function ConnectionPill({ status }: { status: ConnectionStatus }) {
  const meta = connectionMeta[status];
  return (
    <StatusPill tone={meta.tone} dot>
      {meta.label}
    </StatusPill>
  );
}

function TargetCheckRow({ check }: { check: TargetCheck }) {
  const tone: Tone =
    check.status === "ok"
      ? "ok"
      : check.status === "warn"
        ? "warning"
        : "critical";
  return (
    <div className="target-check" data-status={check.status}>
      <div className="target-check-head">
        <span className="target-check-label">{check.label}</span>
        <span className="mono-meta">{check.key}</span>
        <StatusPill tone={tone} dot>
          {check.status.toUpperCase()}
        </StatusPill>
      </div>
      <div className="target-check-value">
        {check.value !== undefined ? (
          <>
            <strong>{check.value}</strong>
            <span>{check.unit ?? ""}</span>
          </>
        ) : (
          <span className="quiet">{check.message ?? "无观测值"}</span>
        )}
        {check.threshold !== undefined ? (
          <span className="target-check-threshold">
            阈值 {check.threshold}
            {check.unit ?? ""}
          </span>
        ) : null}
      </div>
      {check.message && check.value !== undefined ? (
        <div className="target-check-message">{check.message}</div>
      ) : null}
    </div>
  );
}

function parseLabels(value?: string): Record<string, string> | undefined {
  if (!value?.trim()) return undefined;
  const labels: Record<string, string> = {};
  for (const line of value.split(/\r?\n/)) {
    const index = line.indexOf("=");
    if (index <= 0) continue;
    const key = line.slice(0, index).trim();
    const val = line.slice(index + 1).trim();
    if (key) labels[key] = val;
  }
  return Object.keys(labels).length ? labels : undefined;
}

function labelsToText(labels?: Record<string, string>): string {
  if (!labels) return "";
  return Object.entries(labels)
    .map(([key, value]) => `${key}=${value}`)
    .join("\n");
}

function linesToList(value?: string): string[] | undefined {
  if (!value?.trim()) return undefined;
  const items = value
    .split(/\r?\n/)
    .map((item) => item.trim())
    .filter(Boolean);
  return items.length ? items : undefined;
}

type DependencyEdgeValue = NonNullable<
  NonNullable<Target["profile"]>["dependency_edges"]
>[number];

function dependencyEdgesToText(edges?: DependencyEdgeValue[]): string {
  if (!edges?.length) return "";
  return edges
    .map((edge) => {
      const downstream = [edge.namespace, edge.workload].filter(Boolean).join("/");
      const upstream = edge.upstream_kind === "workload"
        ? [edge.upstream_namespace, edge.upstream].filter(Boolean).join("/")
        : edge.upstream;
      const base = `${downstream} -> ${edge.upstream_kind}:${upstream}`;
      return edge.reason ? `${base} | ${edge.reason}` : base;
    })
    .join("\n");
}

function textToDependencyEdges(value?: string): DependencyEdgeValue[] | undefined {
  const lines = linesToList(value);
  if (!lines) return undefined;
  const edges: DependencyEdgeValue[] = [];
  for (const line of lines) {
    const [leftRaw, rightRaw] = line.split("->", 2).map((part) => part.trim());
    if (!leftRaw || !rightRaw) continue;
    const [right, reasonRaw] = rightRaw.split("|", 2).map((part) => part.trim());
    const separator = right.indexOf(":");
    if (separator < 1) continue;
    const upstreamKind = right.slice(0, separator).trim().toLowerCase();
    if (upstreamKind !== "middleware" && upstreamKind !== "workload") continue;
    const upstreamRef = right.slice(separator + 1).trim();
    if (!upstreamRef) continue;
    const leftSlash = leftRaw.indexOf("/");
    const namespace = leftSlash >= 0 ? leftRaw.slice(0, leftSlash).trim() : "";
    const workload = leftSlash >= 0 ? leftRaw.slice(leftSlash + 1).trim() : leftRaw;
    let upstreamNamespace = "";
    let upstream = upstreamRef;
    if (upstreamKind === "workload" && upstreamRef.includes("/")) {
      const [refNamespace, ...rest] = upstreamRef.split("/");
      upstreamNamespace = refNamespace.trim();
      upstream = rest.join("/").trim();
    }
    if (!workload || !upstream) continue;
    edges.push({
      namespace: namespace || undefined,
      workload,
      upstream_kind: upstreamKind,
      upstream,
      upstream_namespace: upstreamNamespace || undefined,
      reason: reasonRaw || undefined,
    });
  }
  return edges.length ? edges : undefined;
}

export function TargetsPage() {
  const { user } = useAuth();
  const { openChat, setContext } = useChatUi();
  const isAdmin = hasRole(user, ["admin"]);
  const queryClient = useQueryClient();
  const [form] = Form.useForm<TargetFormValues>();
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [editorOpen, setEditorOpen] = useState(false);
  const [editing, setEditing] = useState<Target | null>(null);
  const [lastTest, setLastTest] = useState<TargetConnectionResult | null>(null);
  const [ingress, setIngress] = useState<{ path: string; token: string } | null>(null);

  const targetsQuery = useQuery({
    queryKey: ["targets"],
    queryFn: () => api.listTargets({ page: 1, page_size: 100 }),
  });
  const cardsQuery = useQuery({
    queryKey: ["situational-cards"],
    queryFn: () => api.listSituationalCards(),
  });

  const targets = targetsQuery.data?.items ?? [];
  const selected = targets.find((target) => target.id === selectedId) ?? null;
  const cards = useMemo(() => {
    const result = new Map<string, NonNullable<typeof cardsQuery.data>["items"][number]>();
    for (const card of cardsQuery.data?.items ?? []) result.set(card.target_id, card);
    return result;
  }, [cardsQuery.data]);

  useEffect(() => {
    if (!selected) return;
    setContext({
      type: "target",
      id: selected.id,
      label: `当前针对目标「${selected.name}」`,
    });
  }, [selected, setContext]);

  const statusQuery = useQuery({
    queryKey: ["target-status", selectedId],
    queryFn: () => api.getTargetStatus(selectedId!),
    enabled: Boolean(selectedId),
  });

  useEffect(() => {
    setLastTest(null);
    setIngress(null);
  }, [selectedId]);

  const stats = useMemo(() => {
    const result = {
      connected: 0,
      degraded: 0,
      unreachable: 0,
      unknown: 0,
    };
    for (const target of targets) result[target.status] += 1;
    return result;
  }, [targets]);

  const clusters = targets.filter((target) => target.kind === "cluster");
  const middlewares = targets.filter((target) => target.kind === "middleware");

  const testMutation = useMutation({
    mutationFn: (targetId: string) => api.testTargetConnection(targetId),
    onSuccess: async (result) => {
      setLastTest(result);
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ["targets"] }),
        queryClient.invalidateQueries({
          queryKey: ["target-status", result.target_id],
        }),
      ]);
      if (result.ok) message.success(result.message);
      else message.warning(result.message);
    },
    onError: (error) => {
      message.error(error instanceof Error ? error.message : "连接测试失败");
    },
  });

  const saveMutation = useMutation({
    mutationFn: ({
      targetId,
      body,
    }: {
      targetId?: string;
      body: TargetWrite;
    }) =>
      targetId
        ? api.updateTarget(targetId, body)
        : api.createTarget(body),
    onSuccess: async (target) => {
      await queryClient.invalidateQueries({ queryKey: ["targets"] });
      setSelectedId(target.id);
      setEditorOpen(false);
      message.success(editing ? "目标已更新" : "目标已创建");
    },
    onError: (error) => {
      message.error(error instanceof Error ? error.message : "保存目标失败");
    },
  });

  const rotateIngressMutation = useMutation({
    mutationFn: (targetId: string) => api.rotateTargetAlertIngress(targetId),
    onSuccess: async (result) => {
      setIngress({ path: result.alert_ingress_path, token: result.alert_ingress_token });
      await queryClient.invalidateQueries({ queryKey: ["targets"] });
      message.success("告警入站凭据已轮换，请立即保存明文凭据");
    },
    onError: (error) => {
      message.error(error instanceof Error ? error.message : "轮换凭据失败");
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (targetId: string) => api.deleteTarget(targetId),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ["targets"] });
      setSelectedId(null);
      message.success("目标已删除");
    },
    onError: (error) => {
      message.error(error instanceof Error ? error.message : "删除目标失败");
    },
  });

  const openCreate = () => {
    setEditing(null);
    form.resetFields();
    form.setFieldsValue({ kind: "middleware", type: "redis" });
    setEditorOpen(true);
  };

  const openEdit = (target: Target) => {
    setEditing(target);
    form.setFieldsValue({
      name: target.name,
      kind: target.kind,
      type: target.type,
      address: target.address,
      port: target.port,
      kubeconfig_path: target.kubeconfig_path,
      kube_context: target.kube_context,
      cluster_id: target.cluster_id,
      prometheus_url: target.prometheus_url,
      loki_url: target.loki_url,
      secret_namespace: target.secret_ref?.namespace,
      secret_name: target.secret_ref?.name,
      secret_keys: target.secret_ref?.keys.join(", "),
      secret_description: target.secret_ref?.description,
      labels_text: labelsToText(target.labels),
      profile_purpose: target.profile?.purpose,
      profile_environment: target.profile?.environment,
      profile_owner: target.profile?.owner,
      profile_oncall: target.profile?.oncall,
      profile_key_workloads: target.profile?.key_workloads?.join("\n"),
      profile_dependencies: target.profile?.dependencies?.join("\n"),
      profile_dependency_edges: dependencyEdgesToText(target.profile?.dependency_edges),
      profile_known_quirks: target.profile?.known_quirks?.join("\n"),
      profile_maintenance_plan: target.profile?.maintenance_plan,
    });
    setEditorOpen(true);
  };

  const save = (values: TargetFormValues) => {
    const isMiddleware = values.kind === "middleware";
    const profile = isMiddleware
      ? undefined
      : {
          purpose: values.profile_purpose?.trim() || undefined,
          environment: values.profile_environment?.trim() || undefined,
          owner: values.profile_owner?.trim() || undefined,
          oncall: values.profile_oncall?.trim() || undefined,
          key_workloads: linesToList(values.profile_key_workloads),
          dependencies: linesToList(values.profile_dependencies),
          dependency_edges: textToDependencyEdges(values.profile_dependency_edges),
          known_quirks: linesToList(values.profile_known_quirks),
          maintenance_plan:
            values.profile_maintenance_plan?.trim() || undefined,
        };
    const body: TargetWrite = {
      name: values.name.trim(),
      kind: values.kind,
      type: isMiddleware ? values.type : undefined,
      address: isMiddleware ? values.address?.trim() : undefined,
      port: isMiddleware ? values.port : undefined,
      kubeconfig_path: isMiddleware
        ? undefined
        : values.kubeconfig_path?.trim(),
      kube_context: isMiddleware ? undefined : values.kube_context?.trim(),
      cluster_id: isMiddleware ? values.cluster_id?.trim() : undefined,
      prometheus_url: isMiddleware
        ? undefined
        : values.prometheus_url?.trim(),
      loki_url: isMiddleware ? undefined : values.loki_url?.trim(),
      secret_ref: values.secret_name?.trim()
        ? {
            namespace: values.secret_namespace?.trim() || undefined,
            name: values.secret_name.trim(),
            keys: values.secret_keys
              ? values.secret_keys
                  .split(/[,，]/)
                  .map((key) => key.trim())
                  .filter(Boolean)
              : [],
            description: values.secret_description?.trim() || undefined,
          }
        : undefined,
      labels: parseLabels(values.labels_text),
      profile,
    };
    saveMutation.mutate({ targetId: editing?.id, body });
  };

  const confirmDelete = (target: Target) => {
    Modal.confirm({
      title: "删除目标？",
      content: `「${target.name}」会从目标列表移除；已产生的故障、巡检报告与操作不会被删除。`,
      okText: "删除",
      okButtonProps: { danger: true },
      cancelText: "取消",
      onOk: () => deleteMutation.mutateAsync(target.id),
    });
  };

  const renderCard = (target: Target) => {
    const meta = connectionMeta[target.status];
    return (
      <button
        type="button"
        key={target.id}
        className="target-card"
        data-status={target.status}
        onClick={() => setSelectedId(target.id)}
      >
        <div className="target-card-head">
          <span className="target-card-icon">
            <TargetIcon target={target} />
          </span>
          <span className="target-kind">
            {target.kind === "cluster"
              ? "Kubernetes 集群"
              : targetTypeLabel[target.type ?? "redis"]}
          </span>
          <span className={`dot dot--${meta.dot}`} />
          <span className="target-card-status">{meta.label}</span>
        </div>
        <div className="target-card-name">{target.name}</div>
        <div className="target-card-address mono">
          {target.kind === "cluster"
            ? target.kubeconfig_path ?? "kubeconfig 未配置"
            : `${target.address ?? "—"}:${target.port ?? "—"}`}
        </div>
        <div className="target-card-foot">
          <span>
            {target.last_checked_at
              ? `检查于 ${relativeTime(target.last_checked_at)}`
              : "尚未检查"}
          </span>
          <span className="target-card-link">
            查看状态
            <LinkOutlined />
          </span>
        </div>
        {target.kind === "cluster" && cards.get(target.id) ? (
          <div className="target-card-error" data-tone="muted">
            {cards.get(target.id)?.summary}
          </div>
        ) : null}
        {target.last_error ? (
          <div className="target-card-error">{target.last_error}</div>
        ) : null}
        {target.labels && Object.keys(target.labels).length ? (
          <div className="target-card-tags">
            {Object.entries(target.labels)
              .slice(0, 3)
              .map(([key, value]) => (
                <span className="tag-chip" key={key}>
                  {key}={value}
                </span>
              ))}
          </div>
        ) : null}
      </button>
    );
  };

  return (
    <div className="page-stack">
      <PageHead
        kicker="TARGETS / 目标"
        title="目标管理"
        description="平台管理的业务集群与中间件目标。凭据只存在业务集群 Secret，平台只记录 Secret 引用并在连接时现取。"
        actions={
          <>
            <Button
              icon={<ReloadOutlined />}
              loading={targetsQuery.isFetching}
              onClick={() => void targetsQuery.refetch()}
            >
              刷新
            </Button>
            {isAdmin ? (
              <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
                新增目标
              </Button>
            ) : null}
          </>
        }
      />

      <StatStrip
        items={[
          {
            label: "目标总数",
            value: targets.length,
            note: `${targets.filter((target) => target.kind === "cluster").length} 个集群 · 中间件目标`,
          },
          {
            label: "已连接",
            value: stats.connected,
            tone: "ok",
            note: "采集器可用",
          },
          {
            label: "降级",
            value: stats.degraded,
            tone: stats.degraded ? "warning" : "neutral",
            note: "连接成功但采集异常",
          },
          {
            label: "不可达 / 未知",
            value: stats.unreachable + stats.unknown,
            tone: stats.unreachable ? "critical" : "neutral",
            note: "需要检查网络或凭据",
          },
        ]}
      />

      {targetsQuery.isLoading ? (
        <div className="surface">
          <LoadingState rows={6} />
        </div>
      ) : targetsQuery.isError ? (
        <ErrorState
          title="目标列表暂时不可用"
          copy="确认后端服务可用后重试。"
          onRetry={() => void targetsQuery.refetch()}
        />
      ) : targets.length === 0 ? (
        <div className="surface">
          <EmptyState
            title="还没有配置目标"
            copy={
              isAdmin
                ? "先接入业务集群，再添加 Redis、Kafka、MySQL、Nginx 等中间件目标。"
                : "管理员尚未接入目标，请稍后再试。"
            }
            action={
              isAdmin ? (
                <Button icon={<PlusOutlined />} onClick={openCreate}>
                  新增目标
                </Button>
              ) : undefined
            }
          />
        </div>
      ) : (
        <>
          <section className="target-group">
            <div className="target-group-head">
              <div>
                <span className="target-group-kicker">CLUSTER</span>
                <h2>业务集群</h2>
              </div>
              <div className="target-group-tools">
                <span className="mono-meta">{clusters.length} 个目标</span>
                <HelpHint title="业务集群">
                  用于只读 K8s 资源与一键诊断。平台只保存 kubeconfig 路径引用，
                  不复制集群凭据。
                </HelpHint>
              </div>
            </div>
            <div className="target-grid target-grid--cluster">
              {clusters.map(renderCard)}
            </div>
          </section>

          <section className="target-group">
            <div className="target-group-head">
              <div>
                <span className="target-group-kicker">MIDDLEWARE</span>
                <h2>中间件目标</h2>
              </div>
              <div className="target-group-tools">
                <span className="mono-meta">{middlewares.length} 个目标</span>
                <HelpHint title="中间件目标">
                  只记录地址与 Secret 引用；测试连接或采集时再从业务集群现取凭据，
                  平台数据库不保存密码。
                </HelpHint>
              </div>
            </div>
            <div className="target-grid">{middlewares.map(renderCard)}</div>
          </section>
        </>
      )}

      <Drawer
        title={
          selected ? (
            <div className="target-drawer-title">
              <span className="target-card-icon">
                <TargetIcon target={selected} />
              </span>
              <span>{selected.name}</span>
              <ConnectionPill status={selected.status} />
            </div>
          ) : (
            "目标详情"
          )
        }
        width={620}
        open={Boolean(selectedId)}
        onClose={() => setSelectedId(null)}
        extra={
          selected && isAdmin ? (
            <div className="target-drawer-actions">
              <Button
                size="small"
                icon={<EditOutlined />}
                onClick={() => openEdit(selected)}
              >
                编辑
              </Button>
              <Button
                size="small"
                danger
                icon={<DeleteOutlined />}
                onClick={() => confirmDelete(selected)}
              >
                删除
              </Button>
            </div>
          ) : null
        }
      >
        {selected ? (
          <div className="target-detail">
            <div className="target-detail-head">
              <div className="target-detail-identity">
                <span className="target-kind">
                  {selected.kind === "cluster"
                    ? "Kubernetes 集群"
                    : targetTypeLabel[selected.type ?? "redis"]}
                </span>
                <span className="mono-meta">{selected.id}</span>
              </div>
              <div className="target-detail-actions">
                <Button
                  icon={<MessageOutlined />}
                  onClick={() =>
                    openChat({
                      type: "target",
                      id: selected.id,
                      label: `当前针对目标「${selected.name}」`,
                    })
                  }
                >
                  问 Agent
                </Button>
                <Button
                  icon={<ThunderboltOutlined />}
                  loading={testMutation.isPending}
                  onClick={() => testMutation.mutate(selected.id)}
                >
                  测试连接
                </Button>
              </div>
            </div>

            {lastTest ? (
              <div
                className="target-test-result"
                data-ok={lastTest.ok ? "true" : "false"}
              >
                <CheckCircleOutlined />
                <div>
                  <strong>{lastTest.message}</strong>
                  <span>
                    延迟 {formatDuration(lastTest.latency_ms)} ·{" "}
                    {exactTime(lastTest.checked_at)}
                  </span>
                </div>
              </div>
            ) : null}

            <div className="target-detail-grid">
              <div>
                <span className="micro-label">地址</span>
                <span className="mono">
                  {selected.kind === "cluster"
                    ? "通过 kubeconfig 访问"
                    : `${selected.address ?? "—"}:${selected.port ?? "—"}`}
                </span>
              </div>
              <div>
                <span className="micro-label">最近检查</span>
                <span>
                  {selected.last_checked_at
                    ? relativeTime(selected.last_checked_at)
                    : "尚未检查"}
                </span>
              </div>
              <div>
                <span className="micro-label">kubeconfig</span>
                <span className="mono">
                  {selected.kubeconfig_path ?? "—"}
                </span>
              </div>
              <div>
                <span className="micro-label">Secret 引用</span>
                <span className="mono">
                  {selected.secret_ref
                    ? `${selected.secret_ref.namespace ?? "default"}/${selected.secret_ref.name}`
                    : "—"}
                </span>
              </div>
              <div>
                <span className="micro-label">Prometheus</span>
                <span className="mono">
                  {selected.prometheus_url ?? "—"}
                </span>
              </div>
              <div>
                <span className="micro-label">Loki</span>
                <span className="mono">{selected.loki_url ?? "—"}</span>
              </div>
            </div>

            {selected.kind === "cluster" ? (
              <div className="target-secret-note">
                <SafetyCertificateOutlined />
                <div>
                  <strong>
                    告警入站{" "}
                    {selected.alert_ingress_configured ? "已配置" : "未配置"}
                  </strong>
                  <span className="mono">
                    {selected.alert_ingress_path ?? "—"}
                  </span>
                  {ingress ? (
                    <Input
                      readOnly
                      value={ingress.token}
                      addonBefore="Bearer"
                      aria-label="告警入站凭据明文"
                    />
                  ) : (
                    <span>
                      凭据只在轮换时显示一次；平台只保存哈希。
                    </span>
                  )}
                  {isAdmin ? (
                    <Button
                      size="small"
                      loading={rotateIngressMutation.isPending}
                      onClick={() => rotateIngressMutation.mutate(selected.id)}
                    >
                      {selected.alert_ingress_configured ? "轮换凭据" : "生成凭据"}
                    </Button>
                  ) : null}
                </div>
              </div>
            ) : null}

            {selected.secret_ref ? (
              <div className="target-secret-note">
                <SafetyCertificateOutlined />
                <div>
                  <strong>凭据不进入平台</strong>
                  <span>
                    Secret {selected.secret_ref.name} 的键{" "}
                    {selected.secret_ref.keys.join(", ") || "—"} 在连接时经
                    kubeconfig 现取。
                  </span>
                </div>
              </div>
            ) : null}

            <section className="target-status-section">
              <div className="target-status-head">
                <h3>最近状态</h3>
                {statusQuery.data ? (
                  <span className="mono-meta">
                    {exactTime(statusQuery.data.checked_at)}
                  </span>
                ) : null}
              </div>
              {statusQuery.isLoading ? (
                <div className="target-status-loading">
                  <Spin size="small" />
                  正在读取目标状态
                </div>
              ) : statusQuery.isError ? (
                <div className="target-status-error">
                  状态暂时不可用，可以点击「测试连接」重新探测。
                </div>
              ) : statusQuery.data ? (
                <>
                  <div className="target-status-summary">
                    <ConnectionPill status={statusQuery.data.status} />
                    <span>{statusQuery.data.summary}</span>
                    {statusQuery.data.latency_ms !== undefined ? (
                      <span className="mono-meta">
                        {formatDuration(statusQuery.data.latency_ms)}
                      </span>
                    ) : null}
                  </div>
                  <div className="target-checks">
                    {statusQuery.data.checks.map((check) => (
                      <TargetCheckRow key={check.key} check={check} />
                    ))}
                  </div>
                  {statusQuery.data.details ? (
                    <JsonBlock
                      title="采集器详情"
                      value={statusQuery.data.details}
                      maxHeight={180}
                    />
                  ) : null}
                </>
              ) : null}
            </section>

            {selected.kind === "cluster" && cards.get(selected.id) ? (
              <section className="target-status-section">
                <div className="target-status-head">
                  <h3>态势卡</h3>
                  <span className="mono-meta">
                    {exactTime(cards.get(selected.id)!.generated_at)}
                  </span>
                </div>
                <div className="target-status-summary">
                  <span>{cards.get(selected.id)?.summary}</span>
                </div>
                {cards.get(selected.id)?.last_error ? (
                  <div className="target-status-error">
                    {cards.get(selected.id)?.last_error}
                  </div>
                ) : null}
              </section>
            ) : null}

            {selected.labels && Object.keys(selected.labels).length ? (
              <div className="target-detail-labels">
                {Object.entries(selected.labels).map(([key, value]) => (
                  <span className="tag-chip" key={key}>
                    {key}={value}
                  </span>
                ))}
              </div>
            ) : null}

            {selected.profile ? (
              <section className="target-status-section">
                <div className="target-status-head">
                  <h3>集群档案</h3>
                  <span className="mono-meta">逐轮注入 Agent 上下文</span>
                </div>
                <div className="target-detail-grid">
                  <div>
                    <span className="micro-label">用途</span>
                    <span>{selected.profile.purpose ?? "—"}</span>
                  </div>
                  <div>
                    <span className="micro-label">环境</span>
                    <span>{selected.profile.environment ?? "—"}</span>
                  </div>
                  <div>
                    <span className="micro-label">负责人</span>
                    <span>{selected.profile.owner ?? "—"}</span>
                  </div>
                  <div>
                    <span className="micro-label">值班联系</span>
                    <span>{selected.profile.oncall ?? "—"}</span>
                  </div>
                  <div>
                    <span className="micro-label">关键业务</span>
                    <span>
                      {selected.profile.key_workloads?.join("、") || "—"}
                    </span>
                  </div>
                  <div>
                    <span className="micro-label">依赖中间件</span>
                    <span>
                      {selected.profile.dependencies?.join("、") || "—"}
                    </span>
                  </div>
                  <div>
                    <span className="micro-label">依赖声明</span>
                    <span>
                      {selected.profile.dependency_edges?.length
                        ? selected.profile.dependency_edges
                            .map((edge) => {
                              const downstream = [edge.namespace, edge.workload]
                                .filter(Boolean)
                                .join("/");
                              const upstream = edge.upstream_kind === "workload"
                                ? [edge.upstream_namespace, edge.upstream]
                                    .filter(Boolean)
                                    .join("/")
                                : edge.upstream;
                              return `${downstream} → ${edge.upstream_kind}:${upstream}`;
                            })
                            .join("；")
                        : "—"}
                    </span>
                  </div>
                  <div>
                    <span className="micro-label">已知怪癖</span>
                    <span>
                      {selected.profile.known_quirks?.join("；") || "—"}
                    </span>
                  </div>
                  <div>
                    <span className="micro-label">维护计划</span>
                    <span>{selected.profile.maintenance_plan ?? "—"}</span>
                  </div>
                </div>
              </section>
            ) : null}
          </div>
        ) : null}
      </Drawer>

      <Modal
        title={editing ? "编辑目标" : "新增目标"}
        open={editorOpen}
        width={700}
        okText="保存"
        cancelText="取消"
        confirmLoading={saveMutation.isPending}
        onOk={() => form.submit()}
        onCancel={() => setEditorOpen(false)}
        forceRender
      >
        <Form<TargetFormValues>
          form={form}
          layout="vertical"
          requiredMark={false}
          onFinish={save}
          initialValues={{ kind: "middleware", type: "redis" }}
        >
          <div className="target-form-grid">
            <Form.Item
              name="name"
              label="名称"
              rules={[{ required: true, message: "请输入目标名称" }]}
            >
              <Input placeholder="例如：Redis 订单缓存" />
            </Form.Item>
            <Form.Item name="kind" label="目标类型" rules={[{ required: true }]}>
              <Segmented
                options={[
                  { value: "cluster", label: "Kubernetes 集群" },
                  { value: "middleware", label: "中间件" },
                ]}
              />
            </Form.Item>
          </div>

          <Form.Item noStyle shouldUpdate>
            {({ getFieldValue }) =>
              getFieldValue("kind") === "middleware" ? (
                <>
                  <div className="target-form-grid target-form-grid--three">
                    <Form.Item
                      name="type"
                      label="中间件类型"
                      rules={[{ required: true }]}
                    >
                      <Select
                        options={[
                          { value: "redis", label: "Redis" },
                          { value: "kafka", label: "Kafka" },
                          { value: "mysql", label: "MySQL" },
                          { value: "nginx", label: "Nginx" },
                        ]}
                      />
                    </Form.Item>
                    <Form.Item
                      name="address"
                      label="地址"
                      rules={[{ required: true, message: "请输入地址" }]}
                    >
                      <Input placeholder="redis.middleware.svc.cluster.local" />
                    </Form.Item>
                    <Form.Item
                      name="port"
                      label="端口"
                      rules={[{ required: true, message: "请输入端口" }]}
                    >
                      <InputNumber min={1} max={65535} style={{ width: "100%" }} />
                    </Form.Item>
                  </div>
                  <div className="target-form-section-title">
                    <SafetyCertificateOutlined />
                    Secret 引用
                    <span>只记录引用，不输入任何密码</span>
                  </div>
                  <div className="target-form-grid target-form-grid--three">
                    <Form.Item
                      name="cluster_id"
                      label="所属集群"
                      rules={[{ required: true, message: "请选择所属集群" }]}
                    >
                      <Select
                        placeholder="选择 cluster 目标"
                        options={clusters.map((cluster) => ({
                          value: cluster.id,
                          label: cluster.name,
                        }))}
                      />
                    </Form.Item>
                    <Form.Item name="secret_namespace" label="Secret namespace">
                      <Input placeholder="middleware" />
                    </Form.Item>
                    <Form.Item name="secret_name" label="Secret 名称">
                      <Input placeholder="redis-auth" />
                    </Form.Item>
                    <Form.Item name="secret_keys" label="键（逗号分隔）">
                      <Input placeholder="username, password" />
                    </Form.Item>
                  </div>
                  <Form.Item name="secret_description" label="引用说明">
                    <Input placeholder="仅记录 Secret 引用，运行时现取" />
                  </Form.Item>
                </>
              ) : (
                <>
                  <div className="target-form-kubeconfig">
                    <Form.Item
                      name="kubeconfig_path"
                      label="kubeconfig 路径"
                      rules={[{ required: true, message: "请输入 kubeconfig 路径" }]}
                    >
                      <Input placeholder="/run/secrets/kubeconfig" />
                    </Form.Item>
                    <span className="target-form-hint">
                      目标仅保存路径与 context；context 留空时使用 kubeconfig 的 current-context，不保存凭据内容。
                    </span>
                  </div>
                  <Form.Item name="kube_context" label="kubeconfig context（可选）">
                    <Input placeholder="留空则使用 current-context" />
                  </Form.Item>
                  <div className="target-form-grid">
                    <Form.Item name="prometheus_url" label="Prometheus URL">
                      <Input placeholder="https://prometheus.example.com" />
                    </Form.Item>
                    <Form.Item name="loki_url" label="Loki URL">
                      <Input placeholder="https://loki.example.com" />
                    </Form.Item>
                  </div>
                  <div className="target-form-section-title">
                    <ClusterOutlined />
                    集群档案
                    <span>档案逐轮注入 Agent；不保存任何凭据</span>
                  </div>
                  <div className="target-form-grid">
                    <Form.Item name="profile_purpose" label="用途">
                      <Input placeholder="例如：订单与支付主业务集群" />
                    </Form.Item>
                    <Form.Item name="profile_environment" label="环境">
                      <Input placeholder="production / staging" />
                    </Form.Item>
                    <Form.Item name="profile_owner" label="负责人">
                      <Input placeholder="团队或负责人" />
                    </Form.Item>
                    <Form.Item name="profile_oncall" label="值班联系">
                      <Input placeholder="值班群 / 电话 / 邮箱" />
                    </Form.Item>
                  </div>
                  <div className="target-form-grid">
                    <Form.Item
                      name="profile_key_workloads"
                      label="关键业务（每行一项）"
                    >
                      <Input.TextArea rows={3} placeholder={"checkout-api\norder-worker"} />
                    </Form.Item>
                    <Form.Item
                      name="profile_dependencies"
                      label="依赖中间件（每行一项）"
                    >
                      <Input.TextArea rows={3} placeholder={"Redis 订单缓存\nKafka 订单事件"} />
                    </Form.Item>
                  </div>
                  <Form.Item
                    name="profile_dependency_edges"
                    label="依赖声明（每行：工作负载 -> 中间件/工作负载）"
                  >
                    <Input.TextArea
                      rows={3}
                      placeholder={"business/checkout-api -> middleware:order-mysql\nbusiness/checkout-api -> workload:business/order-api"}
                    />
                  </Form.Item>
                  <Form.Item
                    name="profile_known_quirks"
                    label="已知怪癖（每行一项）"
                  >
                    <Input.TextArea rows={3} placeholder={"发布后需等待 2 分钟预热\n节点 node-2 磁盘偶发慢"} />
                  </Form.Item>
                  <Form.Item name="profile_maintenance_plan" label="维护计划">
                    <Input.TextArea rows={2} placeholder="每周日 02:00-04:00 维护窗口" />
                  </Form.Item>
                </>
              )
            }
          </Form.Item>

          <Form.Item name="labels_text" label="标签（每行 key=value）">
            <Input.TextArea
              rows={3}
              placeholder={"env=demo\nrole=order-cache"}
            />
          </Form.Item>
        </Form>
      </Modal>
    </div>
  );
}
