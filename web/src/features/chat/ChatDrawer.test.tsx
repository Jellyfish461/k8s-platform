import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useEffect } from "react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { ConversationPage, TargetPage } from "@/api/types";
import {
  ChatUiProvider,
  useChatUi,
  type ChatPageContext,
} from "@/features/chat/ChatContext";
import { ChatDrawer } from "@/features/chat/ChatDrawer";

const startRun = vi.fn();

const adminUser = {
  id: "user-admin",
  email: "admin@example.com",
  display_name: "管理员",
  role: "admin",
  created_at: "2026-12-01T00:00:00Z",
};

const targetPage: TargetPage = {
  items: [
    {
      id: "tgt-a",
      name: "Cluster A",
      kind: "cluster",
      status: "connected",
      labels: {},
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
    },
    {
      id: "tgt-b",
      name: "Cluster B",
      kind: "cluster",
      status: "connected",
      labels: {},
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
    },
  ],
  total: 2,
  page: 1,
  page_size: 100,
};

const conversationPage: ConversationPage = {
  items: [
    {
      id: "conv-diagnose",
      title: "故障诊断会话",
      user_id: "user-admin",
      mode: "diagnose",
      scope: { target_id: "tgt-a", namespace: "business" },
      status: "active",
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:05:00Z",
      last_message_at: "2026-12-01T00:05:00Z",
      message_count: 4,
    },
    {
      id: "conv-1",
      title: "已有会话",
      user_id: "user-admin",
      mode: "chat",
      scope: { target_id: "tgt-a", namespace: "business" },
      status: "active",
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:01:00Z",
      last_message_at: "2026-12-01T00:01:00Z",
      message_count: 1,
    },
  ],
  total: 2,
  page: 1,
  page_size: 30,
};

vi.mock("antd", () => {
  const Button = ({
    children,
    onClick,
    disabled,
  }: {
    children?: React.ReactNode;
    onClick?: () => void;
    disabled?: boolean;
  }) => (
    <button type="button" onClick={onClick} disabled={disabled}>
      {children}
    </button>
  );
  const Drawer = ({
    open,
    children,
  }: {
    open?: boolean;
    children?: React.ReactNode;
  }) => (open ? <div>{children}</div> : null);
  const Input = ({
    value,
    onChange,
    placeholder,
    disabled,
  }: {
    value?: string;
    onChange?: (event: { target: { value: string } }) => void;
    placeholder?: string;
    disabled?: boolean;
  }) => (
    <input
      value={value}
      placeholder={placeholder}
      disabled={disabled}
      onChange={(event) => onChange?.({ target: { value: event.target.value } })}
    />
  );
  const Select = ({
    value,
    onChange,
    options = [],
    placeholder,
    disabled,
  }: {
    value?: string;
    onChange?: (value?: string) => void;
    options?: Array<{ value: string; label: string }>;
    placeholder?: string;
    disabled?: boolean;
  }) => (
    <select
      aria-label="scope-target"
      value={value ?? ""}
      disabled={disabled}
      onChange={(event) => onChange?.(event.target.value || undefined)}
    >
      <option value="">{placeholder ?? ""}</option>
      {options.map((option) => (
        <option key={option.value} value={option.value}>
          {option.label}
        </option>
      ))}
    </select>
  );
  return {
    Button,
    Drawer,
    Input,
    Select,
    Spin: () => <span>loading</span>,
    Tooltip: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
    message: { error: vi.fn() },
  };
});

vi.mock("@ant-design/x", () => ({
  Sender: ({
    value,
    onChange,
    placeholder,
  }: {
    value?: string;
    onChange?: (value: string) => void;
    placeholder?: string;
  }) => (
    <textarea
      value={value}
      placeholder={placeholder}
      onChange={(event) => onChange?.(event.target.value)}
    />
  ),
}));

vi.mock("@/auth/AuthProvider", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/auth/AuthProvider")>();
  return {
    ...actual,
    useAuth: () => ({ user: adminUser, loading: false }),
  };
});

