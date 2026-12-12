import {
  ArrowRightOutlined,
  LockOutlined,
  MailOutlined,
  UserOutlined,
} from "@ant-design/icons";
import { useQuery } from "@tanstack/react-query";
import { Alert, Button, Form, Input, Segmented, Spin } from "antd";
import { useEffect, useState } from "react";
import { Navigate, useLocation, useNavigate } from "react-router-dom";

import { ApiError } from "@/api/client";
import { operations } from "@/api/generated/operations";
import { api } from "@/api/endpoints";
import {
  useMockSettings,
} from "@/api/mock/MockProvider";
import type { RegisterRequest, Role } from "@/api/types";
import { useAuth } from "@/auth/AuthProvider";
import { mockEnabled } from "@/env";

import { AuthLayout } from "./AuthLayout";

interface LoginValues {
  email: string;
  password: string;
}

interface RegisterValues {
  display_name?: string;
  email: string;
  password: string;
  confirm: string;
}

type AuthMode = "login" | "register";

const demoAccounts: {
  email: string;
  role: Role;
  name: string;
  note: string;
}[] = [
  {
    email: "admin@kubesignal.local",
    role: "admin",
    name: "林舟",
    note: "全部入口 · 设置白名单",
  },
  {
    email: "approver@kubesignal.local",
    role: "approver",
    name: "陈默",
    note: "审批队列 · 高风险操作",
  },
  {
    email: "viewer@kubesignal.local",
    role: "viewer",
    name: "周岚",
    note: "只读 · 无审批与设置",
  },
];

const roleLabels: Record<Role, string> = {
  admin: "管理员",
  approver: "审批者",
  viewer: "只读",
};

function authErrorMessage(reason: unknown, fallback: string) {
  if (reason instanceof ApiError) {
    if (reason.status === 403 && reason.code === "registration_closed") {
      return "平台已关闭自助注册，请联系管理员创建账号。";
    }
    if (reason.status === 409 && reason.code === "email_taken") {
      return "该邮箱已注册，请直接登录。";
    }
    return reason.message;
  }
  return fallback;
}

