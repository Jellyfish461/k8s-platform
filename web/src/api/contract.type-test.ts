import type { MockHandlerOperationId, OperationId } from "@/api/generated/operations";
import { api } from "@/api/endpoints";
import { mockHandlers } from "@/api/mock/handlers";

type Assert<T extends true> = T;

const endpointCoverage: Assert<
  OperationId extends keyof typeof api ? true : false
> = true;

const handlerCoverage: Assert<
  MockHandlerOperationId extends keyof typeof mockHandlers ? true : false
> = true;

const { getIncident: _omittedEndpoint, ...endpointsWithoutOneBinding } = api;
// @ts-expect-error the omitted operation no longer satisfies the contract
const missingEndpointFails: Record<OperationId, unknown> = {
  ...endpointsWithoutOneBinding,
};

const {
  getAuthBootstrap: _omittedHandler,
  ...handlersWithoutOneBinding
} = mockHandlers;
// @ts-expect-error the omitted non-real operation no longer has a mock handler
const missingHandlerFails: Record<MockHandlerOperationId, unknown> = {
  ...handlersWithoutOneBinding,
};

export {
  endpointCoverage,
  handlerCoverage,
  missingEndpointFails,
  missingHandlerFails,
};
