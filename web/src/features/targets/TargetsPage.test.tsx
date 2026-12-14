import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { MockProvider } from "@/api/mock/MockProvider";
import { ChatUiProvider } from "@/features/chat/ChatContext";
import { TargetsPage } from "@/features/targets/TargetsPage";
import type { Target, TargetPage, TargetStatus } from "@/api/types";

const adminUser = {
  id: "user-admin",
  email: "admin@example.com",
  display_name: "管理员",
  role: "admin",
  created_at: "2026-12-01T00:00:00Z",
};

const middlewareTarget: Target = {
  id: "tgt-redis-test",
  name: "Redis 测试目标",
  kind: "middleware",
  type: "redis",
  address: "redis.middleware.svc",
  port: 6379,
  secret_ref: {
    namespace: "middleware",
    name: "middleware-credentials",
    keys: ["redis-password"],
    description: "运行时现取",
  },
  status: "connected",
  last_checked_at: "2026-12-09T10:00:00Z",
  last_error: "",
  labels: {},
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-09T10:00:00Z",
};

const targetPage: TargetPage = {
  items: [middlewareTarget],
  total: 1,
  page: 1,
  page_size: 20,
};

const targetStatus: TargetStatus = {
  target_id: middlewareTarget.id,
  status: "connected",
  checked_at: "2026-12-09T10:00:00Z",
  latency_ms: 12,
  summary: "Redis 连接正常",
  checks: [
    {
      key: "connected_clients",
      label: "连接数",
      status: "ok",
      value: 4,
      unit: "个",
    },
  ],
  details: { maxmemory_policy: "noeviction" },
};

vi.mock("@/auth/AuthProvider", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/auth/AuthProvider")>();
  return {
    ...actual,
    useAuth: () => ({ user: adminUser, loading: false }),
  };
});

vi.mock("@/api/endpoints", () => ({
  api: {
    listTargets: vi.fn(() => Promise.resolve(targetPage)),
    getTargetStatus: vi.fn(() => Promise.resolve(targetStatus)),
    listSituationalCards: vi.fn(() => Promise.resolve({ items: [] })),
    testTargetConnection: vi.fn(),
    createTarget: vi.fn(),
    updateTarget: vi.fn(),
    deleteTarget: vi.fn(),
  },
}));

function renderPage() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MockProvider>
        <ChatUiProvider>
          <TargetsPage />
        </ChatUiProvider>
      </MockProvider>
    </QueryClientProvider>,
  );
}

describe("TargetsPage", () => {
  beforeEach(() => {
    window.localStorage.clear();
    vi.clearAllMocks();
  });

  it("shows middleware secret references and live status without credentials", async () => {
    renderPage();

    expect(await screen.findByText("Redis 测试目标")).toBeInTheDocument();
    fireEvent.click(screen.getByText("Redis 测试目标"));

    expect(
      await screen.findByText("middleware/middleware-credentials"),
    ).toBeInTheDocument();
    expect(await screen.findByText("Redis 连接正常")).toBeInTheDocument();
    expect(document.body.textContent).toContain("redis-password");
  });
});