export function LoginPage() {
  const { user, login, register } = useAuth();
  const { isMocked, setAllMocked, setMocked } = useMockSettings();
  const navigate = useNavigate();
  const location = useLocation();
  const [loginForm] = Form.useForm<LoginValues>();
  const [registerForm] = Form.useForm<RegisterValues>();
  const [mode, setMode] = useState<AuthMode>("login");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const mockAuth =
    mockEnabled &&
    isMocked("getAuthBootstrap") &&
    isMocked("login") &&
    isMocked("register");

  const bootstrapQuery = useQuery({
    queryKey: ["auth", "bootstrap"],
    queryFn: () => api.getAuthBootstrap(),
    enabled: !mockAuth,
    retry: 0,
    staleTime: 5_000,
  });
  const bootstrap = bootstrapQuery.data;
  const firstRun = !mockAuth && Boolean(bootstrap && !bootstrap.initialized);
  const registrationOpen = mockAuth || Boolean(bootstrap?.registration_open);

  useEffect(() => {
    if (mockAuth) {
      setMode("login");
      loginForm.setFieldsValue({
        email: "admin@kubesignal.local",
        password: "demo-pass",
      });
      return;
    }
    if (bootstrap?.initialized) {
      setMode((current) =>
        !bootstrap.registration_open && current === "register"
          ? "login"
          : current,
      );
    } else if (bootstrap) {
      setMode("register");
    }
  }, [bootstrap, loginForm, mockAuth]);

  if (user) return <Navigate to="/incidents" replace />;

  const from =
    (location.state as { from?: string } | null)?.from ?? "/incidents";

  const submitLogin = async (values: LoginValues) => {
    setSubmitting(true);
    setError(null);
    try {
      await login(values.email.trim(), values.password);
      navigate(from, { replace: true });
    } catch (reason) {
      setError(authErrorMessage(reason, "登录失败，请稍后重试。"));
    } finally {
      setSubmitting(false);
    }
  };

  const submitRegister = async (values: RegisterValues) => {
    setSubmitting(true);
    setError(null);
    const payload: RegisterRequest = {
      email: values.email.trim(),
      password: values.password,
    };
    if (values.display_name?.trim()) {
      payload.display_name = values.display_name.trim();
    }
    try {
      await register(payload);
      navigate("/guide?welcome=1", { replace: true });
    } catch (reason) {
      setError(authErrorMessage(reason, "注册失败，请稍后重试。"));
    } finally {
      setSubmitting(false);
    }
  };

  const fillDemo = (email: string) => {
    loginForm.setFieldsValue({ email, password: "demo-pass" });
    setError(null);
  };

  const switchToMock = () => {
    setAllMocked(true);
    setError(null);
  };

  const switchToReal = () => {
    for (const realOperation of operations.filter((item) => item.real)) {
      setMocked(realOperation.operationId, false);
    }
    setError(null);
  };

  const changeMode = (next: AuthMode) => {
    setMode(next);
    setError(null);
    registerForm.resetFields();
  };

  if (!mockAuth && bootstrapQuery.isLoading) {
    return (
      <AuthLayout>
        <div className="login-loading" aria-live="polite">
          <Spin size="small" />
          <span>正在读取平台初始化状态</span>
        </div>
      </AuthLayout>
    );
  }

  const title = firstRun
    ? "创建管理员账号"
    : mode === "login"
      ? "登录 KubeSignal"
      : "注册平台账号";

  return (
    <AuthLayout>
      <div className="login-card-head">
        <div>
          <div className="login-kicker">
            {firstRun ? "首次部署" : "工作台入口"}
          </div>
          <h2>{title}</h2>
        </div>
        <span className="status-pill" data-tone="ok">
          <span className="dot dot--live" />
          {mockAuth ? "MOCK 就绪" : firstRun ? "等待初始化" : "平台就绪"}
        </span>
      </div>

      {bootstrapQuery.isError && !mockAuth ? (
        <Alert
          type="warning"
          showIcon
          message="暂时无法读取平台初始化状态"
          description="如果平台刚启动，请稍后重试；已有账号可直接登录。"
          style={{ marginBottom: 16 }}
        />
      ) : null}

      {error ? (
        <Alert
          type="error"
          showIcon
          message={error}
          style={{ marginBottom: 16 }}
        />
      ) : null}

      {!firstRun && registrationOpen ? (
        <Segmented
          block
          value={mode}
          onChange={(value) => changeMode(value as AuthMode)}
          options={[
            { label: "登录", value: "login" },
            { label: "注册", value: "register" },
          ]}
          style={{ marginBottom: 20 }}
        />
      ) : null}

      {mode === "login" && !firstRun ? (
        <>
          <Form<LoginValues>
            key={mockAuth ? "mock-login" : "login"}
            form={loginForm}
            layout="vertical"
            initialValues={{
              email: mockAuth ? "admin@kubesignal.local" : "",
              password: mockAuth ? "demo-pass" : "",
            }}
            onFinish={submitLogin}
            requiredMark={false}
          >
            <Form.Item
              name="email"
              label="邮箱"
              rules={[
                { required: true, message: "请输入邮箱" },
                { type: "email", message: "邮箱格式不正确" },
              ]}
            >
              <Input
                size="large"
                prefix={<MailOutlined />}
                autoComplete="username"
                placeholder="you@example.com"
              />
            </Form.Item>
            <Form.Item
              name="password"
              label="密码"
              rules={[{ required: true, message: "请输入密码" }]}
            >
              <Input.Password
                size="large"
                prefix={<LockOutlined />}
                autoComplete="current-password"
                placeholder="输入登录密码"
              />
            </Form.Item>
            <Button
              type="primary"
              size="large"
              htmlType="submit"
              block
              loading={submitting}
              icon={<ArrowRightOutlined />}
              iconPosition="end"
            >
              进入工作台
            </Button>
          </Form>

          {registrationOpen ? (
            <p className="login-caption">
              还没有账号？
              <Button type="link" size="small" onClick={() => changeMode("register")}>
                注册平台账号
              </Button>
            </p>
          ) : (
            <p className="login-caption">
              账号由平台管理员创建。忘记密码请联系管理员重置。
            </p>
          )}

          {mockAuth ? (
            <>
              <div className="login-divider">
                <span>演示账号</span>
              </div>
              <div className="demo-accounts">
                {demoAccounts.map((account) => (
                  <button
                    key={account.email}
                    type="button"
                    className="demo-account"
                    onClick={() => fillDemo(account.email)}
                  >
                    <span className="demo-avatar">
                      {account.name.slice(0, 1)}
                    </span>
                    <span className="demo-account-copy">
                      <span>
                        {roleLabels[account.role]}
                        <em>{account.email}</em>
                      </span>
                      <small>{account.note}</small>
                    </span>
                    <ArrowRightOutlined />
                  </button>
                ))}
              </div>
              <p className="login-caption">
                统一演示密码 <code>demo-pass</code>；凭据仅存在于 mock 层。
                <Button type="link" size="small" onClick={switchToReal}>
                  关闭 Mock
                </Button>
              </p>
            </>
          ) : mockEnabled ? (
            <p className="login-caption">
              开发环境可使用 OpenAPI mock。
              <Button type="link" size="small" onClick={switchToMock}>
                使用 Mock 演示账号
              </Button>
            </p>
          ) : null}
        </>
      ) : (
        <>
          <Form<RegisterValues>
            form={registerForm}
            layout="vertical"
            onFinish={submitRegister}
            requiredMark={false}
          >
            <Form.Item
              name="display_name"
              label="显示名（可选）"
              rules={[{ max: 80, message: "显示名不能超过 80 个字符" }]}
            >
              <Input
                size="large"
                prefix={<UserOutlined />}
                autoComplete="name"
                placeholder="例如：值班同学"
              />
            </Form.Item>
            <Form.Item
              name="email"
              label="邮箱"
              rules={[
                { required: true, message: "请输入邮箱" },
                { type: "email", message: "邮箱格式不正确" },
              ]}
            >
              <Input
                size="large"
                prefix={<MailOutlined />}
                autoComplete="username"
                placeholder="you@example.com"
              />
            </Form.Item>
            <Form.Item
              name="password"
              label="密码"
              rules={[
                { required: true, message: "请输入密码" },
                { min: 10, message: "密码至少 10 位" },
                { max: 128, message: "密码不能超过 128 位" },
              ]}
            >
              <Input.Password
                size="large"
                prefix={<LockOutlined />}
                autoComplete="new-password"
                placeholder="至少 10 位"
              />
            </Form.Item>
            <Form.Item
              name="confirm"
              label="确认密码"
              dependencies={["password"]}
              rules={[
                { required: true, message: "请再次输入密码" },
                ({ getFieldValue }) => ({
                  validator(_, value) {
                    if (!value || getFieldValue("password") === value) {
                      return Promise.resolve();
                    }
                    return Promise.reject(new Error("两次输入的密码不一致"));
                  },
                }),
              ]}
            >
              <Input.Password
                size="large"
                prefix={<LockOutlined />}
                autoComplete="new-password"
                placeholder="再次输入密码"
              />
            </Form.Item>
            <Button
              type="primary"
              size="large"
              htmlType="submit"
              block
              loading={submitting}
              icon={<ArrowRightOutlined />}
              iconPosition="end"
            >
              {firstRun ? "创建管理员并进入" : "注册并进入"}
            </Button>
          </Form>

          <p className="login-caption">
            {firstRun
              ? "首位注册者将成为平台管理员；注册后可在“使用指南”查看下一步。"
              : "新账号默认为只读角色，管理员可在设置页调整角色。"}
            {!firstRun && bootstrap?.initialized ? (
              <Button type="link" size="small" onClick={() => changeMode("login")}>
                已有账号，去登录
              </Button>
            ) : null}
          </p>
        </>
      )}
    </AuthLayout>
  );
}
