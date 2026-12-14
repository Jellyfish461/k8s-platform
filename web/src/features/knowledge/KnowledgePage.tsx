import {
  DeleteOutlined,
  EditOutlined,
  FileTextOutlined,
  LinkOutlined,
  MessageOutlined,
  PlusOutlined,
  ReloadOutlined,
  SearchOutlined,
  TagsOutlined,
} from "@ant-design/icons";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Button,
  Drawer,
  Form,
  Input,
  Modal,
  Segmented,
  Select,
  Tabs,
  Alert,
  message,
} from "antd";
import { useEffect, useMemo, useState } from "react";
import ReactMarkdown from "react-markdown";
import { Link } from "react-router-dom";
import remarkGfm from "remark-gfm";

import { api } from "@/api/endpoints";
import type { KnowledgeEntry, KnowledgeEntryWrite, Target } from "@/api/types";
import { hasRole, useAuth } from "@/auth/AuthProvider";
import {
  EmptyState,
  ErrorState,
  LoadingState,
  PageHead,
  StatusPill,
  exactTime,
  relativeTime,
} from "@/components/Primitives";
import { StatStrip } from "@/components/StatStrip";
import { useChatUi } from "@/features/chat/ChatContext";

type KnowledgeType = KnowledgeEntry["type"];
type KnowledgeStatus = KnowledgeEntry["status"];
type MiddlewareType = NonNullable<KnowledgeEntry["middleware_type"]>;

interface EditorValues {
  type: KnowledgeType;
  title: string;
  summary: string;
  body: string;
  tags: string[];
  middleware_type?: MiddlewareType;
  incident_ref?: string;
  status: KnowledgeStatus;
  scope_target_id?: string;
  scope_environment?: string;
}

const middlewareOptions = [
  { value: "redis", label: "Redis" },
  { value: "kafka", label: "Kafka" },
  { value: "mysql", label: "MySQL" },
  { value: "nginx", label: "Nginx" },
];

const defaultBody = `# 新的排查 SOP

## 适用场景

描述触发这份 SOP 的故障类型。

## 排查步骤

1. 第一条检查。
2. 第二条检查。

## 完成标准

- 故障恢复且连续 10 分钟无新信号。
`;

function TypeBadge({ type }: { type: KnowledgeType }) {
  return (
    <span className={`kb-type-badge${type === "case" ? " is-case" : ""}`}>
      {type === "case" ? "案例" : "SOP"}
    </span>
  );
}

function StatusBadge({ status }: { status: KnowledgeStatus }) {
  return (
    <StatusPill tone={status === "published" ? "ok" : "neutral"} dot>
      {status === "published" ? "已发布" : "草稿"}
    </StatusPill>
  );
}

function targetLabel(targets: Target[], id: string) {
  return targets.find((target) => target.id === id)?.name ?? id;
}

