import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { describe, expect, it, vi } from "vitest";

import { GuidePage } from "@/features/guide/GuidePage";

vi.mock("@/auth/AuthProvider", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/auth/AuthProvider")>();
  return {
    ...actual,
    useAuth: () => ({
      user: {
        id: "user-admin",
        email: "admin@example.invalid",
        display_name: "管理员",
        role: "admin",
        created_at: "2026-12-01T00:00:00Z",
      },
      loading: false,
    }),
  };
});

function renderGuide(path = "/guide") {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <GuidePage />
    </MemoryRouter>,
  );
}

describe("GuidePage", () => {
  it("renders the five-step onboarding path and guardrails", () => {
    renderGuide();

    expect(screen.getByText("从第一条信号开始")).toBeInTheDocument();
    expect(screen.getByText("确认目标与连接")).toBeInTheDocument();
    expect(screen.getByText("审批与可控自治")).toBeInTheDocument();
    expect(screen.getByText("安全边界")).toBeInTheDocument();
    expect(screen.getByText("当前角色：管理员")).toBeInTheDocument();
  });

  it("acknowledges first-login setup", () => {
    renderGuide("/guide?welcome=1");

    expect(screen.getByText("账号已创建，平台初始化完成")).toBeInTheDocument();
  });
});
