import { setupWorker } from "msw/browser";

import { operations } from "@/api/generated/operations";
import { mockHandlers } from "@/api/mock/handlers";

export const worker = setupWorker(
  ...operations
    .filter((operation) => operation.mockHandler)
    .map((operation) => mockHandlers[operation.operationId]),
);
