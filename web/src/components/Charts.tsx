import { useId } from "react";

import type { MetricSeries } from "@/api/types";
import { formatNumber } from "@/lib/format";

const toneColor: Record<string, string> = {
  teal: "#0d5c58",
  critical: "#b54136",
  warning: "#b67625",
  info: "#2f6488",
  ok: "#2c7354",
  ink: "#17211e",
};

export interface ChartPoint {
  timestamp: string;
  value: number;
}

export function Sparkline({
  points,
  width = 220,
  height = 64,
  tone = "teal",
  area = true,
  showLast = true,
}: {
  points: ChartPoint[];
  width?: number;
  height?: number;
  tone?: keyof typeof toneColor;
  area?: boolean;
  showLast?: boolean;
}) {
  const gradientId = useId().replace(/:/g, "");
  if (!points.length) {
    return <div className="sparkline-empty">暂无数据点</div>;
  }
  const padding = 4;
  const values = points.map((point) => point.value);
  const min = Math.min(...values);
  const max = Math.max(...values);
  const span = max - min || Math.max(Math.abs(max), 1);
  const x = (index: number) =>
    padding +
    (index / Math.max(points.length - 1, 1)) * (width - padding * 2);
  const y = (value: number) =>
    height -
    padding -
    ((value - min) / span) * (height - padding * 2);
  const line = points
    .map((point, index) => `${index === 0 ? "M" : "L"}${x(index)},${y(point.value)}`)
    .join(" ");
  const areaPath = `${line} L${x(points.length - 1)},${height - padding} L${x(0)},${height - padding} Z`;
  const color = toneColor[tone] ?? toneColor.teal;
  const last = points[points.length - 1];

  return (
    <svg
      className="sparkline"
      viewBox={`0 0 ${width} ${height}`}
      role="img"
      aria-label={`趋势图，最后值 ${last.value}`}
      preserveAspectRatio="none"
    >
      {area ? (
        <>
          <defs>
            <linearGradient id={gradientId} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor={color} stopOpacity="0.2" />
              <stop offset="100%" stopColor={color} stopOpacity="0.01" />
            </linearGradient>
          </defs>
          <path d={areaPath} fill={`url(#${gradientId})`} />
        </>
      ) : null}
      <path
        d={line}
        fill="none"
        stroke={color}
        strokeWidth="1.8"
        strokeLinejoin="round"
        strokeLinecap="round"
        vectorEffect="non-scaling-stroke"
      />
      {showLast ? (
        <circle
          cx={x(points.length - 1)}
          cy={y(last.value)}
          r="2.6"
          fill={color}
          stroke="#fbfbf6"
          strokeWidth="1.5"
        />
      ) : null}
    </svg>
  );
}

export function MetricCard({
  series,
  tone,
}: {
  series: MetricSeries;
  tone?: "teal" | "critical" | "warning" | "info" | "ok" | "ink";
}) {
  const values = series.points.map((point) => point.value);
  const latest = values.length ? values[values.length - 1] : undefined;
  const previous = values.length > 1 ? values[values.length - 2] : undefined;
  const delta =
    latest !== undefined && previous !== undefined ? latest - previous : undefined;
  return (
    <div className="metric-card">
      <div className="metric-card-head">
        <span className="metric-label">{series.label}</span>
        <span className="mono-meta">{series.key}</span>
      </div>
      <div className="metric-value">
        {formatNumber(latest)}
        <small>{series.unit}</small>
        {delta !== undefined ? (
          <span
            className={`metric-delta ${delta > 0 ? "is-up" : delta < 0 ? "is-down" : ""}`}
          >
            {delta > 0 ? "+" : ""}
            {formatNumber(delta)}
          </span>
        ) : null}
      </div>
      <Sparkline
        points={series.points}
        tone={tone ?? (series.key.includes("restart") ? "critical" : "teal")}
        height={54}
      />
    </div>
  );
}

export function MiniBars({
  values,
  tone = "teal",
  height = 44,
}: {
  values: number[];
  tone?: keyof typeof toneColor;
  height?: number;
}) {
  if (!values.length) return <div className="sparkline-empty">暂无数据</div>;
  const max = Math.max(...values, 1);
  const color = toneColor[tone] ?? toneColor.teal;
  return (
    <div className="mini-bars" style={{ height }} aria-hidden>
      {values.map((value, index) => (
        <span
          key={index}
          style={{
            height: `${Math.max(4, (value / max) * 100)}%`,
            background: color,
            opacity: 0.35 + (index / values.length) * 0.65,
          }}
        />
      ))}
    </div>
  );
}
