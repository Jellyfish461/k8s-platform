import {
  CheckCircleOutlined,
  DeleteOutlined,
  EditOutlined,
  InfoCircleOutlined,
  KeyOutlined,
  MailOutlined,
  LockOutlined,
  PlusOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SaveOutlined,
  SettingOutlined,
  UndoOutlined,
  UserOutlined,
  WarningOutlined,
} from "@ant-design/icons";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Alert,
  Button,
  Form,
  Input,
  Modal,
  Popconfirm,
  Select,
  Switch,
  Table,
  message,
} from "antd";
import { useEffect, useMemo, useState } from "react";

import { ApiError } from "@/api/client";
import { operationTools, protectedNamespaces } from "@/api/generated/operations";
import { api } from "@/api/endpoints";
import type { Role, Setting, User } from "@/api/types";
import type { CreateUserRequest, ResetPasswordRequest } from "@/api/types";
import {
  EmptyState,
  ErrorState,
  HelpHint,
  LoadingState,
  PageHead,
  StatusPill,
  exactTime,
  relativeTime,
} from "@/components/Primitives";
import { hasRole, useAuth } from "@/auth/AuthProvider";
import { ChangePolicyCard } from "./ChangePolicyCard";
import { NotificationSettingsCard } from "./NotificationSettingsCard";

type WhitelistEntry = Setting["whitelist"][number];

interface WhitelistDraft {
  tool: string;
  param_pattern?: string;
  description?: string;
  enabled: boolean;
}

interface MemberDraft extends Omit<CreateUserRequest, "display_name"> {
  display_name?: string;
  confirm: string;
}

interface PasswordDraft {
  password: string;
  confirm: string;
}

function snapshot(enabled: boolean, whitelist: WhitelistEntry[]): string {
  return JSON.stringify({
    enabled,
    whitelist: whitelist.map((entry) => ({
      tool: entry.tool,
      param_pattern: entry.param_pattern ?? "",
      description: entry.description ?? "",
      enabled: entry.enabled,
    })),
  });
}

const commonTools = operationTools.filter((tool) => tool !== "exec_in_pod");