export function KnowledgePage() {
  const { user } = useAuth();
  const { openChat, setContext } = useChatUi();
  const canWrite = hasRole(user, ["admin", "approver"]);
  const queryClient = useQueryClient();
  const [form] = Form.useForm<EditorValues>();
  const [search, setSearch] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [typeFilter, setTypeFilter] = useState<"all" | KnowledgeType>("all");
  const [middlewareFilter, setMiddlewareFilter] = useState<string>("all");
  const [tagFilter, setTagFilter] = useState<string>("all");
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [editorOpen, setEditorOpen] = useState(false);
  const [editing, setEditing] = useState<KnowledgeEntry | null>(null);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    const timer = window.setTimeout(() => setDebouncedSearch(search.trim()), 240);
    return () => window.clearTimeout(timer);
  }, [search]);

  const overviewQuery = useQuery({
    queryKey: ["knowledge", "overview"],
    queryFn: () => api.listKnowledgeEntries({ page: 1, page_size: 100 }),
  });

  const listQuery = useQuery({
    queryKey: [
      "knowledge",
      "list",
      debouncedSearch,
      typeFilter,
      middlewareFilter,
      tagFilter,
    ],
    queryFn: () =>
      api.searchKnowledge({
        q: debouncedSearch,
        type: typeFilter === "all" ? undefined : typeFilter,
        middleware_type:
          middlewareFilter === "all"
            ? undefined
            : (middlewareFilter as MiddlewareType),
        tag: tagFilter === "all" ? undefined : tagFilter,
        page: 1,
        page_size: 100,
      }),
  });

  const targetsQuery = useQuery({
    queryKey: ["targets", "knowledge-scope"],
    queryFn: () => api.listTargets({ page: 1, page_size: 100 }),
  });

  const entries = listQuery.data?.items ?? [];
  const overview = overviewQuery.data?.items ?? [];
  const clusterTargets = (targetsQuery.data?.items ?? []).filter(
    (target: Target) => target.kind === "cluster",
  );

  useEffect(() => {
    if (!entries.length) {
      setSelectedId(null);
      return;
    }
    if (!selectedId || !entries.some((entry) => entry.id === selectedId)) {
      setSelectedId(entries[0].id);
    }
  }, [entries, selectedId]);

  const selected = entries.find((entry) => entry.id === selectedId) ?? null;

  useEffect(() => {
    if (!selected) return;
    setContext({
      type: "knowledge",
      id: selected.id,
      label: `当前针对知识条目「${selected.title}」`,
    });
  }, [selected, setContext]);

  const tags = useMemo(() => {
    const found = new Set<string>();
    for (const entry of overview) {
      for (const tag of entry.tags) found.add(tag);
    }
    return [...found].sort();
  }, [overview]);

  const stats = useMemo(() => {
    let sop = 0;
    let cases = 0;
    let drafts = 0;
    for (const entry of overview) {
      if (entry.type === "sop") sop += 1;
      else cases += 1;
      if (entry.status === "draft") drafts += 1;
    }
    return { sop, cases, drafts };
  }, [overview]);

  const openCreate = () => {
    setEditing(null);
    form.resetFields();
    form.setFieldsValue({
      type: "sop",
      title: "",
      summary: "",
      body: defaultBody,
      tags: [],
      status: "draft",
    });
    setEditorOpen(true);
  };

  const openEdit = (entry: KnowledgeEntry) => {
    setEditing(entry);
    form.setFieldsValue({
      type: entry.type,
      title: entry.title,
      summary: entry.summary,
      body: entry.body,
      tags: entry.tags,
      middleware_type: entry.middleware_type,
      incident_ref: entry.incident_ref,
      status: entry.status,
      scope_target_id: entry.scope?.target_id,
      scope_environment: entry.scope?.environment,
    });
    setEditorOpen(true);
  };

  const save = async (values: EditorValues) => {
    const payload: KnowledgeEntryWrite = {
      type: values.type,
      title: values.title.trim(),
      summary: values.summary?.trim() ?? "",
      body: values.body,
      tags: values.tags ?? [],
      middleware_type: values.middleware_type,
      incident_ref: values.incident_ref?.trim() || undefined,
      status: values.status,
      scope: {
        target_id: values.scope_target_id?.trim() || undefined,
        environment: values.scope_environment?.trim() || undefined,
      },
    };
    setSaving(true);
    try {
      const result = editing
        ? await api.updateKnowledgeEntry(editing.id, payload)
        : await api.createKnowledgeEntry(payload);
      await queryClient.invalidateQueries({ queryKey: ["knowledge"] });
      setSelectedId(result.id);
      setEditorOpen(false);
      message.success(editing ? "知识条目已更新" : "知识条目已创建");
    } catch (error) {
      message.error(error instanceof Error ? error.message : "保存失败");
    } finally {
      setSaving(false);
    }
  };

  const remove = (entry: KnowledgeEntry) => {
    Modal.confirm({
      title: "删除知识条目？",
      content: `「${entry.title}」将被移除，规则引用与关联故障不会被删除。`,
      okText: "删除",
      okButtonProps: { danger: true },
      cancelText: "取消",
      onOk: async () => {
        await api.deleteKnowledgeEntry(entry.id);
        await queryClient.invalidateQueries({ queryKey: ["knowledge"] });
        setSelectedId(null);
        message.success("知识条目已删除");
      },
    });
  };

  const currentBody = Form.useWatch("body", form) ?? "";

  return (
    <div className="page-stack">
      <PageHead
        kicker="KNOWLEDGE / 知识"
        title="知识库"
        description="SOP 与案例是排障经验的可检索归宿；规则引用 SOP 正文，Agent 在一键诊断与聊天中按需检索。"
        actions={
          <>
            <Button
              icon={<ReloadOutlined />}
              loading={listQuery.isFetching}
              onClick={() => void listQuery.refetch()}
            >
              刷新
            </Button>
            {canWrite ? (
              <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
                新建条目
              </Button>
            ) : null}
          </>
        }
      />

      <StatStrip
        items={[
          {
            label: "知识条目",
            value: overview.length,
            note: "SOP 与案例",
          },
          {
            label: "SOP",
            value: stats.sop,
            tone: "info",
            note: "可被规则与诊断引用",
          },
          {
            label: "案例",
            value: stats.cases,
            tone: "ok",
            note: "由已关闭故障沉淀",
          },
          {
            label: "草稿",
            value: stats.drafts,
            tone: stats.drafts > 0 ? "warning" : "neutral",
            note: "尚未发布",
          },
        ]}
      />

      {listQuery.data?.warning ? (
        <Alert type="warning" showIcon message={listQuery.data.warning} />
      ) : null}

      <div className="knowledge-layout">
        <aside className="surface knowledge-list-pane">
          <div className="knowledge-list-tools">
            <Input
              allowClear
              prefix={<SearchOutlined />}
              placeholder="全文搜索标题、正文与标签"
              value={search}
              onChange={(event) => setSearch(event.target.value)}
            />
            <Segmented
              size="small"
              block
              value={typeFilter}
              onChange={(value) =>
                setTypeFilter(value as "all" | KnowledgeType)
              }
              options={[
                { label: "全部", value: "all" },
                { label: "SOP", value: "sop" },
                { label: "案例", value: "case" },
              ]}
            />
            <div className="knowledge-filter-row">
              <Select
                size="small"
                value={middlewareFilter}
                onChange={setMiddlewareFilter}
                options={[
                  { value: "all", label: "全部中间件" },
                  ...middlewareOptions,
                ]}
              />
              <Select
                size="small"
                value={tagFilter}
                onChange={setTagFilter}
                options={[
                  { value: "all", label: "全部标签" },
                  ...tags.map((tag) => ({ value: tag, label: tag })),
                ]}
              />
            </div>
          </div>

          {listQuery.isLoading ? (
            <LoadingState rows={6} />
          ) : listQuery.isError ? (
            <ErrorState
              title="知识库暂时不可用"
              copy="列表请求失败，检查 mock / 真实接口开关后重试。"
              onRetry={() => void listQuery.refetch()}
            />
          ) : entries.length === 0 ? (
            <EmptyState
              title="没有匹配的知识条目"
              copy={
                canWrite
                  ? "调整搜索或筛选条件，也可以新建一条 SOP。"
                  : "调整搜索或筛选条件后再试。"
              }
              action={
                canWrite ? (
                  <Button icon={<PlusOutlined />} onClick={openCreate}>
                    新建条目
                  </Button>
                ) : undefined
              }
            />
          ) : (
            <div className="knowledge-items">
              {entries.map((entry) => (
                <button
                  type="button"
                  key={entry.id}
                  className={`knowledge-item${
                    entry.id === selectedId ? " is-active" : ""
                  }`}
                  onClick={() => setSelectedId(entry.id)}
                >
                  <div className="knowledge-item-top">
                    <TypeBadge type={entry.type} />
                    {entry.status === "draft" ? (
                      <span className="knowledge-draft">DRAFT</span>
                    ) : null}
                    <span className="knowledge-item-time">
                      {relativeTime(entry.updated_at)}
                    </span>
                  </div>
                  <div className="knowledge-item-title">{entry.title}</div>
                  <div className="knowledge-item-summary">
                    {entry.snippet || entry.summary || "暂无摘要"}
                  </div>
                  <div className="knowledge-item-tags">
                    {entry.heading ? (
                      <span className="tag-chip">命中分块 {entry.heading}</span>
                    ) : null}
                    {entry.scope?.target_id ? (
                      <span className="tag-chip">
                        {targetLabel(clusterTargets, entry.scope.target_id)}
                      </span>
                    ) : entry.scope?.environment ? (
                      <span className="tag-chip">
                        环境 {entry.scope.environment}
                      </span>
                    ) : null}
                    {entry.middleware_type ? (
                      <span className="tag-chip">{entry.middleware_type}</span>
                    ) : null}
                    {entry.tags.slice(0, 3).map((tag) => (
                      <span className="tag-chip" key={tag}>
                        {tag}
                      </span>
                    ))}
                  </div>
                </button>
              ))}
            </div>
          )}
        </aside>

        <section className="surface knowledge-preview">
          {!selected ? (
            <EmptyState
              title="选择一条知识"
              copy="左侧列表会展示 SOP 与案例；选中后在这里阅读全文。"
            />
          ) : (
            <>
              <div className="knowledge-preview-head">
                <div className="knowledge-preview-title-row">
                  <TypeBadge type={selected.type} />
                  <StatusBadge status={selected.status} />
                  {selected.embedding_status === "pending" ? (
                    <span className="tag-chip">索引待更新</span>
                  ) : null}
                  {selected.embedding_status === "failed" ? (
                    <span className="tag-chip">索引失败</span>
                  ) : null}
                </div>
                <h2>{selected.title}</h2>
                <p>{selected.summary}</p>
                <div className="knowledge-preview-actions">
                  <Button
                    size="small"
                    icon={<MessageOutlined />}
                    onClick={() =>
                      openChat({
                        type: "knowledge",
                        id: selected.id,
                        label: `当前针对知识条目「${selected.title}」`,
                      })
                    }
                  >
                    问 Agent
                  </Button>
                  {canWrite ? (
                    <>
                      <Button
                        size="small"
                        icon={<EditOutlined />}
                        onClick={() => openEdit(selected)}
                      >
                        编辑
                      </Button>
                      <Button
                        size="small"
                        danger
                        icon={<DeleteOutlined />}
                        onClick={() => remove(selected)}
                      >
                        删除
                      </Button>
                    </>
                  ) : null}
                </div>
              </div>

              {selected.embedding_status === "failed" ? (
                <Alert
                  type="error"
                  showIcon
                  style={{ marginBottom: 16 }}
                  message="知识分块索引未就绪"
                  description={
                    selected.embedding_error ||
                    "嵌入服务不可用；关键词与结构化召回仍可使用。"
                  }
                />
              ) : null}

              <div className="knowledge-meta-grid">
                <div>
                  <span className="micro-label">条目 ID</span>
                  <span className="mono">{selected.id}</span>
                </div>
                <div>
                  <span className="micro-label">中间件</span>
                  <span>{selected.middleware_type ?? "通用"}</span>
                </div>
                <div>
                  <span className="micro-label">更新时间</span>
                  <span>{relativeTime(selected.updated_at)}</span>
                </div>
                <div>
                  <span className="micro-label">创建者</span>
                  <span>{selected.created_by?.display_name ?? "平台"}</span>
                </div>
                <div>
                  <span className="micro-label">集群范围</span>
                  <span>
                    {selected.scope?.target_id
                      ? targetLabel(clusterTargets, selected.scope.target_id)
                      : selected.scope?.environment
                        ? `环境 ${selected.scope.environment}`
                        : "全局"}
                  </span>
                </div>
                <div>
                  <span className="micro-label">关联故障</span>
                  {selected.incident_ref ? (
                    <Link
                      className="knowledge-link"
                      to={`/incidents/${selected.incident_ref}`}
                    >
                      <LinkOutlined />
                      <span className="mono">{selected.incident_ref}</span>
                    </Link>
                  ) : (
                    <span className="quiet">—</span>
                  )}
                </div>
                <div>
                  <span className="micro-label">规则引用</span>
                  <span className="mono">
                    {selected.referenced_by_rule_ids?.join(", ") || "—"}
                  </span>
                </div>
                <div>
                  <span className="micro-label">知识分块</span>
                  <span>
                    {selected.chunks?.length
                      ? `${selected.chunks.length} 块 · ${selected.embedding_status}`
                      : "未分块"}
                  </span>
                </div>
              </div>

              <div className="knowledge-tags-line">
                <TagsOutlined />
                {selected.tags.length ? (
                  selected.tags.map((tag) => (
                    <span className="tag-chip" key={tag}>
                      {tag}
                    </span>
                  ))
                ) : (
                  <span className="quiet">无标签</span>
                )}
              </div>

              <article className="kb-markdown">
                <ReactMarkdown remarkPlugins={[remarkGfm]}>
                  {selected.body}
                </ReactMarkdown>
              </article>

              <div className="knowledge-footnote">
                <FileTextOutlined />
                最后更新于 {exactTime(selected.updated_at)}
              </div>
            </>
          )}
        </section>
      </div>

      <Drawer
        title={
          <div className="drawer-title">
            <FileTextOutlined />
            <span>{editing ? "编辑知识条目" : "新建知识条目"}</span>
          </div>
        }
        width={760}
        open={editorOpen}
        onClose={() => setEditorOpen(false)}
        forceRender
        footer={
          <div className="knowledge-editor-footer">
            <span>保存后索引状态会回到 pending，检索会使用上一版本直到重建完成。</span>
            <div>
              <Button onClick={() => setEditorOpen(false)}>取消</Button>
              <Button
                type="primary"
                loading={saving}
                onClick={() => form.submit()}
              >
                保存
              </Button>
            </div>
          </div>
        }
      >
        <Form<EditorValues>
          form={form}
          layout="vertical"
          requiredMark={false}
          onFinish={(values) => void save(values)}
          initialValues={{
            type: "sop",
            status: "draft",
            tags: [],
            body: defaultBody,
          }}
        >
          <div className="knowledge-editor-top">
            <Form.Item
              name="type"
              label="类型"
              rules={[{ required: true }]}
            >
              <Segmented
                options={[
                  { value: "sop", label: "SOP" },
                  { value: "case", label: "案例" },
                ]}
              />
            </Form.Item>
            <Form.Item
              name="status"
              label="状态"
              rules={[{ required: true }]}
            >
              <Segmented
                options={[
                  { value: "draft", label: "草稿" },
                  { value: "published", label: "已发布" },
                ]}
              />
            </Form.Item>
          </div>
          <Form.Item
            name="title"
            label="标题"
            rules={[{ required: true, message: "请输入标题" }]}
          >
            <Input placeholder="例如：Kafka 消费延迟排查 SOP" />
          </Form.Item>
          <Form.Item name="summary" label="摘要">
            <Input.TextArea
              rows={2}
              placeholder="一句话说明适用场景与核心判断"
            />
          </Form.Item>
          <div className="knowledge-editor-meta">
            <Form.Item name="middleware_type" label="中间件类型">
              <Select
                allowClear
                placeholder="通用"
                options={middlewareOptions}
              />
            </Form.Item>
            <Form.Item name="incident_ref" label="关联故障 ID">
              <Input placeholder="inc-20261208-0042" />
            </Form.Item>
          </div>
          <div className="knowledge-editor-meta">
            <Form.Item
              name="scope_target_id"
              label="集群范围"
              extra="留空表示全局；选择后仅该集群的会话会检索到本条。"
            >
              <Select
                allowClear
                showSearch
                optionFilterProp="label"
                placeholder="全局"
                loading={targetsQuery.isLoading}
                options={clusterTargets.map((target) => ({
                  value: target.id,
                  label: `${target.name}（${target.id}）`,
                }))}
              />
            </Form.Item>
            <Form.Item
              name="scope_environment"
              label="环境标签"
              extra="与集群范围同时填写时两者都需匹配。"
            >
              <Input placeholder="例如 prod / staging" />
            </Form.Item>
          </div>
          <Form.Item name="tags" label="标签">
            <Select
              mode="tags"
              placeholder="输入后回车，例如 crashloop"
              tokenSeparators={[",", "，"]}
            />
          </Form.Item>
          <Tabs
            className="knowledge-editor-tabs"
            items={[
              {
                key: "edit",
                label: "Markdown 编辑",
                children: (
                  <Form.Item
                    name="body"
                    rules={[{ required: true, message: "请输入正文" }]}
                  >
                    <Input.TextArea
                      className="knowledge-editor-textarea"
                      autoSize={{ minRows: 18, maxRows: 30 }}
                      placeholder="# 标题"
                    />
                  </Form.Item>
                ),
              },
              {
                key: "preview",
                label: "预览",
                children: (
                  <article className="kb-markdown knowledge-editor-preview">
                    <ReactMarkdown remarkPlugins={[remarkGfm]}>
                      {currentBody || "*正文为空*"}
                    </ReactMarkdown>
                  </article>
                ),
              },
            ]}
          />
        </Form>
      </Drawer>
    </div>
  );
}
