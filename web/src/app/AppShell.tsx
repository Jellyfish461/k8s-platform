import {
  AlertOutlined,
  AuditOutlined,
  BookOutlined,
  ClusterOutlined,
  CompassOutlined,
  ExperimentOutlined,
  FileSearchOutlined,
  LogoutOutlined,
  MessageOutlined,
  SearchOutlined,
  SettingOutlined,
} from "@ant-design/icons";
import { useQuery } from "@tanstack/react-query";
import { Dropdown, Input, Tooltip } from "antd";
import { lazy, Suspense, useEffect, useState } from "react";
import {
  NavLink,
  Outlet,
  useLocation,
  useNavigate,
} from "react-router-dom";

import { api } from "@/api/endpoints";
import { useMockSettings } from "@/api/mock/MockProvider";
import { hasRole, useAuth } from "@/auth/AuthProvider";
import { environmentLabel, mockEnabled } from "@/env";
import { useChatUi } from "@/features/chat/ChatContext";
import type { Role } from "@/api/types";

const roleLabels: Record<Role, string> = {
  admin: "管理员",
  approver: "审批者",
  viewer: "只读",
};

const LazyMockControls = mockEnabled
  ? lazy(() =>
      import("@/components/MockControls").then((module) => ({
        default: module.MockControls,
      })),
    )
  : null;

interface NavEntry {
  path: string;
  label: string;
  icon: typeof AlertOutlined;
  roles?: Role[];
  badge?: "incidents" | "approvals";
}

const navigation: NavEntry[] = [
  { path: "/incidents", label: "故障", icon: AlertOutlined, badge: "incidents" },
  {
    path: "/approvals",
    label: "审批队列",
    icon: AuditOutlined,
    roles: ["admin", "approver"],
    badge: "approvals",
  },
  { path: "/inspections", label: "巡检报告", icon: FileSearchOutlined },
  { path: "/knowledge", label: "知识库", icon: BookOutlined },
  { path: "/targets", label: "目标管理", icon: ClusterOutlined },
  { path: "/guide", label: "使用指南", icon: CompassOutlined },
  {
    path: "/settings",
    label: "设置",
    icon: SettingOutlined,
    roles: ["admin"],
  },
];

const pageNames: Record<string, string> = {
  incidents: "故障",
  approvals: "审批队列",
  inspections: "巡检报告",
  knowledge: "知识库",
  targets: "目标管理",
  guide: "使用指南",
  settings: "设置",
};

function pageMeta(pathname: string): { title: string; sub: string } {
  const parts = pathname.split("/").filter(Boolean);
  const root = parts[0] ?? "incidents";
  const base = pageNames[root] ?? "工作台";
  if (parts.length > 1 && root === "incidents") {
    return { title: base, sub: `故障 ${parts[1]}` };
  }
  if (parts.length > 1 && root === "inspections") {
    return { title: base, sub: `报告 ${parts[1]}` };
  }
  return { title: base, sub: environmentLabel };
}

