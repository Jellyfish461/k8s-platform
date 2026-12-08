import {
  ArrowRightOutlined,
  CloseCircleOutlined,
  FilterOutlined,
  MessageOutlined,
  ReloadOutlined,
  SearchOutlined,
  ThunderboltOutlined,
} from "@ant-design/icons";
import { useQuery } from "@tanstack/react-query";
import {
  Button,
  DatePicker,
  Input,
  Segmented,
  Select,
  Table,
  Tooltip,
} from "antd";
import type { ColumnsType } from "antd/es/table";
import dayjs, { type Dayjs } from "dayjs";
import { useCallback, useMemo, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";

import { api } from "@/api/endpoints";
import type { Incident, Signal } from "@/api/types";
import { useAuth } from "@/auth/AuthProvider";
import {
  EmptyState,
  ErrorState,
  IncidentStatusPill,
  LoadingState,
  PageHead,
  SeverityMark,
  exactTime,
  relativeTime,
} from "@/components/Primitives";
import { StatStrip } from "@/components/StatStrip";
import { useChatUi } from "@/features/chat/ChatContext";
import { formatNumber } from "@/lib/format";

type IncidentStatus = Incident["status"];
type Severity = Incident["severity"];
type SignalKind = Signal["kind"];
type SignalSource = Signal["source"];

type View = "active" | "all" | "closed";
type Sort =
  | "opened_at_desc"
  | "opened_at_asc"
  | "severity_desc"
  | "last_signal_at_desc";

interface Filters {
  q: string;
  view: View;
  severity: Severity[];
  namespace: string[];
  workload: string[];
  node: string[];
  targetId: string;
  signalKind: SignalKind[];
  source: SignalSource[];
  rootCauseTag: string[];
  from?: string;
  to?: string;
  sort: Sort;
  page: number;
}

const statusOptions: { label: string; value: View }[] = [
  { label: "未关闭", value: "active" },
  { label: "全部", value: "all" },
  { label: "已关闭", value: "closed" },
];

const severityOptions: { label: string; value: Severity }[] = [
  { label: "严重", value: "critical" },
  { label: "警告", value: "warning" },
  { label: "提示", value: "info" },
];

const signalKindOptions: { label: string; value: SignalKind }[] = [
  { label: "告警", value: "alert" },
  { label: "事件", value: "event" },
  { label: "巡检发现", value: "finding" },
];

const sourceOptions: { label: string; value: SignalSource }[] = [
  { label: "Alertmanager", value: "alertmanager" },
  { label: "Kubernetes", value: "kubernetes" },
  { label: "巡检", value: "inspection" },
];

const sortOptions: { label: string; value: Sort }[] = [
  { label: "最近开启", value: "opened_at_desc" },
  { label: "最早开启", value: "opened_at_asc" },
  { label: "严重优先", value: "severity_desc" },
  { label: "最近信号", value: "last_signal_at_desc" },
];

function csv(value: string | null): string[] {
  return (value ?? "")
    .split(",")
    .map((part) => part.trim())
    .filter(Boolean);
}

function parseFilters(search: URLSearchParams): Filters {
  const view = search.get("view");
  const sort = search.get("sort");
  const page = Number(search.get("page") ?? 1);
  return {
    q: search.get("q") ?? "",
    view: view === "all" || view === "closed" ? view : "active",
    severity: csv(search.get("severity")) as Severity[],
    namespace: csv(search.get("namespace")),
    workload: csv(search.get("workload")),
    node: csv(search.get("node")),
    targetId: search.get("target_id") ?? "",
    signalKind: csv(search.get("signal_kind")) as SignalKind[],
    source: csv(search.get("source")) as SignalSource[],
    rootCauseTag: csv(search.get("tag")),
    from: search.get("from") || undefined,
    to: search.get("to") || undefined,
    sort:
      sort === "opened_at_asc" ||
      sort === "severity_desc" ||
      sort === "last_signal_at_desc"
        ? sort
        : "opened_at_desc",
    page: Number.isFinite(page) && page > 0 ? page : 1,
  };
}

function serializeFilters(filters: Filters): URLSearchParams {
  const next = new URLSearchParams();
  if (filters.q) next.set("q", filters.q);
  if (filters.view !== "active") next.set("view", filters.view);
  if (filters.severity.length)
    next.set("severity", filters.severity.join(","));
  if (filters.namespace.length)
    next.set("namespace", filters.namespace.join(","));
  if (filters.workload.length)
    next.set("workload", filters.workload.join(","));
  if (filters.node.length) next.set("node", filters.node.join(","));
  if (filters.targetId) next.set("target_id", filters.targetId);
  if (filters.signalKind.length)
    next.set("signal_kind", filters.signalKind.join(","));
  if (filters.source.length) next.set("source", filters.source.join(","));
  if (filters.rootCauseTag.length)
    next.set("tag", filters.rootCauseTag.join(","));
  if (filters.from) next.set("from", filters.from);
  if (filters.to) next.set("to", filters.to);
  if (filters.sort !== "opened_at_desc") next.set("sort", filters.sort);
  if (filters.page > 1) next.set("page", String(filters.page));
  return next;
}

function statusesFor(view: View): IncidentStatus[] {
  if (view === "active") return ["open", "diagnosed"];
  if (view === "closed") return ["closed"];
  return [];
}

function activeFilterCount(filters: Filters): number {
  return [
    filters.severity.length,
    filters.namespace.length,
    filters.workload.length,
    filters.node.length,
    filters.targetId,
    filters.signalKind.length,
    filters.source.length,
    filters.rootCauseTag.length,
    filters.from,
    filters.to,
  ].filter(Boolean).length;
}

function unique<T>(values: T[]): T[] {
  return [...new Set(values)];
}

const defaultFilters: Filters = {
  q: "",
  view: "active",
  severity: [],
  namespace: [],
  workload: [],
  node: [],
  targetId: "",
  signalKind: [],
  source: [],
  rootCauseTag: [],
  sort: "opened_at_desc",
  page: 1,
};

export function IncidentListPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const navigate = useNavigate();
  const { user } = useAuth();
  const { openChat, setContext } = useChatUi();
  const filters = useMemo(() => parseFilters(searchParams), [searchParams]);

  const update = useCallback(
    (patch: Partial<Filters>, resetPage = true) => {
      const next: Filters = {
        ...filters,
        ...patch,
        page: resetPage ? 1 : (patch.page ?? filters.page),
      };
      setSearchParams(serializeFilters(next), { replace: true });
    },
    [filters, setSearchParams],
  );

  const clear = () => {
    setSearchParams(serializeFilters(defaultFilters), { replace: true });
  };

  const query = useQuery({
    queryKey: ["incidents", "list", filters],
    queryFn: () =>
      api.listIncidents({
        q: filters.q || undefined,
        status: statusesFor(filters.view),
        severity: filters.severity.length ? filters.severity : undefined,
        namespace: filters.namespace.length ? filters.namespace : undefined,
        workload: filters.workload.length ? filters.workload : undefined,
        node: filters.node.length ? filters.node : undefined,
        target_id: filters.targetId || undefined,
        signal_kind: filters.signalKind.length ? filters.signalKind : undefined,
        source: filters.source.length ? filters.source : undefined,
        root_cause_tag: filters.rootCauseTag.length
          ? filters.rootCauseTag
          : undefined,
        from: filters.from,
        to: filters.to,
        sort: filters.sort,
        page: filters.page,
        page_size: 20,
      }),
    refetchInterval: 30_000,
  });

  const facetsQuery = useQuery({
    queryKey: ["incidents", "facets"],
    queryFn: () => api.listIncidents({ page: 1, page_size: 100 }),
    staleTime: 60_000,
  });

  const facets = useMemo(() => {
    const items = facetsQuery.data?.items ?? [];
    const targetMap = new Map<string, string>();
    for (const item of items) {
      if (item.target_id && item.target_name) {
        targetMap.set(item.target_id, item.target_name);
      }
    }
    return {
      namespaces: unique(
        items.map((item) => item.namespace).filter(Boolean) as string[],
      ),
      workloads: unique(
        items.map((item) => item.workload).filter(Boolean) as string[],
      ),
      nodes: unique(items.map((item) => item.node).filter(Boolean) as string[]),
      targets: [...targetMap.entries()].map(([id, name]) => ({ id, name })),
      tags: unique(items.flatMap((item) => item.root_cause_tags)).slice(0, 30),
    };
  }, [facetsQuery.data]);

  const counts = query.data?.counts;
  const items = query.data?.items ?? [];
  const filterCount = activeFilterCount(filters);
  const [advancedOpen, setAdvancedOpen] = useState(() =>
    Boolean(
      filters.namespace.length ||
        filters.workload.length ||
        filters.node.length ||
        filters.targetId ||
        filters.signalKind.length ||
        filters.source.length ||
        filters.rootCauseTag.length ||
        filters.from ||
        filters.to ||
        filters.sort !== "opened_at_desc",
    ),
  );

  const columns: ColumnsType<Incident> = [
    {
      title: "级别",
      dataIndex: "severity",
      width: 92,
      render: (severity: Severity) => (
        <SeverityMark severity={severity} compact />
      ),
    },
    {
      title: "故障",
      dataIndex: "title",
      render: (_, incident) => (
        <div className="incident-main-cell">
          <div className="incident-title-row">
            <Link to={`/incidents/${incident.id}`}>{incident.title}</Link>
            {incident.suppressed_signal_count ? (
              <Tooltip
                title={`${incident.suppressed_signal_count} 条下游信号已被抑制`}
              >
                <span className="suppressed-mark">
                  抑制 {incident.suppressed_signal_count}
                </span>
              </Tooltip>
            ) : null}
          </div>
          <div className="incident-id-line mono">
            {incident.id}
            <span>·</span>
            <span>开启 {relativeTime(incident.opened_at)}</span>
          </div>
          {incident.summary ? (
            <p className="incident-summary-line">{incident.summary}</p>
          ) : null}
        </div>
      ),
    },
    {
      title: "作用域",
      dataIndex: "namespace",
      width: 208,
      render: (_, incident) => (
        <div className="incident-scope">
          <span className="scope-line">
            <span className="scope-key">ns</span>
            <span className="mono">{incident.namespace ?? "—"}</span>
          </span>
          <span className="scope-line">
            <span className="scope-key">workload</span>
            <span className="mono">{incident.workload ?? "—"}</span>
          </span>
          <span className="scope-line">
            <span className="scope-key">node</span>
            <span className="mono">{incident.node ?? "—"}</span>
          </span>
          <span className="scope-line">
            <span className="scope-key">target</span>
            <span className="mono">{incident.target_name ?? "—"}</span>
          </span>
        </div>
      ),
    },
    {
      title: "信号",
      dataIndex: "signal_count",
      width: 86,
      render: (count: number, incident) => (
        <div className="signal-count-cell">
          <strong>{formatNumber(count)}</strong>
          <span>条</span>
          {incident.suppressed_signal_count ? (
            <em>{incident.suppressed_signal_count} 抑制</em>
          ) : null}
        </div>
      ),
    },
    {
      title: "状态",
      dataIndex: "status",
      width: 104,
      render: (status: IncidentStatus) => (
        <IncidentStatusPill status={status} />
      ),
    },
    {
      title: "根因标签",
      dataIndex: "root_cause_tags",
      width: 158,
      render: (tags: string[]) => (
        <div className="tag-list">
          {tags.slice(0, 3).map((tag) => (
            <span className="tag-chip" key={tag}>
              {tag}
            </span>
          ))}
        </div>
      ),
    },
    {
      title: "最近信号",
      dataIndex: "last_signal_at",
      width: 102,
      render: (value: string) => (
        <Tooltip title={exactTime(value)}>
          <span className="mono-meta">{relativeTime(value)}</span>
        </Tooltip>
      ),
    },
    {
      title: "",
      key: "go",
      width: 34,
      render: () => <ArrowRightOutlined className="row-arrow" />,
    },
  ];

  return (
    <div className="incidents-page">
      <PageHead
        kicker="INCIDENTS / 收敛后的排障单元"
        title="故障"
        description="告警、事件与巡检发现经去重、抑制、成组后形成的排障单元。打开一个故障，同时看到信号、规则诊断与 Agent 诊断。"
        actions={
          <>
            <Button
              icon={<MessageOutlined />}
              onClick={() => {
                setContext({ type: "none", label: "故障列表" });
                openChat({ type: "none", label: "故障列表" });
              }}
            >
              问 Agent
            </Button>
            <Button
              icon={<ReloadOutlined />}
              loading={query.isFetching}
              onClick={() => void query.refetch()}
            >
              刷新
            </Button>
          </>
        }
      />

      <StatStrip
        items={[
          {
            label: "未关闭",
            value: formatNumber(
              (counts?.open ?? 0) + (counts?.diagnosed ?? 0),
            ),
            note: `${counts?.diagnosed ?? 0} 个已诊断`,
            tone: "info",
          },
          {
            label: "严重故障",
            value: formatNumber(counts?.critical),
            note: "critical 级别",
            tone: "critical",
          },
          {
            label: "已诊断",
            value: formatNumber(counts?.diagnosed),
            note: "规则或 Agent 已写回",
            tone: "ok",
          },
          {
            label: "已关闭",
            value: formatNumber(counts?.closed),
            note: "可沉淀为案例",
            tone: "neutral",
          },
        ]}
      />

      <div className="filter-bar incident-filter-bar">
        <div className="filter-row">
          <div className="filter-field filter-field--wide">
            <span className="filter-label">搜索</span>
            <Input
              allowClear
              prefix={<SearchOutlined />}
              placeholder="标题 / workload / 标签 / 故障编号"
              value={filters.q}
              onChange={(event) => update({ q: event.target.value })}
            />
          </div>
          <div className="filter-field">
            <span className="filter-label">状态视图</span>
            <Segmented
              options={statusOptions}
              value={filters.view}
              onChange={(value) => update({ view: value as View })}
            />
          </div>
          <div className="filter-field">
            <span className="filter-label">严重级别</span>
            <Select
              mode="multiple"
              allowClear
              maxTagCount="responsive"
              placeholder="全部级别"
              options={severityOptions}
              value={filters.severity}
              onChange={(value) => update({ severity: value })}
              style={{ minWidth: 154 }}
            />
          </div>
          <button
            type="button"
            className={`filter-more-button${advancedOpen ? " is-open" : ""}`}
            aria-expanded={advancedOpen}
            onClick={() => setAdvancedOpen((value) => !value)}
          >
            <FilterOutlined />
            更多筛选
            {filterCount ? (
              <span className="filter-more-count">{filterCount}</span>
            ) : null}
          </button>
        </div>

        <div
          className={`filter-advanced-wrap${advancedOpen ? " is-open" : ""}`}
        >
          <div>
            <div className="filter-advanced">
              <div className="filter-field">
                <span className="filter-label">排序</span>
                <Select
                  options={sortOptions}
                  value={filters.sort}
                  onChange={(value) => update({ sort: value })}
                  style={{ minWidth: 124 }}
                />
              </div>
              <div className="filter-field filter-time">
                <span className="filter-label">开启时间</span>
                <DatePicker.RangePicker
                  allowEmpty={[true, true]}
                  value={
                    filters.from || filters.to
                      ? [
                          filters.from ? dayjs(filters.from) : null,
                          filters.to ? dayjs(filters.to) : null,
                        ]
                      : null
                  }
                  onChange={(dates) => {
                    const [start, end] = (dates ?? [null, null]) as [
                      Dayjs | null,
                      Dayjs | null,
                    ];
                    update({
                      from: start?.startOf("day").toISOString(),
                      to: end?.endOf("day").toISOString(),
                    });
                  }}
                />
              </div>
              <Select
                mode="multiple"
                allowClear
                placeholder="命名空间"
                options={facets.namespaces.map((value) => ({
                  label: value,
                  value,
                }))}
                value={filters.namespace}
                onChange={(value) => update({ namespace: value })}
                className="filter-compact"
              />
              <Select
                mode="multiple"
                allowClear
                placeholder="工作负载"
                options={facets.workloads.map((value) => ({
                  label: value,
                  value,
                }))}
                value={filters.workload}
                onChange={(value) => update({ workload: value })}
                className="filter-compact"
              />
              <Select
                mode="multiple"
                allowClear
                placeholder="节点"
                options={facets.nodes.map((value) => ({ label: value, value }))}
                value={filters.node}
                onChange={(value) => update({ node: value })}
                className="filter-compact"
              />
              <Select
                allowClear
                placeholder="目标"
                options={facets.targets.map((target) => ({
                  label: target.name,
                  value: target.id,
                }))}
                value={filters.targetId || undefined}
                onChange={(value) => update({ targetId: value ?? "" })}
                className="filter-compact"
              />
              <Select
                mode="multiple"
                allowClear
                placeholder="信号类型"
                options={signalKindOptions}
                value={filters.signalKind}
                onChange={(value) => update({ signalKind: value })}
                className="filter-compact"
              />
              <Select
                mode="multiple"
                allowClear
                placeholder="来源"
                options={sourceOptions}
                value={filters.source}
                onChange={(value) => update({ source: value })}
                className="filter-compact"
              />
              <Select
                mode="multiple"
                allowClear
                placeholder="根因标签"
                options={facets.tags.map((value) => ({ label: value, value }))}
                value={filters.rootCauseTag}
                onChange={(value) => update({ rootCauseTag: value })}
                className="filter-compact filter-compact--wide"
              />
            </div>
          </div>
        </div>

        <div className="filter-summary">
          <span>
            共 <strong>{query.data?.total ?? 0}</strong> 个故障
          </span>
          {filterCount ? (
            <>
              <span className="filter-divider">/</span>
              <span>{filterCount} 个筛选条件</span>
              <button type="button" className="filter-clear" onClick={clear}>
                <CloseCircleOutlined /> 清空
              </button>
            </>
          ) : null}
          <span className="filter-summary-spacer" />
        </div>
      </div>

      <div className="surface incident-table-surface">
        {query.isLoading ? (
          <LoadingState rows={8} />
        ) : query.isError ? (
          <ErrorState
            title="故障列表暂时不可用"
            copy={
              query.error instanceof Error
                ? query.error.message
                : "平台没有拿到故障列表响应。"
            }
            onRetry={() => void query.refetch()}
          />
        ) : items.length === 0 ? (
          <EmptyState
            title="没有匹配的故障"
            copy="当前筛选条件下没有故障。清空筛选，或等待下一条信号进入平台。"
            action={
              filterCount ? (
                <Button onClick={clear}>清空筛选</Button>
              ) : (
                <Button
                  icon={<ThunderboltOutlined />}
                  onClick={() => navigate("/targets")}
                >
                  查看目标连接
                </Button>
              )
            }
          />
        ) : (
          <Table<Incident>
            className="ops-table incident-table"
            rowKey="id"
            columns={columns}
            dataSource={items}
            pagination={{
              current: filters.page,
              pageSize: 20,
              total: query.data?.total ?? 0,
              showSizeChanger: false,
              hideOnSinglePage: false,
              showTotal: (total) => `共 ${total} 个故障`,
              onChange: (page) => update({ page }, false),
            }}
            onRow={(incident) => ({
              onClick: (event) => {
                if ((event.target as HTMLElement).closest("a,button")) return;
                navigate(`/incidents/${incident.id}`);
              },
            })}
            rowClassName={(incident) =>
              `incident-row severity-${incident.severity}`
            }
          />
        )}
      </div>

      <div className="incident-list-foot">
        <span>
          <span className="dot dot--live" /> 信号持续收敛中
        </span>
        <span className="mono">自动刷新间隔 30s</span>
      </div>
    </div>
  );
}
