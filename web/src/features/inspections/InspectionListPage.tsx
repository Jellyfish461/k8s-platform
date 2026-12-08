import {
  ArrowRightOutlined,
  ClockCircleOutlined,
  ReloadOutlined,
  SearchOutlined,
} from "@ant-design/icons";
import { useQuery } from "@tanstack/react-query";
import { Button, Input, Select, Table, Tooltip, type TableColumnsType } from "antd";
import { useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";

import { api } from "@/api/endpoints";
import type { InspectionReport } from "@/api/types";
import {
  EmptyState,
  ErrorState,
  LoadingState,
  PageHead,
  relativeTime,
} from "@/components/Primitives";
import { StatStrip } from "@/components/StatStrip";
import { formatDuration } from "@/lib/format";

import { InspectionPill, inspectionStatusMeta, statusRank } from "./status";
import "./inspections.css";

function checkDistribution(report: InspectionReport) {
  const counts = { ok: 0, warn: 0, crit: 0 };
  for (const check of report.checks) counts[check.status] += 1;
  return counts;
}

export function InspectionListPage() {
  const navigate = useNavigate();
  const [status, setStatus] = useState<"all" | "ok" | "warn" | "crit">("all");
  const [targetId, setTargetId] = useState<string>("all");
  const [query, setQuery] = useState("");

  const reportsQuery = useQuery({
    queryKey: ["inspection-reports"],
    queryFn: () => api.listInspectionReports({ page: 1, page_size: 50 }),
  });

  const reports = reportsQuery.data?.items ?? [];

  const stats = useMemo(() => {
    const result = { ok: 0, warn: 0, crit: 0, findings: 0 };
    for (const report of reports) {
      result[report.status] += 1;
      result.findings += report.findings_count;
    }
    return result;
  }, [reports]);

  const targets = useMemo(() => {
    const map = new Map<string, string>();
    for (const report of reports) map.set(report.target_id, report.target_name);
    return [...map.entries()];
  }, [reports]);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return reports
      .filter((report) => status === "all" || report.status === status)
      .filter((report) => targetId === "all" || report.target_id === targetId)
      .filter((report) => {
        if (!needle) return true;
        return `${report.id} ${report.target_name} ${report.summary ?? ""}`
          .toLowerCase()
          .includes(needle);
      })
      .sort(
        (a, b) =>
          statusRank(b.status) - statusRank(a.status) ||
          b.started_at.localeCompare(a.started_at),
      );
  }, [reports, status, targetId, query]);

  const columns: TableColumnsType<InspectionReport> = [
    {
      title: "巡检报告",
      dataIndex: "id",
      width: 250,
      render: (_, report) => (
        <div className="inspection-report-cell">
          <span className="mono inspection-id">{report.id}</span>
          <span className="inspection-summary">
            {report.summary ?? "无摘要"}
          </span>
        </div>
      ),
    },
    {
      title: "目标",
      dataIndex: "target_name",
      width: 190,
      render: (_, report) => (
        <div className="inspection-target-cell">
          <span className="inspection-target-name">{report.target_name}</span>
          <span className="tag-chip">{report.target_type}</span>
        </div>
      ),
    },
    {
      title: "状态",
      dataIndex: "status",
      width: 92,
      render: (value: InspectionReport["status"]) => (
        <InspectionPill status={value} />
      ),
    },
    {
      title: "检查分布",
      key: "checks",
      width: 168,
      render: (_, report) => {
        const counts = checkDistribution(report);
        return (
          <div className="inspection-distribution">
            <span data-tone="ok" title={`OK ${counts.ok}`}>
              {counts.ok} OK
            </span>
            <span data-tone="warn" title={`WARN ${counts.warn}`}>
              {counts.warn} WARN
            </span>
            <span data-tone="crit" title={`CRIT ${counts.crit}`}>
              {counts.crit} CRIT
            </span>
          </div>
        );
      },
    },
    {
      title: "发现",
      dataIndex: "findings_count",
      width: 80,
      render: (value: number) => (
        <span
          className={`inspection-findings${value > 0 ? " is-active" : ""}`}
        >
          {value}
        </span>
      ),
    },
    {
      title: "耗时",
      dataIndex: "duration_ms",
      width: 82,
      render: (value: number) => (
        <span className="mono-meta">{formatDuration(value)}</span>
      ),
    },
    {
      title: "执行时间",
      dataIndex: "started_at",
      width: 110,
      render: (value: string) => (
        <Tooltip title={value}>
          <span className="inspection-time">
            <ClockCircleOutlined />
            {relativeTime(value)}
          </span>
        </Tooltip>
      ),
    },
    {
      key: "open",
      width: 38,
      render: () => <ArrowRightOutlined className="inspection-row-arrow" />,
    },
  ];

  return (
    <div className="page-stack">
      <PageHead
        kicker="INSPECTION / 巡检"
        title="巡检报告"
        description="四类中间件按计划主动检查；越阈值的发现会成为巡检发现信号，与告警走同一条收敛管道。"
        actions={
          <Button
            icon={<ReloadOutlined />}
            loading={reportsQuery.isFetching}
            onClick={() => void reportsQuery.refetch()}
          >
            刷新
          </Button>
        }
      />

      <StatStrip
        items={[
          {
            label: "报告总数",
            value: reports.length,
            note: "最近 24 小时",
          },
          {
            label: "正常",
            value: stats.ok,
            tone: "ok",
            note: "全部检查项通过",
          },
          {
            label: "警告 / 严重",
            value: `${stats.warn} / ${stats.crit}`,
            tone: "warning",
            note: "WARN / CRIT",
          },
          {
            label: "巡检发现",
            value: stats.findings,
            tone: stats.findings > 0 ? "critical" : "ok",
            note: "已归入故障",
          },
        ]}
      />

      <div className="filter-bar">
        <div className="filter-row">
          <div className="filter-field filter-field--wide">
            <label className="filter-label" htmlFor="inspection-search">
              搜索
            </label>
            <Input
              id="inspection-search"
              allowClear
              prefix={<SearchOutlined />}
              placeholder="报告编号、目标或摘要"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
            />
          </div>
          <div className="filter-field">
            <label className="filter-label" htmlFor="inspection-status">
              状态
            </label>
            <Select
              id="inspection-status"
              style={{ width: 132 }}
              value={status}
              onChange={setStatus}
              options={[
                { value: "all", label: `全部 (${reports.length})` },
                {
                  value: "ok",
                  label: `OK (${reports.filter((r) => r.status === "ok").length})`,
                },
                {
                  value: "warn",
                  label: `WARN (${reports.filter((r) => r.status === "warn").length})`,
                },
                {
                  value: "crit",
                  label: `CRIT (${reports.filter((r) => r.status === "crit").length})`,
                },
              ]}
            />
          </div>
          <div className="filter-field">
            <label className="filter-label" htmlFor="inspection-target">
              目标
            </label>
            <Select
              id="inspection-target"
              style={{ width: 190 }}
              value={targetId}
              onChange={setTargetId}
              options={[
                { value: "all", label: "全部目标" },
                ...targets.map(([id, name]) => ({ value: id, label: name })),
              ]}
            />
          </div>
          <div className="filter-summary">
            <span className="dot dot--muted" />
            当前显示 {filtered.length} 份报告
            {status !== "all"
              ? ` · ${inspectionStatusMeta[status].label}`
              : ""}
          </div>
        </div>
      </div>

      <div className="surface inspection-table-wrap">
        {reportsQuery.isLoading ? (
          <LoadingState rows={7} />
        ) : reportsQuery.isError ? (
          <ErrorState
            title="巡检报告暂时不可用"
            copy="Mock 或后端没有返回报告列表，检查演示控制中的接口开关。"
            onRetry={() => void reportsQuery.refetch()}
          />
        ) : filtered.length === 0 ? (
          <EmptyState
            title="没有匹配的巡检报告"
            copy="调整状态、目标或搜索词；巡检调度会在下一周期生成新报告。"
          />
        ) : (
          <Table<InspectionReport>
            className="inspection-table"
            rowKey="id"
            columns={columns}
            dataSource={filtered}
            pagination={false}
            scroll={{ x: 980 }}
            onRow={(report) => ({
              onClick: () => navigate(`/inspections/${report.id}`),
              className: "inspection-row",
            })}
          />
        )}
      </div>
    </div>
  );
}