vi.mock("@/api/endpoints", () => ({
  api: {
    listConversations: vi.fn(() => Promise.resolve(conversationPage)),
    listConversationMessages: vi.fn(() =>
      Promise.resolve({ items: [], total: 0, page: 1, page_size: 100 }),
    ),
    listTargets: vi.fn(() => Promise.resolve(targetPage)),
    startAgentRun: (...args: unknown[]) => startRun(...args),
  },
}));

vi.mock("@/api/mock/MockProvider", () => ({
  useMockSettings: () => ({ isMocked: () => false }),
}));

vi.mock("@/api/runStream", () => ({
  subscribeRunEvents: () => vi.fn(),
}));

function OpenChat({ context }: { context: ChatPageContext }) {
  const { openChat } = useChatUi();
  useEffect(() => {
    openChat(context);
  }, [context, openChat]);
  return <ChatDrawer />;
}

function renderDrawer(context: ChatPageContext, path: string) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <MemoryRouter initialEntries={[path]}>
      <QueryClientProvider client={queryClient}>
        <ChatUiProvider>
          <OpenChat context={context} />
        </ChatUiProvider>
      </QueryClientProvider>
    </MemoryRouter>,
  );
}

describe("ChatDrawer scope switching", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    startRun.mockResolvedValue({
      id: "run-1",
      conversation_id: "conv-1",
      mode: "chat",
      status: "queued",
      prompt: "比较两个集群",
      created_at: "2026-12-01T00:02:00Z",
      tool_call_count: 0,
    });
  });

  it("drops the old incident when switching target and namespace", async () => {
    renderDrawer(
      { type: "incident", id: "inc-1", label: "故障 A" },
      "/incidents/inc-1",
    );

    const scopeSelect = await screen.findByLabelText("scope-target");
    await waitFor(() => expect(scopeSelect).toHaveValue("tgt-a"));
    fireEvent.change(scopeSelect, { target: { value: "tgt-b" } });
    fireEvent.change(screen.getByPlaceholderText("namespace（可选）"), {
      target: { value: "middleware" },
    });
    fireEvent.change(screen.getByPlaceholderText(/针对 inc-1 提问/), {
      target: { value: "比较两个集群" },
    });
    fireEvent.click(screen.getByRole("button", { name: /发送/ }));

    await waitFor(() => expect(startRun).toHaveBeenCalledTimes(1));
    expect(startRun).toHaveBeenCalledWith(
      expect.objectContaining({
        conversation_id: "conv-1",
        scope: { target_id: "tgt-b", namespace: "middleware" },
        incident_id: undefined,
        page_context: expect.objectContaining({
          target_id: "tgt-b",
          incident_id: undefined,
        }),
      }),
    );
  });

  it("only lists and reuses chat conversations", async () => {
    renderDrawer({ type: "none", label: "全局工作台" }, "/incidents");

    expect(await screen.findByText("已有会话")).toBeInTheDocument();
    expect(screen.queryByText("故障诊断会话")).not.toBeInTheDocument();
    fireEvent.change(screen.getByPlaceholderText(/问 Agent/), {
      target: { value: "继续聊天" },
    });
    fireEvent.click(screen.getByRole("button", { name: /发送/ }));

    await waitFor(() => expect(startRun).toHaveBeenCalledTimes(1));
    expect(startRun).toHaveBeenCalledWith(
      expect.objectContaining({
        conversation_id: "conv-1",
        mode: "chat",
      }),
    );
  });

  it("does not resend a saved conversation scope over page context", async () => {
    renderDrawer(
      { type: "target", id: "tgt-b", label: "Cluster B" },
      "/targets/tgt-b",
    );

    const scopeSelect = await screen.findByLabelText("scope-target");
    await waitFor(() => expect(scopeSelect).toHaveValue("tgt-b"));
    fireEvent.change(screen.getByPlaceholderText(/针对 |问 Agent/), {
      target: { value: "这个目标正常吗" },
    });
    fireEvent.click(screen.getByRole("button", { name: /发送/ }));

    await waitFor(() => expect(startRun).toHaveBeenCalledTimes(1));
    expect(startRun).toHaveBeenCalledWith(
      expect.objectContaining({
        scope: undefined,
        page_context: expect.objectContaining({ target_id: "tgt-b" }),
      }),
    );
  });
});
