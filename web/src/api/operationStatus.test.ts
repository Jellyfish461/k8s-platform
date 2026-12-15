import { describe, expect, it } from "vitest";

import { operationTools } from "@/api/generated/operations";
import { writeOperationOutcome } from "@/api/operationStatus";

describe("writeOperationOutcome", () => {
  it("derives outcomes for every generated write tool", () => {
    for (const tool of operationTools) {
      expect(writeOperationOutcome(tool, "succeeded")).toBe("converged");
      expect(writeOperationOutcome(tool, "failed")).toBe("stuck");
      expect(writeOperationOutcome(tool, "pending_approval")).toBeNull();
    }
  });

  it("ignores read-only tools", () => {
    expect(writeOperationOutcome("list_incidents", "succeeded")).toBeNull();
    expect(writeOperationOutcome("list_incidents", "failed")).toBeNull();
  });
});
