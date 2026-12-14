import { BellOutlined, ReloadOutlined, SaveOutlined } from "@ant-design/icons";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Alert,
  Button,
  Form,
  Input,
  InputNumber,
  Select,
  Switch,
  message,
} from "antd";
import { useEffect, useMemo, useState } from "react";

import { ApiError } from "@/api/client";
import { api } from "@/api/endpoints";
import type { NotificationSettings } from "@/api/types";
import {
  ErrorState,
  HelpHint,
  LoadingState,
} from "@/components/Primitives";

type NotificationForm = Pick<
  NotificationSettings,
  | "enabled"
  | "webhook_url"
  | "timeout_seconds"
  | "escalation_after_minutes"
  | "reminder_interval_minutes"
  | "approver_id"
>;

export function NotificationSettingsCard() {
  const [form] = Form.useForm<NotificationForm>();
  const [saveError, setSaveError] = useState<string | null>(null);
  const queryClient = useQueryClient();

  const settingsQuery = useQuery({
    queryKey: ["settings", "notifications"],
    queryFn: () => api.getNotificationSettings(),
  });

  const usersQuery = useQuery({
    queryKey: ["users", "settings"],
    queryFn: () => api.listUsers({ page: 1, page_size: 100 }),
  });

  useEffect(() => {
    const settings = settingsQuery.data;
    if (!settings) return;
    form.setFieldsValue({
      enabled: settings.enabled,
      webhook_url: settings.webhook_url,
      timeout_seconds: settings.timeout_seconds,
      escalation_after_minutes: settings.escalation_after_minutes,
      reminder_interval_minutes: settings.reminder_interval_minutes,
      approver_id: settings.approver_id,
    });
    setSaveError(null);
  }, [form, settingsQuery.data]);

  const saveMutation = useMutation({
    mutationFn: (values: NotificationForm) =>
      api.updateNotificationSettings({
        ...settingsQuery.data!,
        ...values,
        webhook_url: values.webhook_url.trim(),
      }),
    onSuccess: (saved) => {
      queryClient.setQueryData(["settings", "notifications"], saved);
      void queryClient.invalidateQueries({ queryKey: ["settings"] });
      message.success("通知设置已保存");
      setSaveError(null);
    },
    onError: (error) => {
      setSaveError(
        error instanceof ApiError
          ? error.message
          : "通知设置保存失败，请稍后重试。",
      );
    },
  });

  const approvers = useMemo(
    () =>
      (usersQuery.data?.items ?? []).filter(
        (member) => member.role === "admin" || member.role === "approver",
      ),
    [usersQuery.data],
  );

  return (
    <section className="surface settings-whitelist">
      <div className="section-head">
        <div>
          <div className="section-title">
            <BellOutlined />
            通知与升级
          </div>
        </div>
        <div className="settings-section-head-actions">
          <HelpHint title="IM 通知">
            故障产生、诊断就绪与待审批会推送到通用 Webhook；消息里的批准 / 拒绝链接使用一次性签名令牌。通知失败不会阻塞主流程。
          </HelpHint>
          <Button
            icon={<ReloadOutlined />}
            onClick={() => void settingsQuery.refetch()}
            loading={settingsQuery.isFetching}
          >
            刷新
          </Button>
        </div>
      </div>

      {settingsQuery.isLoading ? (
        <LoadingState rows={5} />
      ) : settingsQuery.isError ? (
        <ErrorState
          title="通知设置暂时不可用"
          copy={
            settingsQuery.error instanceof ApiError
              ? settingsQuery.error.message
              : "请检查后端是否就绪。"
          }
          onRetry={() => void settingsQuery.refetch()}
        />
      ) : (
        <Form<NotificationForm>
          form={form}
          layout="vertical"
          requiredMark={false}
          onFinish={(values) => saveMutation.mutate(values)}
        >
          <Form.Item
            name="enabled"
            label="启用通知"
            valuePropName="checked"
            extra={
              <span className="settings-field-extra">
                关闭后不再推送任何事件；审批与故障流程本身不受影响。
              </span>
            }
          >
            <Switch />
          </Form.Item>
          <Form.Item
            name="webhook_url"
            label="Webhook 地址"
            rules={[{ type: "url", message: "请输入合法的 http/https 地址" }]}
            extra={
              <span className="settings-field-extra">
                通用 JSON 负载；飞书 / 钉钉 / Slack 适配器可在此之后接入。
              </span>
            }
          >
            <Input placeholder="https://im.example.com/hooks/k8s-platform" />
          </Form.Item>
          <div
            style={{
              display: "grid",
              gap: 12,
              gridTemplateColumns: "repeat(auto-fit, minmax(180px, 1fr))",
            }}
          >
            <Form.Item
              name="timeout_seconds"
              label="请求超时（秒）"
              rules={[{ required: true, message: "请输入超时" }]}
            >
              <InputNumber min={1} max={60} style={{ width: "100%" }} />
            </Form.Item>
            <Form.Item
              name="escalation_after_minutes"
              label="升级时限（分钟）"
              rules={[{ required: true, message: "请输入升级时限" }]}
            >
              <InputNumber min={1} max={10080} style={{ width: "100%" }} />
            </Form.Item>
            <Form.Item
              name="reminder_interval_minutes"
              label="提醒间隔（分钟）"
              rules={[{ required: true, message: "请输入提醒间隔" }]}
            >
              <InputNumber min={1} max={10080} style={{ width: "100%" }} />
            </Form.Item>
          </div>
          <Form.Item
            name="approver_id"
            label="升级对象"
            extra={
              <span className="settings-field-extra">
                待审批超过升级时限后通知该审批者；留空则使用通知渠道默认接收人。
              </span>
            }
          >
            <Select
              allowClear
              showSearch
              optionFilterProp="label"
              placeholder="选择管理员或审批者"
              options={approvers.map((member) => ({
                value: member.id,
                label: `${member.display_name || member.email} (${member.role})`,
              }))}
            />
          </Form.Item>
          {saveError ? (
            <Alert
              type="error"
              showIcon
              message={saveError}
              style={{ marginBottom: 12 }}
            />
          ) : null}
          <Button
            type="primary"
            icon={<SaveOutlined />}
            loading={saveMutation.isPending}
            onClick={() => form.submit()}
          >
            保存通知设置
          </Button>
        </Form>
      )}
    </section>
  );
}
