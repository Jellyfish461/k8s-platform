export interface SignalCase {
  kind: string;
  name: string;
  namespace?: string;
  workload?: string;
  node?: string;
}

export interface IncidentCase {
  id: string;
  title: string;
  namespace?: string;
  workload?: string;
  node?: string;
  target_id: string;
  target_name?: string;
}

export interface IncidentDetailCase {
  incident: IncidentCase;
  signals: SignalCase[];
}

export interface IncidentPageCase {
  items: IncidentCase[];
  total: number;
  page: number;
  page_size: number;
}

export function apiFailureLabel(
  method: string,
  status: number,
  pathname: string,
): string | null {
  if (!pathname.startsWith("/api/") || status < 400) return null;
  return `${method} ${pathname} -> ${status}`;
}

export function sanitizeSensitiveText(value: string): string {
  return value
    .replace(/https?:\/\/[^\s"'<>]+/g, "<url>")
    .replace(/\b(?:\d{1,3}\.){3}\d{1,3}\b/g, "<ip>");
}

export function findPositionedIncident(
  details: IncidentDetailCase[],
): IncidentDetailCase | undefined {
  return details.find(
    (detail) =>
      Boolean(detail.incident.namespace) &&
      Boolean(detail.incident.workload) &&
      detail.signals.some(
        (signal) => signal.kind === "alert" || signal.kind === "event",
      ),
  );
}

export function findUnpositionedFinding(
  details: IncidentDetailCase[],
): IncidentDetailCase | undefined {
  return details.find(
    (detail) =>
      !detail.incident.namespace &&
      !detail.incident.workload &&
      !detail.incident.node &&
      detail.signals.some(
        (signal) =>
          signal.kind === "finding" &&
          !signal.namespace &&
          !signal.workload &&
          !signal.node,
      ),
  );
}

export function findTargetIncident(
  details: IncidentDetailCase[],
  targetID: string,
): IncidentDetailCase | undefined {
  return details.find((detail) => detail.incident.target_id === targetID);
}

export function findClusterFinding(
  details: IncidentDetailCase[],
  signalName: string,
): IncidentDetailCase | undefined {
  return details.find(
    (detail) =>
      !detail.incident.namespace &&
      !detail.incident.workload &&
      !detail.incident.node &&
      detail.signals.some(
        (signal) =>
          signal.kind === "finding" &&
          (signal.name === signalName || signal.name.includes(signalName)),
      ),
  );
}
