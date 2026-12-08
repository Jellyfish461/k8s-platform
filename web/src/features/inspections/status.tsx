import {
  CheckCircleFilled,
  CloseCircleFilled,
  ExclamationCircleFilled,
} from "@ant-design/icons";

import type { InspectionReport } from "@/api/types";
import { StatusPill } from "@/components/Primitives";

export type InspectionStatus = InspectionReport["status"];

export const inspectionStatusMeta: Record<
  InspectionStatus,
  { label: string; tone: "ok" | "warning" | "critical"; icon: typeof CheckCircleFilled }
> = {
  ok: { label: "OK", tone: "ok", icon: CheckCircleFilled },
  warn: { label: "WARN", tone: "warning", icon: ExclamationCircleFilled },
  crit: { label: "CRIT", tone: "critical", icon: CloseCircleFilled },
};

export function InspectionPill({
  status,
  withLabel = false,
}: {
  status: InspectionStatus;
  withLabel?: boolean;
}) {
  const meta = inspectionStatusMeta[status];
  return (
    <StatusPill tone={meta.tone} dot>
      {withLabel ? `${meta.label} · ${statusLabel(status)}` : meta.label}
    </StatusPill>
  );
}

export function statusLabel(status: InspectionStatus): string {
  if (status === "ok") return "正常";
  if (status === "warn") return "警告";
  return "严重";
}

export function statusRank(status: InspectionStatus): number {
  if (status === "crit") return 3;
  if (status === "warn") return 2;
  return 1;
}
