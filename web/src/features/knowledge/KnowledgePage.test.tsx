import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { KnowledgePage } from "@/features/knowledge/KnowledgePage";
import { ChatUiProvider } from "@/features/chat/ChatContext";
import type { KnowledgeEntryPage } from "@/api/types";

const adminUser = {
  id: "user-admin",
  email: "admin@example.invalid",
  display_name: "管理员",
  role: "admin",
  created_at: "2026-12-01T00:00:00Z",
};

const entry = {
  id: "SOP-CrashLoop",
  type: "sop",
  title: "Pod CrashLoopBackOff 排查 SOP",
  summary: "查看退出码与最近变更",
  body: "# SOP\n查看退出码。",
  tags: ["Pod"],
  status: "published",
  embedding_status: "ready",
  referenced_by_rule_ids: ["app-crashloop"],
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-02T00:00:00Z",
} satisfies KnowledgeEntryPage["items"][number];

const page: KnowledgeEntryPage = {
  items: [entry],
  total: 1,
  page: 1,
  page_size: 20,
  warning: "语义检索暂不可用，已降级为仅关键词检索",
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
    listTargets: vi.fn(() =>
      Promise.resolve({ items: [], total: 0, page: 1, page_size: 100 }),
    ),
    listKnowledgeEntries: vi.fn(() => Promise.resolve({ ...page, warning: undefined })),
    searchKnowledge: vi.fn(() => Promise.resolve(page)),
    createKnowledgeEntry: vi.fn(),
    updateKnowledgeEntry: vi.fn(),
    deleteKnowledgeEntry: vi.fn(),
  },
}));

function renderPage() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <ChatUiProvider>
          <KnowledgePage />
        </ChatUiProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("KnowledgePage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("renders real entries and an explicit embedding degradation warning", async () => {
    renderPage();

    expect(await screen.findByText("Pod CrashLoopBackOff 排查 SOP")).toBeInTheDocument();
    expect(
      await screen.findByText("语义检索暂不可用，已降级为仅关键词检索"),
    ).toBeInTheDocument();
    expect(screen.getByText("app-crashloop")).toBeInTheDocument();
  });
});
