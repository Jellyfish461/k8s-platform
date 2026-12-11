import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/api/endpoints";
import { LoginPage } from "@/app/LoginPage";

vi.mock("@/auth/AuthProvider", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/auth/AuthProvider")>();
  return {
    ...actual,
    useAuth: () => ({
      user: null,
      loading: false,
      login: vi.fn(),
      register: vi.fn(),
      logout: vi.fn(),
      refresh: vi.fn(),
    }),
  };
});

vi.mock("@/api/mock/MockProvider", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@/api/mock/MockProvider")>();
  return {
    ...actual,
    useMockSettings: () => ({
      isMocked: () => false,
      setAllMocked: vi.fn(),
      setMocked: vi.fn(),
      allMocked: false,
      noneMocked: true,
      disabled: [],
      state: "normal",
      setState: vi.fn(),
      operations: [],
    }),
  };
});

vi.mock("@/api/endpoints", () => ({
  api: {
    getAuthBootstrap: vi.fn(),
  },
}));

function renderLogin() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <LoginPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("LoginPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts with first-administrator registration on an empty platform", async () => {
    vi.mocked(api.getAuthBootstrap).mockResolvedValue({
      initialized: false,
      registration_open: true,
      first_registration_admin: true,
      registration_default_role: "admin",
    });

    renderLogin();

    expect(await screen.findByText("创建管理员账号")).toBeInTheDocument();
    expect(
      screen.getByText(/首位注册者将成为平台管理员/),
    ).toBeInTheDocument();
    expect(screen.getByText("创建管理员并进入")).toBeInTheDocument();
  });

  it("shows login only when registration is closed", async () => {
    vi.mocked(api.getAuthBootstrap).mockResolvedValue({
      initialized: true,
      registration_open: false,
      first_registration_admin: false,
      registration_default_role: "viewer",
    });

    renderLogin();

    expect(await screen.findByText("登录 KubeSignal")).toBeInTheDocument();
    expect(screen.queryByText("注册平台账号")).not.toBeInTheDocument();
    expect(
      screen.getByText(/账号由平台管理员创建/),
    ).toBeInTheDocument();
  });

  it("offers registration when the administrator enables it", async () => {
    vi.mocked(api.getAuthBootstrap).mockResolvedValue({
      initialized: true,
      registration_open: true,
      first_registration_admin: false,
      registration_default_role: "viewer",
    });

    renderLogin();

    expect(await screen.findByText("登录 KubeSignal")).toBeInTheDocument();
    expect(screen.getByText("注册")).toBeInTheDocument();
  });
});
