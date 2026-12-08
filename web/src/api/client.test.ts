import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiError, request } from "@/api/client";

describe("API client", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("unwraps the OpenAPI nested error envelope", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            error: {
              code: "invalid_credentials",
              message: "邮箱或密码不正确。",
              request_id: "req-1",
            },
          }),
          {
            status: 401,
            headers: { "Content-Type": "application/json" },
          },
        ),
      ),
    );

    await expect(request("/auth/login", { method: "POST" })).rejects.toMatchObject(
      {
        status: 401,
        code: "invalid_credentials",
        message: "邮箱或密码不正确。",
      } satisfies Partial<ApiError>,
    );
  });

  it("turns transport failures into a network ApiError", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("offline")));

    await expect(request("/incidents")).rejects.toMatchObject({
      status: 0,
      code: "network_error",
      message: "offline",
    } satisfies Partial<ApiError>);
  });
});
