import {
  ArrowLeftOutlined,
  ClockCircleOutlined,
  MessageOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
} from "@ant-design/icons";
import { useQuery } from "@tanstack/react-query";
import { Button } from "antd";
import { useEffect } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";

import { api } from "@/api/endpoints";
import type { InspectionCheck } from "@/api/types";
import { MetricCard } from "@/components/Charts";
import {
  EmptyState,
  ErrorState,
  LoadingState,
  PageHead,
  SeverityMark,
  StatusPill,
  exactTime,
  relativeTime,
} from "@/components/Primitives";
import { StatStrip } from "@/components/StatStrip";
import { useChatUi } from "@/features/chat/ChatContext";
import { formatDuration, formatNumber } from "@/lib/format";

import {
  InspectionPill,
  inspectionStatusMeta,
  statusLabel,
} from "./status";
import "./inspections.css";

function CheckRow({ check }: { check: InspectionCheck }) {
  const meta = inspectionStatusMeta[check.status];
  const Icon = meta.icon;
  const hasMetric = check.observed !== undefined;
  const denominator =
    check.threshold ??
    (check.unit === "%" && check.observed !== undefined ? 100 : undefined);
  const ratio =
    hasMetric && denominator && denominator > 0
      ? Math.min(1.2, (check.observed ?? 0) / denominator)
      : undefined;
  return (
    <div className="inspection-check" data-status={check.status}>
      <div className="inspection-check-icon">
        <Icon />
      </div>
      <div className="inspection-check-main">
        <div className="inspection-check-head">
          <span className="inspection-check-name">{check.name}</span>
          {check.key ? (
            <span className="mono-meta">{check.key}</span>
          ) : null}
          <InspectionPill status={check.status} />
        </div>
        <div className="inspection-check-summary">{check.summary}</div>
        {check.detail ? (
          <div className="inspection-check-detail">{check.detail}</div>
        ) : null}
        {ratio !== undefined ? (
          <div className="inspection-gauge">
            <div className="inspection-gauge-track">
              <span
                data-status={check.status}
                style={{ width: `${Math.min(100, ratio * 100)}%` }}
              />
              {check.threshold !== undefined ? (
                <i title={`阈值 ${check.threshold}`} />
              ) : null}
            </div>
            <div className="inspection-gauge-meta">
              <span>
                观测 <strong>{formatNumber(check.observed)}</strong>
                {check.unit ?? ""}
              </span>
              {check.threshold !== undefined ? (
                <span>
                  阈值 <strong>{formatNumber(check.threshold)}</strong>
                  {check.unit ?? ""}
                </span>
              ) : null}
            </div>
          </div>
        ) : null}
      </div>
    </div>
  );
}

