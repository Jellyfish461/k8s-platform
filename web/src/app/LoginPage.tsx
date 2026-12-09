import {
  ArrowRightOutlined,
  LockOutlined,
  MailOutlined,
  SafetyCertificateOutlined,
} from "@ant-design/icons";
import { Alert, Button, Form, Input } from "antd";
import { useEffect, useState } from "react";
import { Navigate, useLocation, useNavigate } from "react-router-dom";

import { ApiError } from "@/api/client";
import {
  REAL_SLICE_OPERATIONS,
  useMockSettings,
} from "@/api/mock/MockProvider";
import { useAuth } from "@/auth/AuthProvider";
import type { Role } from "@/api/types";

interface LoginValues {
  email: string;
  password: string;
}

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

export function LoginPage() {
  const { user, login } = useAuth();
  const { isMocked, setAllMocked, setMocked } = useMockSettings();
  const navigate = useNavigate();
  const location = useLocation();
  const [form] = Form.useForm<LoginValues>();
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const mockAuth = isMocked("login");

  useEffect(() => {
    form.setFieldsValue(
      mockAuth
        ? { email: "admin@kubesignal.local", password: "demo-pass" }
        : { email: "", password: "" },
    );
    setError(null);
  }, [form, mockAuth]);

  if (user) return <Navigate to="/incidents" replace />;

  const from =
    (location.state as { from?: string } | null)?.from ?? "/incidents";

  const submit = async (values: LoginValues) => {
    setSubmitting(true);
    setError(null);
    try {
      await login(values.email, values.password);
      navigate(from, { replace: true });
    } catch (reason) {
      setError(
        reason instanceof ApiError
          ? reason.message
          : "登录失败，请稍后重试。",
      );
    } finally {
      setSubmitting(false);
    }
  };

  const fill = (email: string) => {
    form.setFieldsValue({ email, password: "demo-pass" });
    setError(null);
  };

  const switchToMock = () => {
    setAllMocked(true);
  };

  const switchToReal = () => {
    for (const operation of REAL_SLICE_OPERATIONS) {
      setMocked(operation, false);
    }
  };

  return (
    <div className="login-page">
      <section className="login-hero">
        <div className="login-brand">
          <span className="brand-mark brand-mark--login" aria-hidden />
          <span>
            <span className="login-brand-name">KubeSignal</span>
            <span className="login-brand-sub">云原生运维智能诊断与自治平台</span>
          </span>
        </div>

        <div className="login-statement">
          <div className="login-kicker">SIGNAL → INCIDENT → ACTION</div>
          <h1>
            从一条告警，
            <br />
            到一次可审计的处置。
          </h1>
          <p>
            收敛告警与事件，规则诊断与 Agent 诊断并列呈现。所有写入经护栏与审批，
            Agent 只负责提出建议，人负责最后一步。
          </p>
        </div>

        <div className="login-rail" aria-hidden>
          <div className="login-rail-line" />
          {[
            ["01", "信号收敛", "Alertmanager · Event · Finding"],
            ["02", "双层诊断", "规则引擎 + 只读 Agent 工具"],
            ["03", "审批执行", "护栏硬约束 · 全程留痕"],
          ].map(([index, title, copy]) => (
            <div className="login-rail-item" key={index}>
              <span className="login-rail-index">{index}</span>
              <span>
                <strong>{title}</strong>
                <em>{copy}</em>
              </span>
            </div>
          ))}
        </div>

        <div className="login-footnote">
          <SafetyCertificateOutlined />
          <span>受保护命名空间 kube-system / monitoring 的写入由工具层硬拒绝</span>
        </div>
      </section>

      <section className="login-panel">
        <div className="login-card">
          <div className="login-card-head">
            <div>
              <div className="login-kicker">工作台入口</div>
              <h2>登录 KubeSignal</h2>
            </div>
            <span className="status-pill" data-tone="ok">
              <span className="dot dot--live" />
              {mockAuth ? "MOCK 就绪" : "真实后端"}
            </span>
          </div>

          {error ? (
            <Alert
              type="error"
              showIcon
              message={error}
              style={{ marginBottom: 16 }}
            />
          ) : null}

          <Form<LoginValues>
            key={mockAuth ? "mock" : "real"}
            form={form}
            layout="vertical"
            initialValues={{
              email: mockAuth ? "admin@kubesignal.local" : "",
              password: mockAuth ? "demo-pass" : "",
            }}
            onFinish={submit}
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
                placeholder={
                  mockAuth ? "admin@kubesignal.local" : "PLATFORM_ADMIN_EMAIL"
                }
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
                placeholder={mockAuth ? "demo-pass" : "PLATFORM_ADMIN_PASSWORD"}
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
                    onClick={() => fill(account.email)}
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
                  连接真实后端
                </Button>
              </p>
            </>
          ) : (
            <p className="login-caption">
              账号来自本机 <code>deploy/.env</code> 的{" "}
              <code>PLATFORM_ADMIN_EMAIL</code> /{" "}
              <code>PLATFORM_ADMIN_PASSWORD</code>。
              <Button type="link" size="small" onClick={switchToMock}>
                使用 Mock 演示账号
              </Button>
            </p>
          )}
        </div>
      </section>
    </div>
  );
}
