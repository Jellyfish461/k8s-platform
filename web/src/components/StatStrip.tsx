import type { ReactNode } from "react";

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
        <div className="stat-cell" key={item.label} data-tone={item.tone ?? "neutral"}>
          <div className="stat-label">{item.label}</div>
          <div className="stat-value">{item.value}</div>
          {item.note ? <div className="stat-note">{item.note}</div> : null}
        </div>
      ))}
    </div>
  );
}
