import { afterEach, describe, expect, it, vi } from "vitest";

import { api } from "@/api/endpoints";

describe("knowledge endpoints", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    window.localStorage.clear();
  });

  it("uses POST for hybrid knowledge search", async () => {
    const fetcher = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) =>
      new Response(JSON.stringify({ items: [], total: 0, page: 1, page_size: 20 }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    vi.stubGlobal("fetch", fetcher);

    await api.searchKnowledge({ q: "退出码", type: "sop", page_size: 20 });

    expect(fetcher).toHaveBeenCalledTimes(1);
    const [input, init] = fetcher.mock.calls[0];
    expect(input).toBe("/api/v1/knowledge/search");
    expect(init?.method).toBe("POST");
    expect(JSON.parse(String(init?.body))).toEqual({
      q: "退出码",
      type: "sop",
      page_size: 20,
    });
  });
});

describe("health endpoint", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("requests /healthz without the API prefix", async () => {
    const fetcher = vi.fn(async (_input: RequestInfo | URL) =>
      new Response(
        JSON.stringify({ status: "ok", service: "platform", version: "v1", commit: "abc1234" }),
        {
          status: 200,
          headers: { "Content-Type": "application/json" },
        },
      ),
    );
    vi.stubGlobal("fetch", fetcher);

    await api.healthz();

    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(fetcher.mock.calls[0][0]).toBe("/healthz");
  });
});

describe("run event streaming", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("sends Last-Event-ID when resuming a run stream", async () => {
    const fetcher = vi.fn(
      async (_input: RequestInfo | URL, _init?: RequestInit) =>
        new Response(null, { status: 200 }),
    );
    vi.stubGlobal("fetch", fetcher);

    await api.streamAgentRunEvents("run-real", undefined, "7");

    expect(fetcher).toHaveBeenCalledTimes(1);
    const [input, init] = fetcher.mock.calls[0];
    expect(input).toBe("/api/v1/runs/run-real/events");
    expect(init?.headers).toMatchObject({ "Last-Event-ID": "7" });
  });
});
