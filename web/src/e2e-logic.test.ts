import { describe, expect, it } from "vitest";

import {
  apiFailureLabel,
  findClusterFinding,
  findPositionedIncident,
  findTargetIncident,
  findUnpositionedFinding,
  sanitizeSensitiveText,
  type IncidentDetailCase,
} from "../e2e/logic";

const details: IncidentDetailCase[] = [
  {
    incident: {
      id: "inc-positioned",
      title: "CrashLoop",
      namespace: "business",
      workload: "fault-bad-env",
      target_id: "tgt-business",
    },
    signals: [{ kind: "alert", name: "KubePodCrashLooping" }],
  },
  {
    incident: {
      id: "inc-finding",
      title: "PVC 用量",
      target_id: "tgt-business",
    },
    signals: [{ kind: "finding", name: "cluster.pvc_used_percent" }],
  },
  {
    incident: {
      id: "inc-second",
      title: "checkout-api",
      workload: "checkout-api",
      target_id: "tgt-second",
    },
    signals: [{ kind: "event", name: "BackOff" }],
  },
  {
    incident: {
      id: "inc-crashloop",
      title: "business：1 个工作负载：business/fault-crashloop-no-alert(1)",
      target_id: "tgt-business",
    },
    signals: [
      { kind: "finding", name: "CrashLoopBackOff 工作负载" },
    ],
  },
];

describe("real-stack smoke selection", () => {
  it("only records API failures and drops query strings and hosts", () => {
    expect(apiFailureLabel("GET", 400, "/api/v1/incidents/1/metrics")).toBe(
      "GET /api/v1/incidents/1/metrics -> 400",
    );
    expect(apiFailureLabel("GET", 200, "/api/v1/incidents")).toBeNull();
    expect(apiFailureLabel("GET", 500, "/assets/app.js")).toBeNull();
  });

  it("selects positioned, unpositioned and cross-cluster incidents", () => {
    expect(findPositionedIncident(details)?.incident.id).toBe("inc-positioned");
    expect(findUnpositionedFinding(details)?.incident.id).toBe("inc-finding");
    expect(findClusterFinding(details, "CrashLoopBackOff")?.incident.id).toBe(
      "inc-crashloop",
    );
    expect(findTargetIncident(details, "tgt-second")?.incident.id).toBe(
      "inc-second",
    );
  });

  it("redacts internal addresses before evidence leaves the machine", () => {
    expect(
      sanitizeSensitiveText(
        'GET http://203.0.113.10:8080/api/v1/incidents failed for 203.0.113.10',
      ),
    ).toBe("GET <url> failed for <ip>");
  });
});
