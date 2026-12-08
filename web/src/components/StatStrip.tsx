import type { ReactNode } from "react";

import { Tooltip } from "antd";

import type { Tone } from "@/components/Primitives";

export interface StatItem {
  label: string;
  value: ReactNode;
  note?: ReactNode;
  tone?: Tone;
}

export function StatStrip({ items }: { items: StatItem[] }) {
  return (
    <div className="stat-strip">
      {items.map((item) => (
        <Tooltip
          key={item.label}
          title={item.note}
          placement="top"
          mouseEnterDelay={0.25}
        >
          <div
            className={`stat-cell${item.note ? " stat-cell--hinted" : ""}`}
            data-tone={item.tone ?? "neutral"}
            tabIndex={item.note ? 0 : undefined}
            aria-label={`${item.label}：${item.note ?? ""}`}
          >
            <div className="stat-label">
              <span className="stat-tone-dot" />
              {item.label}
            </div>
            <div className="stat-value">{item.value}</div>
          </div>
        </Tooltip>
      ))}
    </div>
  );
}