export function AppShell() {
  const { user, logout } = useAuth();
  const { context, openChat, setContext } = useChatUi();
  const { allMocked } = useMockSettings();
  const location = useLocation();
  const navigate = useNavigate();
  const [mockOpen, setMockOpen] = useState(false);
  const [query, setQuery] = useState("");
  const meta = pageMeta(location.pathname);
  const isDetailPage =
    location.pathname.split("/").filter(Boolean).length > 1;

  useEffect(() => {
    const parts = location.pathname.split("/").filter(Boolean);
    if (parts[0] === "incidents" && parts[1]) {
      setContext({
        type: "incident",
        id: parts[1],
        label: `当前针对故障 #${parts[1]}`,
      });
      return;
    }
    if (parts[0] === "targets") {
      setContext({ type: "target", label: "当前在目标管理页" });
      return;
    }
    if (parts[0] === "inspections" && parts[1]) {
      setContext({
        type: "inspection",
        id: parts[1],
        label: `当前针对巡检报告 #${parts[1]}`,
      });
      return;
    }
    if (parts[0] === "knowledge") {
      setContext({ type: "knowledge", label: "当前在知识库" });
      return;
    }
    setContext({ type: "none", label: "全局工作台" });
  }, [location.pathname, setContext]);

  const incidentsQuery = useQuery({
    queryKey: ["incidents", "nav-counts"],
    queryFn: () => api.listIncidents({ page: 1, page_size: 1 }),
    refetchInterval: 30_000,
  });

  const approvalsQuery = useQuery({
    queryKey: ["approvals", "nav-count"],
    queryFn: () => api.listApprovals({ page: 1, page_size: 1 }),
    enabled: hasRole(user, ["admin", "approver"]),
    refetchInterval: 20_000,
  });

  const healthQuery = useQuery({
    queryKey: ["health"],
    queryFn: () => api.healthz(),
    staleTime: Infinity,
    retry: false,
  });

  const incidentsCount = incidentsQuery.data?.counts
    ? (incidentsQuery.data.counts.open ?? 0) +
      (incidentsQuery.data.counts.diagnosed ?? 0)
    : 0;
  const approvalsCount = approvalsQuery.data?.total ?? 0;

  const badgeFor = (kind?: NavEntry["badge"]) => {
    if (kind === "incidents" && incidentsCount > 0) return incidentsCount;
    if (kind === "approvals" && approvalsCount > 0) return approvalsCount;
    return null;
  };

  const submitSearch = () => {
    const value = query.trim();
    navigate(value ? `/incidents?q=${encodeURIComponent(value)}` : "/incidents");
  };

  return (
    <div className="app-shell">
      <aside className="sidebar">
        <NavLink to="/incidents" className="brand">
          <span className="brand-mark" aria-hidden />
          <span className="brand-text">
            <span className="brand-name">KubeSignal</span>
            <span className="brand-sub">运维诊断与可控自治</span>
          </span>
        </NavLink>

        <div className="sidebar-section">工作区</div>
        <nav className="nav-list" aria-label="主导航">
          {navigation
            .filter((item) => !item.roles || hasRole(user, item.roles))
            .map((item) => {
              const Icon = item.icon;
              const badge = badgeFor(item.badge);
              return (
                <NavLink
                  key={item.path}
                  to={item.path}
                  className={({ isActive }) =>
                    `nav-item${isActive ? " active" : ""}`
                  }
                >
                  <Icon />
                  <span className="nav-label">{item.label}</span>
                  {badge ? <span className="nav-badge">{badge}</span> : null}
                </NavLink>
              );
            })}
        </nav>

        <div className="sidebar-foot">
          <div className="environment-chip">
            <span className="dot dot--live" />
            <span>{environmentLabel}</span>
          </div>
          {healthQuery.data ? (
            <div
              className="build-chip"
              title={`version ${healthQuery.data.version} · commit ${healthQuery.data.commit}`}
            >
              <span>{healthQuery.data.version}</span>
              <span className="mono-meta">
                {healthQuery.data.commit.slice(0, 7)}
              </span>
            </div>
          ) : null}
          <div className="user-chip">
            <span className="user-avatar">
              {user?.display_name.slice(0, 1) ?? "?"}
            </span>
            <span className="user-detail">
              <span className="user-name">{user?.display_name}</span>
              <span className="user-role">
                {user ? roleLabels[user.role] : ""}
              </span>
            </span>
            <Dropdown
              trigger={["click"]}
              menu={{
                items: [
                  {
                    key: "role",
                    label: `角色：${user ? roleLabels[user.role] : "—"}`,
                    disabled: true,
                  },
                  { type: "divider" },
                  {
                    key: "logout",
                    icon: <LogoutOutlined />,
                    label: "退出登录",
                    onClick: () => void logout(),
                  },
                ],
              }}
            >
              <button className="user-menu-button" aria-label="用户菜单">
                ···
              </button>
            </Dropdown>
          </div>
        </div>
      </aside>

      <div className="workspace">
        <header className="topbar">
          <div className="topbar-context">
            {isDetailPage ? (
              <>
                <span className="topbar-title">{meta.title}</span>
                <span className="topbar-slash">/</span>
              </>
            ) : null}
            <span className="topbar-sub">{meta.sub}</span>
          </div>
          <div className="topbar-spacer" />
          <Input
            className="global-search"
            allowClear
            prefix={<SearchOutlined />}
            placeholder="搜索故障或工作负载"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            onPressEnter={submitSearch}
          />
          {mockEnabled ? (
            <Tooltip title="Mock 与演示状态">
              <button
                className="topbar-button"
                onClick={() => setMockOpen(true)}
                type="button"
              >
                <ExperimentOutlined />
                <span>演示控制</span>
                {allMocked ? <span className="topbar-live-dot" /> : null}
              </button>
            </Tooltip>
          ) : null}
          <button
            className="topbar-button chat-trigger"
            onClick={() => openChat(context)}
            type="button"
          >
            <MessageOutlined />
            <span>问 Agent</span>
          </button>
        </header>

        <main className="main-content">
          <Outlet />
        </main>
      </div>

      {mockEnabled && LazyMockControls ? (
        <Suspense fallback={null}>
          <LazyMockControls open={mockOpen} onClose={() => setMockOpen(false)} />
        </Suspense>
      ) : null}
    </div>
  );
}