export function SettingsPage() {
  const { user } = useAuth();
  const queryClient = useQueryClient();
  const [form] = Form.useForm<WhitelistDraft>();
  const [memberForm] = Form.useForm<MemberDraft>();
  const [passwordForm] = Form.useForm<PasswordDraft>();
  const [enabled, setEnabled] = useState(false);
  const [whitelist, setWhitelist] = useState<WhitelistEntry[]>([]);
  const [baseline, setBaseline] = useState("");
  const [editorOpen, setEditorOpen] = useState(false);
  const [editing, setEditing] = useState<WhitelistEntry | null>(null);
  const [editorError, setEditorError] = useState<string | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [memberModalOpen, setMemberModalOpen] = useState(false);
  const [passwordTarget, setPasswordTarget] = useState<User | null>(null);

  const settingQuery = useQuery({
    queryKey: ["settings", "auto-execution"],
    queryFn: () => api.getAutoExecutionSetting(),
  });

  const usersQuery = useQuery({
    queryKey: ["users", "settings"],
    queryFn: () => api.listUsers({ page: 1, page_size: 100 }),
  });

  const roleMutation = useMutation({
    mutationFn: ({ id, role }: { id: string; role: Role }) =>
      api.updateUserRole(id, role),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["users"] });
      message.success("成员角色已更新");
    },
    onError: (error) => {
      message.error(
        error instanceof ApiError ? error.message : "角色更新失败，请稍后重试。",
      );
    },
  });

  const createMemberMutation = useMutation({
    mutationFn: (values: MemberDraft) => {
      const payload: CreateUserRequest = {
        email: values.email.trim(),
        display_name: values.display_name?.trim() || values.email.split("@")[0],
        password: values.password,
        role: values.role,
      };
      return api.createUser(payload);
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["users"] });
      message.success("成员已创建");
      setMemberModalOpen(false);
      memberForm.resetFields();
    },
    onError: (error) => {
      message.error(
        error instanceof ApiError ? error.message : "成员创建失败，请稍后重试。",
      );
    },
  });

  const resetPasswordMutation = useMutation({
    mutationFn: ({ id, body }: { id: string; body: ResetPasswordRequest }) =>
      api.resetUserPassword(id, body),
    onSuccess: () => {
      message.success("口令已重置");
      setPasswordTarget(null);
      passwordForm.resetFields();
    },
    onError: (error) => {
      message.error(
        error instanceof ApiError ? error.message : "口令重置失败，请稍后重试。",
      );
    },
  });

  useEffect(() => {
    const setting = settingQuery.data;
    if (!setting) return;
    const nextWhitelist = setting.whitelist.map((entry) => ({ ...entry }));
    setEnabled(setting.auto_execution_enabled);
    setWhitelist(nextWhitelist);
    setBaseline(snapshot(setting.auto_execution_enabled, nextWhitelist));
    setSaveError(null);
  }, [settingQuery.data]);

  const dirty = useMemo(
    () => snapshot(enabled, whitelist) !== baseline,
    [enabled, whitelist, baseline],
  );

  const saveMutation = useMutation({
    mutationFn: () =>
      api.updateAutoExecutionSetting({
        auto_execution_enabled: enabled,
        whitelist,
      }),
    onSuccess: (setting) => {
      queryClient.setQueryData(["settings", "auto-execution"], setting);
      void queryClient.invalidateQueries({ queryKey: ["settings"] });
      message.success("自动执行设置已保存");
      setSaveError(null);
    },
    onError: (error) => {
      setSaveError(
        error instanceof ApiError
          ? error.message
          : "设置保存失败，请稍后重试。",
      );
    },
  });

  const openCreate = () => {
    setEditing(null);
    setEditorError(null);
    form.resetFields();
    form.setFieldsValue({
      tool: "restart_workload",
      enabled: true,
    });
    setEditorOpen(true);
  };

  const openEdit = (entry: WhitelistEntry) => {
    setEditing(entry);
    setEditorError(null);
    form.resetFields();
    form.setFieldsValue({
      tool: entry.tool,
      param_pattern: entry.param_pattern,
      description: entry.description,
      enabled: entry.enabled,
    });
    setEditorOpen(true);
  };

  const submitWhitelist = (values: WhitelistDraft) => {
    const tool = values.tool.trim();
    if (!tool) {
      setEditorError("请填写工具名。");
      return;
    }
    if (editing) {
      setWhitelist((current) =>
        current.map((entry) =>
          entry.id === editing.id
            ? {
                ...entry,
                tool,
                param_pattern: values.param_pattern?.trim() || undefined,
                description: values.description?.trim() || undefined,
                enabled: Boolean(values.enabled),
              }
            : entry,
        ),
      );
    } else {
      setWhitelist((current) => [
        ...current,
        {
          id: `wl-${Date.now()}`,
          tool,
          param_pattern: values.param_pattern?.trim() || undefined,
          description: values.description?.trim() || undefined,
          enabled: Boolean(values.enabled),
          created_at: new Date().toISOString(),
        },
      ]);
    }
    setEditorOpen(false);
    setEditorError(null);
    form.resetFields();
  };

  const toggleWhitelist = (entry: WhitelistEntry, value: boolean) => {
    setWhitelist((current) =>
      current.map((candidate) =>
        candidate.id === entry.id ? { ...candidate, enabled: value } : candidate,
      ),
    );
  };

  const removeWhitelist = (entry: WhitelistEntry) => {
    setWhitelist((current) =>
      current.filter((candidate) => candidate.id !== entry.id),
    );
  };

  const discardChanges = () => {
    const setting = settingQuery.data;
    if (!setting) return;
    const nextWhitelist = setting.whitelist.map((entry) => ({ ...entry }));
    setEnabled(setting.auto_execution_enabled);
    setWhitelist(nextWhitelist);
    setBaseline(snapshot(setting.auto_execution_enabled, nextWhitelist));
    setSaveError(null);
  };

  if (!hasRole(user, ["admin"])) {
    return (
      <div className="surface">
        <ErrorState
          title="需要管理员权限"
          copy="自动执行与白名单只允许管理员维护。"
        />
      </div>
    );
  }

  return (
    <div className="settings-page">
      <PageHead
        kicker="SETTINGS / GUARDRAILS"
        title="设置"
        description="默认关闭。开启后，只有工具与参数都匹配白名单的写入才可能跳过人工审批；受保护命名空间与护栏永远优先。"
        actions={
          <>
            <StatusPill tone={enabled ? "warning" : "neutral"} dot={enabled}>
              自动执行：{enabled ? "已开启" : "已关闭"}
            </StatusPill>
            <Button
              icon={<ReloadOutlined />}
              onClick={() => void settingQuery.refetch()}
            >
              刷新
            </Button>
          </>
        }
      />

      {settingQuery.isLoading ? (
        <div className="surface">
          <LoadingState rows={8} />
        </div>
      ) : settingQuery.isError ? (
        <div className="surface">
          <ErrorState
            title="设置暂时不可用"
            copy={
              settingQuery.error instanceof ApiError
                ? settingQuery.error.message
                : "平台没有返回自动执行设置，请检查后端是否就绪。"
            }
            onRetry={() => void settingQuery.refetch()}
          />
        </div>
      ) : (
        <div className="settings-layout">
          <div className="settings-main">
            <section className="surface settings-auto-card">
              <div className="settings-auto-head">
                <div className="settings-auto-mark">
                  <SettingOutlined />
                </div>
                <div className="settings-auto-copy">
                  <div className="settings-auto-title">
                    低风险白名单自动执行
                    {dirty ? <span className="settings-dirty">未保存</span> : null}
                  </div>
                </div>
                <div className="settings-auto-actions">
                  <HelpHint title="自动执行">
                    仅对匹配工具与参数模式的操作生效。自动执行仍会记录为操作并标记
                    <code>auto</code>，不会跳过执行前护栏校验。
                  </HelpHint>
                  <Switch
                    checked={enabled}
                    onChange={(value) => {
                      setEnabled(value);
                      setSaveError(null);
                    }}
                  />
                </div>
              </div>

              <div className="settings-auto-state" data-enabled={enabled}>
                {enabled ? (
                  <>
                    <WarningOutlined />
                    <span>
                      自动执行已开启。匹配白名单的写入将跳过人工审批，请保持白名单最小化。
                    </span>
                  </>
                ) : (
                  <>
                    <CheckCircleOutlined />
                    <span>
                      自动执行已关闭。所有工具调用仍按默认策略进入人工审批。
                    </span>
                  </>
                )}
              </div>
            </section>

            <section className="surface settings-whitelist">
              <div className="section-head">
                <div>
                  <div className="section-title">
                    <SafetyCertificateOutlined />
                    白名单
                    <span className="settings-count">{whitelist.length}</span>
                  </div>
                </div>
                <div className="settings-section-head-actions">
                  <HelpHint title="白名单">
                    参数模式留空表示该工具全部参数。建议限定 namespace 与 workload；
                    白名单只决定是否需要审批，不改变护栏。
                  </HelpHint>
                  <Button
                    type="primary"
                    icon={<PlusOutlined />}
                    onClick={openCreate}
                  >
                    新增白名单
                  </Button>
                </div>
              </div>

              {whitelist.length === 0 ? (
                <EmptyState
                  title="白名单为空"
                  copy="开启自动执行前，建议至少配置一条经过验证的低风险模式；保持为空则没有任何写入会自动执行。"
                  action={
                    <Button icon={<PlusOutlined />} onClick={openCreate}>
                      新增第一条
                    </Button>
                  }
                />
              ) : (
                <Table<WhitelistEntry>
                  className="settings-table"
                  rowKey="id"
                  dataSource={whitelist}
                  pagination={false}
                  size="small"
                  scroll={{ x: 720 }}
                  columns={[
                    {
                      title: "工具",
                      dataIndex: "tool",
                      width: 180,
                      render: (value: string) => (
                        <span className="whitelist-tool mono">{value}</span>
                      ),
                    },
                    {
                      title: "参数模式",
                      dataIndex: "param_pattern",
                      width: 290,
                      render: (value?: string) =>
                        value ? (
                          <code className="whitelist-pattern">{value}</code>
                        ) : (
                          <span className="whitelist-all">全部参数</span>
                        ),
                    },
                    {
                      title: "说明",
                      dataIndex: "description",
                      render: (value?: string) => (
                        <span className="whitelist-description">
                          {value || "未填写说明"}
                        </span>
                      ),
                    },
                    {
                      title: "启用",
                      dataIndex: "enabled",
                      width: 74,
                      render: (value: boolean, entry) => (
                        <Switch
                          size="small"
                          checked={value}
                          onChange={(checked) =>
                            toggleWhitelist(entry, checked)
                          }
                        />
                      ),
                    },
                    {
                      title: "",
                      key: "actions",
                      width: 82,
                      render: (_, entry) => (
                        <div className="whitelist-actions">
                          <Button
                            type="text"
                            size="small"
                            icon={<EditOutlined />}
                            aria-label="编辑白名单"
                            onClick={() => openEdit(entry)}
                          />
                          <Popconfirm
                            title="删除这条白名单？"
                            description="保存后生效；删除不影响已经发起的操作。"
                            okText="删除"
                            cancelText="取消"
                            okButtonProps={{ danger: true }}
                            onConfirm={() => removeWhitelist(entry)}
                          >
                            <Button
                              type="text"
                              size="small"
                              danger
                              icon={<DeleteOutlined />}
                              aria-label="删除白名单"
                            />
                          </Popconfirm>
                        </div>
                      ),
                    },
                  ]}
                />
              )}
            </section>

            <NotificationSettingsCard />
            <ChangePolicyCard />

            <section className="surface settings-whitelist">
              <div className="section-head">
                <div>
                  <div className="section-title">
                    <UserOutlined />
                    团队成员
                    <span className="settings-count">
                      {usersQuery.data?.total ?? 0}
                    </span>
                  </div>
                </div>
                <div className="settings-section-head-actions">
                  <HelpHint title="团队成员">
                    管理员可创建成员、重置口令或调整角色。自助注册默认关闭；
                    至少需要保留一名管理员。
                  </HelpHint>
                  <Button
                    icon={<PlusOutlined />}
                    onClick={() => {
                      memberForm.resetFields();
                      memberForm.setFieldsValue({ role: "viewer" });
                      setMemberModalOpen(true);
                    }}
                  >
                    创建成员
                  </Button>
                  <Button
                    icon={<ReloadOutlined />}
                    onClick={() => void usersQuery.refetch()}
                    loading={usersQuery.isFetching}
                  >
                    刷新
                  </Button>
                </div>
              </div>

              {usersQuery.isError ? (
                <Alert
                  type="error"
                  showIcon
                  message="成员列表暂时不可用"
                  description={
                    usersQuery.error instanceof ApiError
                      ? usersQuery.error.message
                      : "请检查后端是否就绪。"
                  }
                />
              ) : (
                <Table<User>
                  className="settings-table"
                  rowKey="id"
                  dataSource={usersQuery.data?.items ?? []}
                  loading={usersQuery.isLoading}
                  pagination={false}
                  size="small"
                  scroll={{ x: 640 }}
                  columns={[
                    {
                      title: "成员",
                      dataIndex: "display_name",
                      render: (value: string, entry) => (
                        <div className="member-cell">
                          <strong>{value || entry.email}</strong>
                          <span>
                            {entry.email}
                            {entry.id === user?.id ? " · 当前账号" : ""}
                          </span>
                        </div>
                      ),
                    },
                    {
                      title: "角色",
                      dataIndex: "role",
                      width: 150,
                      render: (role: Role, entry) => (
                        <Select
                          size="small"
                          value={role}
                          disabled={roleMutation.isPending}
                          onChange={(value: Role) =>
                            roleMutation.mutate({ id: entry.id, role: value })
                          }
                          options={[
                            { value: "admin", label: "管理员" },
                            { value: "approver", label: "审批者" },
                            { value: "viewer", label: "只读" },
                          ]}
                        />
                      ),
                    },
                    {
                      title: "加入时间",
                      dataIndex: "created_at",
                      width: 150,
                      render: (value: string) => (
                        <span className="mono-meta">{exactTime(value)}</span>
                      ),
                    },
                    {
                      title: "",
                      key: "member-actions",
                      width: 78,
                      render: (_, entry) => (
                        <Button
                          type="text"
                          size="small"
                          icon={<KeyOutlined />}
                          aria-label={`重置 ${entry.display_name || entry.email} 的口令`}
                          onClick={() => {
                            passwordForm.resetFields();
                            setPasswordTarget(entry);
                          }}
                        />
                      ),
                    },
                  ]}
                />
              )}
            </section>

            <Modal
              title="创建成员"
              open={memberModalOpen}
              onCancel={() => setMemberModalOpen(false)}
              confirmLoading={createMemberMutation.isPending}
              okText="创建"
              cancelText="取消"
              onOk={() => memberForm.submit()}
              forceRender
              destroyOnClose={false}
            >
              <Form<MemberDraft>
                form={memberForm}
                layout="vertical"
                initialValues={{ role: "viewer" }}
                onFinish={(values) => createMemberMutation.mutate(values)}
              >
                <Form.Item
                  name="display_name"
                  label="显示名"
                  rules={[{ max: 80, message: "显示名不能超过 80 个字符" }]}
                >
                  <Input prefix={<UserOutlined />} placeholder="例如：值班同学" />
                </Form.Item>
                <Form.Item
                  name="email"
                  label="邮箱"
                  rules={[
                    { required: true, message: "请输入邮箱" },
                    { type: "email", message: "邮箱格式不正确" },
                  ]}
                >
                  <Input prefix={<MailOutlined />} placeholder="member@example.com" />
                </Form.Item>
                <Form.Item
                  name="role"
                  label="角色"
                  rules={[{ required: true, message: "请选择角色" }]}
                >
                  <Select
                    options={[
                      { value: "admin", label: "管理员" },
                      { value: "approver", label: "审批者" },
                      { value: "viewer", label: "只读" },
                    ]}
                  />
                </Form.Item>
                <Form.Item
                  name="password"
                  label="初始口令"
                  rules={[
                    { required: true, message: "请输入初始口令" },
                    { min: 10, message: "口令至少 10 位" },
                    { max: 128, message: "口令不能超过 128 位" },
                  ]}
                >
                  <Input.Password placeholder="至少 10 位" />
                </Form.Item>
                <Form.Item
                  name="confirm"
                  label="确认口令"
                  dependencies={["password"]}
                  rules={[
                    { required: true, message: "请再次输入口令" },
                    ({ getFieldValue }) => ({
                      validator(_, value) {
                        if (!value || getFieldValue("password") === value) {
                          return Promise.resolve();
                        }
                        return Promise.reject(new Error("两次输入的口令不一致"));
                      },
                    }),
                  ]}
                >
                  <Input.Password placeholder="再次输入口令" />
                </Form.Item>
              </Form>
            </Modal>

            <Modal
              title={`重置口令 · ${passwordTarget?.display_name || passwordTarget?.email || ""}`}
              open={Boolean(passwordTarget)}
              onCancel={() => setPasswordTarget(null)}
              confirmLoading={resetPasswordMutation.isPending}
              okText="重置"
              cancelText="取消"
              onOk={() => passwordForm.submit()}
              forceRender
              destroyOnClose={false}
            >
              <Form<PasswordDraft>
                form={passwordForm}
                layout="vertical"
                onFinish={(values) => {
                  if (passwordTarget) {
                    resetPasswordMutation.mutate({
                      id: passwordTarget.id,
                      body: { password: values.password },
                    });
                  }
                }}
              >
                <Form.Item
                  name="password"
                  label="新口令"
                  rules={[
                    { required: true, message: "请输入新口令" },
                    { min: 10, message: "口令至少 10 位" },
                    { max: 128, message: "口令不能超过 128 位" },
                  ]}
                >
                  <Input.Password placeholder="至少 10 位" />
                </Form.Item>
                <Form.Item
                  name="confirm"
                  label="确认口令"
                  dependencies={["password"]}
                  rules={[
                    { required: true, message: "请再次输入口令" },
                    ({ getFieldValue }) => ({
                      validator(_, value) {
                        if (!value || getFieldValue("password") === value) {
                          return Promise.resolve();
                        }
                        return Promise.reject(new Error("两次输入的口令不一致"));
                      },
                    }),
                  ]}
                >
                  <Input.Password placeholder="再次输入口令" />
                </Form.Item>
              </Form>
            </Modal>

            <div className={`settings-savebar${dirty ? " is-dirty" : ""}`}>
              <div className="settings-savebar-copy">
                <span className="settings-savebar-dot" />
                {dirty ? (
                  <>
                    <strong>有未保存的修改</strong>
                    <span>保存后立即对新的工具调用生效。</span>
                  </>
                ) : (
                  <>
                    <strong>设置已同步</strong>
                    <span>当前配置与平台一致。</span>
                  </>
                )}
              </div>
              {saveError ? (
                <Alert
                  type="error"
                  showIcon
                  message={saveError}
                  className="settings-save-error"
                />
              ) : null}
              <div className="settings-savebar-actions">
                <Button
                  icon={<UndoOutlined />}
                  disabled={!dirty || saveMutation.isPending}
                  onClick={discardChanges}
                >
                  放弃修改
                </Button>
                <Button
                  type="primary"
                  icon={<SaveOutlined />}
                  loading={saveMutation.isPending}
                  disabled={!dirty}
                  onClick={() => saveMutation.mutate()}
                >
                  保存设置
                </Button>
              </div>
            </div>
          </div>

          <aside className="settings-rail">
            <section className="surface settings-rail-card settings-rail-card--guardrail">
              <div className="settings-rail-head">
                <LockOutlined />
                <span>护栏 · 不可配置</span>
                <HelpHint title="护栏">
                  护栏在工具层实现，先于审批与白名单。开启自动执行或批准操作，都不能
                  绕过受保护命名空间。
                </HelpHint>
              </div>
              <div className="protected-list">
                {protectedNamespaces.map((namespace) => (
                  <div className="protected-ns" key={namespace}>
                    <LockOutlined />
                    <code>{namespace}</code>
                    <span>写入硬拒绝</span>
                  </div>
                ))}
              </div>
            </section>

            <section className="surface settings-rail-card">
              <div className="settings-rail-head">
                <SafetyCertificateOutlined />
                <span>审批策略</span>
                <HelpHint title="审批策略">
                  写入默认进入人工审批；审批者不能批准自己发起的操作；白名单命中的
                  低风险模式才可能自动执行，并仍保留完整操作记录。
                </HelpHint>
              </div>
              <ul className="settings-policy-list">
                <li>
                  <strong>审批者 ≠ 发起者</strong>
                </li>
                <li>
                  <strong>写入默认待审批</strong>
                </li>
                <li>
                  <strong>自动执行仍留痕</strong>
                </li>
              </ul>
            </section>

            <section className="surface settings-rail-card settings-rail-card--meta">
              <div className="settings-rail-head">
                <InfoCircleOutlined />
                <span>最后更新</span>
              </div>
              <div className="settings-updated">
                <strong>
                  {settingQuery.data?.updated_by?.display_name ?? "演示管理员"}
                </strong>
                <span>
                  {settingQuery.data?.updated_by?.role ?? "admin"} ·{" "}
                  {relativeTime(
                    settingQuery.data?.updated_at ?? new Date().toISOString(),
                  )}
                </span>
                <em className="mono">
                  {exactTime(
                    settingQuery.data?.updated_at ?? new Date().toISOString(),
                  )}
                </em>
              </div>
              <div className="settings-adr">
                <span>ADR-0001</span>
                <span>ADR-0004</span>
              </div>
            </section>
          </aside>
        </div>
      )}

      <Modal
        open={editorOpen}
        title={editing ? "编辑白名单" : "新增白名单"}
        okText="加入白名单"
        cancelText="取消"
        onCancel={() => {
          setEditorOpen(false);
          setEditorError(null);
        }}
        onOk={() => form.submit()}
        forceRender
      >
        {editorError ? (
          <Alert
            type="error"
            showIcon
            message={editorError}
            style={{ marginBottom: 14 }}
          />
        ) : null}
        <Form
          form={form}
          layout="vertical"
          requiredMark={false}
          onFinish={submitWhitelist}
        >
          <Form.Item
            name="tool"
            label="工具"
            rules={[{ required: true, message: "请填写工具名" }]}
            extra={
              <span className="settings-field-extra">
                常用：{commonTools.join(" / ")}
              </span>
            }
          >
            <Input placeholder="restart_workload" />
          </Form.Item>
          <Form.Item
            name="param_pattern"
            label="参数模式（可选）"
            extra={
              <span className="settings-field-extra">
                形如 namespace=business;workload=load-gen；留空表示全部参数。
              </span>
            }
          >
            <Input placeholder="namespace=business;workload=load-gen" />
          </Form.Item>
          <Form.Item name="description" label="说明（可选）">
            <Input.TextArea
              rows={3}
              maxLength={200}
              showCount
              placeholder="为什么这条模式是低风险、可自动执行的？"
            />
          </Form.Item>
          <Form.Item
            name="enabled"
            label="启用"
            valuePropName="checked"
            extra={
              <span className="settings-field-extra">
                保存设置后才会真正生效。
              </span>
            }
          >
            <Switch size="small" />
          </Form.Item>
        </Form>
        <div className="settings-editor-note">
          <SafetyCertificateOutlined />
          <span>
            白名单只影响是否需要审批，不改变护栏。受保护命名空间始终不可写入。
          </span>
        </div>
      </Modal>
    </div>
  );
}
