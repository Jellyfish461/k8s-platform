import type { ErrorResponse } from "@/api/types";

export const TOKEN_KEY = "kubesignal.token";
export const API_BASE = "/api/v1";

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly operationId?: string;

  constructor(status: number, payload?: ErrorResponse, operationId?: string) {
    super(payload?.error.message || `请求失败 (${status})`);
    this.name = "ApiError";
    this.status = status;
    this.code = payload?.error.code || "request_failed";
    this.operationId = operationId;
  }
}

export function getToken(): string | null {
  return window.localStorage.getItem(TOKEN_KEY);
}

export function setToken(token: string): void {
  window.localStorage.setItem(TOKEN_KEY, token);
}

export function clearToken(): void {
  window.localStorage.removeItem(TOKEN_KEY);
}

async function requestURL<T>(
  url: string,
  init: RequestInit = {},
  operationId?: string,
): Promise<T> {
  const token = getToken();
  const headers = new Headers(init.headers);
  if (init.body && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }
  if (token) headers.set("Authorization", `Bearer ${token}`);

  let response: Response;
  try {
    response = await fetch(url, { ...init, headers });
  } catch (error) {
    throw new ApiError(
      0,
      {
        error: {
          code: "network_error",
          message: error instanceof Error ? error.message : "网络连接失败",
        },
      },
      operationId,
    );
  }

  if (!response.ok) {
    let payload: ErrorResponse | undefined;
    try {
      payload = (await response.json()) as ErrorResponse;
    } catch {
      payload = undefined;
    }
    throw new ApiError(response.status, payload, operationId);
  }

  if (response.status === 204) return undefined as T;
  return (await response.json()) as T;
}

export function request<T>(
  path: string,
  init: RequestInit = {},
  operationId?: string,
): Promise<T> {
  return requestURL<T>(`${API_BASE}${path}`, init, operationId);
}

export function requestAbsolute<T>(
  path: string,
  init: RequestInit = {},
  operationId?: string,
): Promise<T> {
  return requestURL<T>(path, init, operationId);
}
