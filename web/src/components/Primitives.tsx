import {
  CheckCircleOutlined,
  ExclamationCircleOutlined,
  InboxOutlined,
  ReloadOutlined,
} from "@ant-design/icons";
import { Button, Popover } from "antd";
import dayjs from "dayjs";
import relativeTimePlugin from "dayjs/plugin/relativeTime";
import "dayjs/locale/zh-cn";
import type { ReactNode } from "react";

import type { Incident, Signal } from "@/api/types";

dayjs.extend(relativeTimePlugin);
dayjs.locale("zh-cn");

export type Tone = "critical" | "warning" | "ok" | "info" | "neutral" | "ink";

export function HelpHint({
  title,
  children,
  label,
}: {
  title: string;
  children: ReactNode;
  label?: string;
}) {
  return (
    <Popover
      trigger="click"
      placement="bottomRight"
      arrow={false}
      overlayClassName="help-popover-layer"
      content={
        <div className="help-popover" role="note">
          <div className="help-popover-title">{title}</div>
          <div className="help-popover-body">{children}</div>
        </div>
      }
    >
      <button
        type="button"
        className="help-hint"
        aria-label={`查看${label ?? title}说明`}
      >
        ?
      </button>
    </Popover>
  );
}

export function StatusPill({
  tone = "neutral",
  children,
  dot = false,
}: {
  tone?: Tone;
  children: ReactNode;
  dot?: boolean;
}) {
  return (
    <span className="status-pill" data-tone={tone}>
      {dot ? <span className={`dot dot--${tone === "critical" ? "crit" : tone === "warning" ? "warn" : "live"}`} /> : null}
      {children}
    </span>
  );
}

export function SeverityMark({
  severity,
  compact = false,
}: {
  severity: Incident["severity"] | Signal["severity"];
  compact?: boolean;
}) {
  const label =
    severity === "critical" ? "严重" : severity === "warning" ? "警告" : "提示";
  return (
    <StatusPill tone={severity === "critical" ? "critical" : severity === "warning" ? "warning" : "info"} dot>
      {compact ? label : `${label} · ${severity}`}
    </StatusPill>
  );
}

export function IncidentStatusPill({ status }: { status: Incident["status"] }) {
  const config = {
    open: { tone: "critical" as Tone, label: "待诊断" },
    diagnosed: { tone: "info" as Tone, label: "已诊断" },
    closed: { tone: "neutral" as Tone, label: "已关闭" },
  }[status];
  return (
    <StatusPill tone={config.tone} dot>
      {config.label}
    </StatusPill>
  );
}

export function PageHead({
  kicker,
  title,
  description,
  actions,
}: {
  kicker: string;
  title: string;
  description?: string;
  actions?: ReactNode;
}) {
  return (
    <header className="page-head">
      <div className="page-head-main">
        <span className="page-kicker" aria-hidden>
          {kicker}
        </span>
        <h1 className="page-title">{title}</h1>
      </div>
      <div className="page-head-side">
        {actions ? <div className="page-actions">{actions}</div> : null}
        {description ? (
          <HelpHint title={title} label={title}>
            {description}
          </HelpHint>
        ) : null}
      </div>
    </header>
  );
}

export function Section({
  title,
  aside,
  help,
  helpTitle,
  children,
  className = "",
}: {
  title: ReactNode;
  aside?: ReactNode;
  help?: ReactNode;
  helpTitle?: string;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section className={`surface ${className}`}>
      <div className="section-head">
        <div className="section-title">{title}</div>
        {aside || help ? (
          <div className="section-head-side">
            {aside ? <div className="section-aside">{aside}</div> : null}
            {help ? (
              <HelpHint title={helpTitle ?? "说明"}>{help}</HelpHint>
            ) : null}
          </div>
        ) : null}
      </div>
      {children}
    </section>
  );
}

export function EmptyState({
  title = "这里还没有内容",
  copy = "调整筛选条件，或等待下一条信号进入平台。",
  action,
}: {
  title?: string;
  copy?: string;
  action?: ReactNode;
}) {
  return (
    <div className="empty-state">
      <div className="state-icon">
        <InboxOutlined />
      </div>
      <div className="state-title">{title}</div>
      <div className="state-copy">{copy}</div>
      {action}
    </div>
  );
}

export function ErrorState({
  title = "数据暂时不可用",
  copy = "平台没有拿到这次请求的响应。检查后端是否就绪，或重新加载。",
  onRetry,
}: {
  title?: string;
  copy?: string;
  onRetry?: () => void;
}) {
  return (
    <div className="error-state">
      <div className="state-icon">
        <ExclamationCircleOutlined />
      </div>
      <div className="state-title">{title}</div>
      <div className="state-copy">{copy}</div>
      {onRetry ? (
        <Button icon={<ReloadOutlined />} onClick={onRetry}>
          重试
        </Button>
      ) : null}
    </div>
  );
}

export function LoadingState({ rows = 5 }: { rows?: number }) {
  return (
    <div className="skeleton-stack" aria-label="加载中">
      {Array.from({ length: rows }).map((_, index) => (
        <div className="skeleton-line" key={index} />
      ))}
    </div>
  );
}

export function MockRibbon({ children = "演示数据" }: { children?: ReactNode }) {
  return (
    <span className="mock-ribbon">
      <span className="dot dot--warn" />
      MOCK · {children}
    </span>
  );
}

export function ConfidenceBar({ value }: { value: number }) {
  const percent = Math.round(Math.max(0, Math.min(1, value)) * 100);
  return (
    <div className="confidence" title={`置信度 ${percent}%`}>
      <div className="confidence-track">
        <div className="confidence-fill" style={{ width: `${percent}%` }} />
      </div>
      <span className="mono-meta">{percent}%</span>
    </div>
  );
}

export function relativeTime(value: string): string {
  const date = dayjs(value);
  const diffMinutes = dayjs().diff(date, "minute");
  if (Math.abs(diffMinutes) < 1) return "刚刚";
  if (Math.abs(diffMinutes) < 60) return date.fromNow();
  return date.format("MM-DD HH:mm");
}

export function exactTime(value: string): string {
  return dayjs(value).format("YYYY-MM-DD HH:mm:ss");
}

export function SuccessNote({ children }: { children: ReactNode }) {
  return (
    <div className="success-note">
      <CheckCircleOutlined />
      <span>{children}</span>
    </div>
  );
}
