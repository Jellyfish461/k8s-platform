import { operationTools } from "./generated/operations";

const writeOperationTools = new Set<string>(operationTools);

export type WriteOperationOutcome = "converged" | "stuck" | null;

export function writeOperationOutcome(
  tool: string,
  status: string,
): WriteOperationOutcome {
  if (!writeOperationTools.has(tool)) return null;
  if (status === "succeeded") return "converged";
  if (status === "failed") return "stuck";
  return null;
}