export function InspectionDetailPage() {
  const { reportId = "" } = useParams();
  const navigate = useNavigate();
  const { openChat, setContext } = useChatUi();

  const reportQuery = useQuery({
    queryKey: ["inspection-report", reportId],
    queryFn: () => api.getInspectionReport(reportId),
    enabled: Boolean(reportId),
  });

  const report = reportQuery.data;

  useEffect(() => {
    if (!report) return;
    setContext({
      type: "inspection",
      id: report.id,
      label: `当前针对巡检报告 #${report.id}`,
    });
  }, [report, setContext]);

  if (reportQuery.isLoading) {
    return (
      <div className="surface">
        <LoadingState rows={8} />
      </div>
    );
  }

  if (reportQuery.isError || !report) {
    return (
      <ErrorState
        title="巡检报告不可用"
        copy="报告可能不存在，或 mock / 后端接口被关闭。"
        onRetry={() => void reportQuery.refetch()}
      />
    );
  }

  const counts = { ok: 0, warn: 0, crit: 0 };
  for (const check of report.checks) counts[check.status] += 1;

  return (
    <div className="page-stack">
      <button
        type="button"
        className="back-link"
        onClick={() => navigate("/inspections")}
      >
        <ArrowLeftOutlined />
        返回巡检报告
      </button>

      <PageHead
        kicker={`INSPECTION / ${report.id}`}
        title={report.target_name}
        description={report.summary}
        actions={
          <>
            <Button
              icon={<MessageOutlined />}
              onClick={() =>
                openChat({
                  type: "inspection",
                  id: report.id,
                  label: `当前针对巡检报告 #${report.id}`,
                })
              }
            >
              问 Agent
            </Button>
            <Button
              icon={<ReloadOutlined />}
              loading={reportQuery.isFetching}
              onClick={() => void reportQuery.refetch()}
            >
              刷新
            </Button>
          </>
        }
      />

      <div className="inspection-hero">
        <div className="inspection-hero-main">
          <InspectionPill status={report.status} withLabel />
          <span className="meta-chip">
            <SafetyCertificateOutlined />
            {report.target_type}
          </span>
          <span className="meta-chip">
            <ClockCircleOutlined />
            {formatDuration(report.duration_ms)}
          </span>
          <span className="meta-chip">
            开始于 {relativeTime(report.started_at)}
          </span>
        </div>
        <div className="inspection-hero-time">
          <span className="micro-label">完整时间</span>
          <span className="mono-meta">
            {exactTime(report.started_at)} → {exactTime(report.finished_at)}
          </span>
        </div>
      </div>

      <StatStrip
        items={[
          {
            label: "检查项",
            value: report.check_count,
            note: `${counts.ok} OK · ${counts.warn} WARN · ${counts.crit} CRIT`,
          },
          {
            label: "巡检发现",
            value: report.findings_count,
            tone: report.findings_count > 0 ? "warning" : "ok",
            note: "越阈值时自动成为信号",
          },
          {
            label: "最差状态",
            value: statusLabel(report.status),
            tone:
              report.status === "crit"
                ? "critical"
                : report.status === "warn"
                  ? "warning"
                  : "ok",
            note: inspectionStatusMeta[report.status].label,
          },
          {
            label: "耗时",
            value: formatDuration(report.duration_ms),
            note: "单次巡检执行",
          },
        ]}
      />

      {report.status !== "ok" ? (
        <div className="inspection-banner" data-status={report.status}>
          <span className="inspection-banner-mark">
            {inspectionStatusMeta[report.status].label}
          </span>
          <div>
            <strong>本次巡检发现需要关注的检查项。</strong>
            <p>
              越阈值的检查项已合成为巡检发现信号，并按收敛规则归入故障；处置仍需经护栏与审批。
            </p>
          </div>
        </div>
      ) : null}

      <div className="inspection-detail-grid">
        <section className="surface inspection-section">
          <div className="section-head">
            <div className="section-title">检查项</div>
            <div className="section-aside">
              {report.checks.length} 项 · 按风险排序
            </div>
          </div>
          <div className="inspection-checks">
            {report.checks.length ? (
              report.checks.map((check) => (
                <CheckRow key={check.id} check={check} />
              ))
            ) : (
              <EmptyState
                title="本次巡检没有检查项"
                copy="目标可能尚未注册采集器；下一轮巡检会重新执行已配置的检查。"
              />
            )}
          </div>
        </section>

        <div className="inspection-side">
          <section className="surface inspection-section">
            <div className="section-head">
              <div className="section-title">趋势</div>
              <div className="section-aside">最近 1 小时</div>
            </div>
            <div className="inspection-trend">
              {report.trend?.length ? (
                report.trend.map((series) => (
                  <MetricCard key={series.key} series={series} />
                ))
              ) : (
                <div className="trend-placeholder">
                  <div className="trend-placeholder-lines" aria-hidden>
                    <span />
                    <span />
                    <span />
                    <span />
                    <span />
                  </div>
                  <strong>趋势数据未采集</strong>
                  <p>
                    本次巡检没有返回时间序列。后续接真实 Prometheus 后，会在这里显示阈值水位变化。
                  </p>
                </div>
              )}
            </div>
          </section>

          <section className="surface inspection-section">
            <div className="section-head">
              <div className="section-title">巡检发现</div>
              <div className="section-aside">
                {report.findings.length} 条信号
              </div>
            </div>
            {report.findings.length ? (
              <div className="inspection-findings-list">
                {report.findings.map((signal) => (
                  <Link
                    to={`/incidents/${signal.incident_id}`}
                    className="inspection-finding"
                    key={signal.id}
                  >
                    <div className="inspection-finding-head">
                      <SeverityMark severity={signal.severity} compact />
                      <span className="mono-meta">{signal.name}</span>
                    </div>
                    <div className="inspection-finding-message">
                      {signal.message}
                    </div>
                    <div className="inspection-finding-foot">
                      <span>
                        故障 <span className="mono">{signal.incident_id}</span>
                      </span>
                      <span>
                        {relativeTime(signal.first_seen)} →{" "}
                        {relativeTime(signal.last_seen)}
                      </span>
                    </div>
                  </Link>
                ))}
              </div>
            ) : (
              <div className="inspection-findings-empty">
                <StatusPill tone="ok" dot>
                  无巡检发现
                </StatusPill>
                <p>所有检查项均在阈值内，本次巡检没有生成信号。</p>
              </div>
            )}
          </section>

          {report.notes ? (
            <section className="inspection-notes">
              <div className="micro-label">值班建议</div>
              <p>{report.notes}</p>
            </section>
          ) : null}
        </div>
      </div>
    </div>
  );
}
