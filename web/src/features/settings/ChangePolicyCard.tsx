import {
  ClockCircleOutlined,
  DeleteOutlined,
  EditOutlined,
  PlusOutlined,
  ReloadOutlined,
  SaveOutlined,
} from "@ant-design/icons";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Alert,
  Button,
  DatePicker,
  Form,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Select,
  Table,
  message,
} from "antd";
import dayjs, { type Dayjs } from "dayjs";
import { useEffect, useMemo, useState } from "react";

import { ApiError } from "@/api/client";
import { api } from "@/api/endpoints";
import type { ChangePolicy, FreezeWindow, Target } from "@/api/types";
import {
  ErrorState,
  HelpHint,
  LoadingState,
  exactTime,
} from "@/components/Primitives";

const { RangePicker } = DatePicker;

interface FreezeDraft {
  target_id?: string;
  namespace?: string;
  range: [Dayjs, Dayjs];
  reason?: string;
}

export function ChangePolicyCard() {
  const queryClient = useQueryClient();
  const [form] = Form.useForm<FreezeDraft>();
  const [concurrency, setConcurrency] = useState(1);
  const [windows, setWindows] = useState<FreezeWindow[]>([]);
  const [editorOpen, setEditorOpen] = useState(false);
  const [editingIndex, setEditingIndex] = useState<number | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);

  const policyQuery = useQuery({
    queryKey: ["settings", "change-policy"],
    queryFn: () => api.getChangePolicy(),
  });

  const targetsQuery = useQuery({
    queryKey: ["targets", "settings"],
    queryFn: () => api.listTargets({ page: 1, page_size: 100 }),
  });

  useEffect(() => {
    const policy = policyQuery.data;
    if (!policy) return;
    setConcurrency(policy.namespace_concurrency);
    setWindows(policy.freeze_windows.map((window) => ({ ...window })));
    setSaveError(null);
  }, [policyQuery.data]);

  const targets = useMemo(
    () => (targetsQuery.data?.items ?? []).filter((target) => target.kind === "cluster"),
    [targetsQuery.data],
  );

  const targetNames = useMemo(() => {
    const names = new Map<string, string>();
    targets.forEach((target) => names.set(target.id, target.name));
    return names;
  }, [targets]);

  const saveMutation = useMutation({
    mutationFn: () =>
      api.updateChangePolicy({
        namespace_concurrency: concurrency,
        freeze_windows: windows,
        updated_at: policyQuery.data?.updated_at ?? new Date().toISOString(),
      }),
    onSuccess: (saved: ChangePolicy) => {
      queryClient.setQueryData(["settings", "change-policy"], saved);
      void queryClient.invalidateQueries({ queryKey: ["settings"] });
      message.success("变更策略已保存");
      setSaveError(null);
    },
    onError: (error) => {
      setSaveError(
        error instanceof ApiError
          ? error.message
          : "变更策略保存失败，请稍后重试。",
      );
    },
  });

  const openCreate = () => {
    setEditingIndex(null);
    form.resetFields();
    form.setFieldsValue({
      range: [dayjs().add(1, "hour"), dayjs().add(2, "hour")],
    });
    setEditorOpen(true);
  };

  const openEdit = (index: number) => {
    const window = windows[index];
    setEditingIndex(index);
    form.resetFields();
    form.setFieldsValue({
      target_id: window.target_id,
      namespace: window.namespace,
      range: [dayjs(window.starts_at), dayjs(window.ends_at)],
      reason: window.reason,
    });
    setEditorOpen(true);
  };

  const submitWindow = (values: FreezeDraft) => {
    if (!values.range || values.range.length !== 2) {
      return;
    }
    const record: FreezeWindow = {
      id: editingIndex === null ? undefined : windows[editingIndex].id,
      target_id: values.target_id || undefined,
      namespace: values.namespace?.trim() || undefined,
      starts_at: values.range[0].toISOString(),
      ends_at: values.range[1].toISOString(),
      reason: values.reason?.trim() || undefined,
    };
    setWindows((current) => {
      if (editingIndex === null) return [...current, record];
      return current.map((window, index) => (index === editingIndex ? record : window));
    });
    setEditorOpen(false);
    form.resetFields();
  };

  const removeWindow = (index: number) => {
    setWindows((current) => current.filter((_, candidate) => candidate !== index));
  };

  return (
    <section className="surface settings-whitelist">
      <div className="section-head">
        <div>
          <div className="section-title">
            <ClockCircleOutlined />
            变更策略
            <span className="settings-count">{windows.length}</span>
          </div>
        </div>
        <div className="settings-section-head-actions">
          <HelpHint title="爆炸半径">
            冻结窗口内的写入仍会被受理，但强制进入审批并标注“冻结期”；单命名空间并发上限只约束执行阶段，超限操作会排队。
          </HelpHint>
          <Button
            icon={<ReloadOutlined />}
            onClick={() => void policyQuery.refetch()}
            loading={policyQuery.isFetching}
          >
            刷新
          </Button>
        </div>
      </div>

      {policyQuery.isLoading ? (
        <LoadingState rows={5} />
      ) : policyQuery.isError ? (
        <ErrorState
          title="变更策略暂时不可用"
          copy={
            policyQuery.error instanceof ApiError
              ? policyQuery.error.message
              : "请检查后端是否就绪。"
          }
          onRetry={() => void policyQuery.refetch()}
        />
      ) : (
        <>
          <Form layout="vertical" requiredMark={false}>
            <Form.Item
              label="单命名空间并发写入上限"
              extra={
                <span className="settings-field-extra">
                  同一 namespace 同时执行的写入操作数；超出的操作排队等待，并在结果中说明。
                </span>
              }
            >
              <InputNumber
                min={1}
                max={20}
                value={concurrency}
                onChange={(value) => setConcurrency(value ?? 1)}
                style={{ width: 180 }}
              />
            </Form.Item>
          </Form>

          <div className="settings-section-head-actions" style={{ marginBottom: 12 }}>
            <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
              新增冻结窗口
            </Button>
          </div>

          {windows.length === 0 ? (
            <Alert
              type="info"
              showIcon
              message="没有冻结窗口"
              description="未配置时，写入只受审批、护栏与并发上限约束。"
            />
          ) : (
            <Table<FreezeWindow>
              className="settings-table"
              rowKey={(window) => window.id ?? `${window.starts_at}-${window.namespace ?? "all"}`}
              dataSource={windows}
              pagination={false}
              size="small"
              scroll={{ x: 760 }}
              columns={[
                {
                  title: "目标",
                  dataIndex: "target_id",
                  width: 160,
                  render: (value?: string) =>
                    value ? targetNames.get(value) ?? value : "全部目标",
                },
                {
                  title: "命名空间",
                  dataIndex: "namespace",
                  width: 140,
                  render: (value?: string) => value || "全部命名空间",
                },
                {
                  title: "开始",
                  dataIndex: "starts_at",
                  width: 170,
                  render: (value: string) => (
                    <span className="mono-meta">{exactTime(value)}</span>
                  ),
                },
                {
                  title: "结束",
                  dataIndex: "ends_at",
                  width: 170,
                  render: (value: string) => (
                    <span className="mono-meta">{exactTime(value)}</span>
                  ),
                },
                {
                  title: "原因",
                  dataIndex: "reason",
                  render: (value?: string) => value || "未填写",
                },
                {
                  title: "",
                  key: "actions",
                  width: 84,
                  render: (_, _window, index) => (
                    <div className="whitelist-actions">
                      <Button
                        type="text"
                        size="small"
                        icon={<EditOutlined />}
                        aria-label="编辑冻结窗口"
                        onClick={() => openEdit(index)}
                      />
                      <Popconfirm
                        title="删除这个冻结窗口？"
                        description="保存后生效；已经待审批的操作不受影响。"
                        okText="删除"
                        cancelText="取消"
                        okButtonProps={{ danger: true }}
                        onConfirm={() => removeWindow(index)}
                      >
                        <Button
                          type="text"
                          size="small"
                          danger
                          icon={<DeleteOutlined />}
                          aria-label="删除冻结窗口"
                        />
                      </Popconfirm>
                    </div>
                  ),
                },
              ]}
            />
          )}

          {saveError ? (
            <Alert
              type="error"
              showIcon
              message={saveError}
              style={{ marginTop: 12 }}
            />
          ) : null}
          <div style={{ marginTop: 12 }}>
            <Button
              type="primary"
              icon={<SaveOutlined />}
              loading={saveMutation.isPending}
              onClick={() => saveMutation.mutate()}
            >
              保存变更策略
            </Button>
          </div>
        </>
      )}

      <Modal
        open={editorOpen}
        title={editingIndex === null ? "新增冻结窗口" : "编辑冻结窗口"}
        okText="加入策略"
        cancelText="取消"
        onCancel={() => {
          setEditorOpen(false);
          form.resetFields();
        }}
        onOk={() => form.submit()}
        forceRender
      >
        <Form<FreezeDraft>
          form={form}
          layout="vertical"
          requiredMark={false}
          onFinish={submitWindow}
        >
          <Form.Item name="target_id" label="目标（可选）">
            <Select
              allowClear
              showSearch
              optionFilterProp="label"
              placeholder="全部集群目标"
              options={targets.map((target: Target) => ({
                value: target.id,
                label: target.name,
              }))}
            />
          </Form.Item>
          <Form.Item
            name="namespace"
            label="命名空间（可选）"
            extra={
              <span className="settings-field-extra">
                留空表示所有命名空间；填写后只冻结该命名空间的写入。
              </span>
            }
          >
            <Input placeholder="例如：business" />
          </Form.Item>
          <Form.Item
            name="range"
            label="冻结时间"
            rules={[{ required: true, message: "请选择开始与结束时间" }]}
          >
            <RangePicker showTime style={{ width: "100%" }} />
          </Form.Item>
          <Form.Item name="reason" label="原因（可选）">
            <Input placeholder="例如：双十二封板" />
          </Form.Item>
        </Form>
      </Modal>
    </section>
  );
}
