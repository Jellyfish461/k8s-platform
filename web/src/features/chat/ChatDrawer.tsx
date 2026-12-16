import { Sender } from "@ant-design/x";
import {
  ArrowRightOutlined,
  ClockCircleOutlined,
  LoadingOutlined,
  PlusOutlined,
  RobotOutlined,
  SendOutlined,
  StopOutlined,
} from "@ant-design/icons";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Button,
  Drawer,
  Input,
  Select,
  Spin,
  Tooltip,
  message as antdMessage,
} from "antd";
import { useEffect, useMemo, useRef, useState } from "react";
import ReactMarkdown from "react-markdown";
import { Link, useLocation } from "react-router-dom";
import remarkGfm from "remark-gfm";

import { api } from "@/api/endpoints";
import type { Message, PageContext, ToolCallStatus } from "@/api/types";
import { hasRole, useAuth } from "@/auth/AuthProvider";
import { HelpHint } from "@/components/Primitives";
import { ToolCallCard, toolCallToCard } from "@/components/ToolCallCard";
import { relativeTime } from "@/components/Primitives";
import { useChatUi, type ChatPageContext } from "@/features/chat/ChatContext";
import { useAgentRun } from "@/features/chat/useAgentRun";

function toPageContext(
  context: ChatPageContext,
  route: string,
): PageContext {
  const pageTitle =
    context.type === "incident"
      ? "故障详情"
      : context.type === "target"
        ? "目标管理"
        : context.type === "inspection"
          ? "巡检报告"
          : context.type === "knowledge"
            ? "知识库"
            : "全局工作台";
  return {
    route,
    page_title: pageTitle,
    incident_id: context.type === "incident" ? context.id : undefined,
    target_id: context.type === "target" ? context.id : undefined,
    summary: context.label,
  };
}

function phaseLabel(phase: string): string {
  switch (phase) {
    case "starting":
      return "正在连接 Agent";
    case "running":
      return "Agent 正在排查";
    case "completed":
      return "本轮完成";
    case "aborted":
      return "已中止";
    case "failed":
      return "运行失败";
    default:
      return "待命";
  }
}

function liveToolStatus(
  current: ToolCallStatus,
  operationStatus: string,
): ToolCallStatus {
  switch (operationStatus) {
    case "executing":
      return "executing";
    case "succeeded":
      return "succeeded";
    case "failed":
      return "failed";
    case "rejected":
      return "rejected";
    default:
      return current;
  }
}

function MessageView({
  message,
  userName,
  linkOperations,
}: {
  message: Message;
  userName: string;
  linkOperations: boolean;
}) {
  const cards = useMemo(() => {
    const list = message.tool_calls?.map(toolCallToCard) ?? [];
    if (message.tool_call) list.push(toolCallToCard(message.tool_call));
    return list;
  }, [message]);

  const waitingId = useMemo(
    () =>
      cards.find((card) => card.operationId && card.status === "waiting_approval")
        ?.operationId,
    [cards],
  );
  const operationQuery = useQuery({
    queryKey: ["operation", waitingId],
    queryFn: () => api.getOperation(waitingId!),
    enabled: Boolean(waitingId && linkOperations),
    refetchInterval: 3_000,
  });
  const operation = waitingId ? operationQuery.data : undefined;
  const cardsWithLiveStatus = useMemo(
    () =>
      cards.map((card) =>
        operation && card.operationId === operation.id
          ? {
              ...card,
              status: liveToolStatus(card.status, operation.status),
              summary: operation.result?.summary ?? card.summary,
              error: operation.result?.error ?? card.error,
            }
          : card,
      ),
    [cards, operation],
  );

  const isUser = message.role === "user";
  return (
    <div className="chat-message" data-role={message.role}>
      <div className="chat-message-head">
        <strong>{isUser ? userName : "Agent"}</strong>
        <span>{relativeTime(message.created_at)}</span>
        {message.run_id ? <span className="mono">{message.run_id}</span> : null}
      </div>
      <div className="chat-message-body">
        {isUser ? (
          message.content
        ) : (
          <ReactMarkdown
            remarkPlugins={[remarkGfm]}
            components={{
              a: ({ href, children }) =>
                href?.startsWith("/") ? (
                  <Link to={href}>{children}</Link>
                ) : (
                  <a href={href} target="_blank" rel="noreferrer">
                    {children}
                  </a>
                ),
            }}
          >
            {message.content}
          </ReactMarkdown>
        )}
      </div>
      {cards.length ? (
        <div className="chat-message-tools">
          {cardsWithLiveStatus.map((call) => (
            <ToolCallCard
              key={call.id}
              call={call}
              compact
              linkOperations={linkOperations}
            />
          ))}
        </div>
      ) : null}
    </div>
  );
}

export function ChatDrawer() {
  const { open, context, closeChat } = useChatUi();
  const { user } = useAuth();
  const queryClient = useQueryClient();
  const location = useLocation();
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [newMode, setNewMode] = useState(false);
  const [input, setInput] = useState("");
  const [scopeTargetId, setScopeTargetId] = useState("");
  const [scopeNamespace, setScopeNamespace] = useState("");
  const [scopeExplicit, setScopeExplicit] = useState(false);
  const streamRef = useRef<HTMLDivElement | null>(null);
  const pageKey = `${context.type}:${context.id ?? ""}`;
  const pageKeyRef = useRef(pageKey);
  const canApprove = hasRole(user, ["admin", "approver"]);
  const canWrite = Boolean(user && user.role !== "viewer");

  const conversations = useQuery({
    queryKey: ["conversations"],
    queryFn: () => api.listConversations(),
    enabled: open && Boolean(user),
    staleTime: 5_000,
  });

  const targets = useQuery({
    queryKey: ["targets", "chat-scope"],
    queryFn: () => api.listTargets({ page: 1, page_size: 100 }),
    enabled: open && Boolean(user),
    staleTime: 60_000,
  });

  const targetNames = useMemo(() => {
    const names = new Map<string, string>();
    for (const target of targets.data?.items ?? []) {
      names.set(target.id, target.name);
    }
    return names;
  }, [targets.data]);

  const clusterTargets = useMemo(
    () =>
      (targets.data?.items ?? []).filter((target) => target.kind === "cluster"),
    [targets.data],
  );

  const messages = useQuery({
    queryKey: ["messages", selectedId],
    queryFn: () => api.listConversationMessages(selectedId!),
    enabled: open && Boolean(selectedId),
    staleTime: 0,
  });

  const sortedConversations = useMemo(() => {
    const items = (conversations.data?.items ?? []).filter(
      (item) => item.mode === "chat",
    );
    return [...items].sort((a, b) => {
      const left = a.last_message_at ?? a.updated_at;
      const right = b.last_message_at ?? b.updated_at;
      return right.localeCompare(left);
    });
  }, [conversations.data]);

  const selectedConversation =
    sortedConversations.find((item) => item.id === selectedId) ?? null;

  const handleCompleted = () => {
    void queryClient.invalidateQueries({ queryKey: ["conversations"] });
    if (selectedId) {
      void queryClient.invalidateQueries({
        queryKey: ["messages", selectedId],
      });
    }
  };

  const run = useAgentRun({
    onCompleted: handleCompleted,
  });

  useEffect(() => {
    if (!open || selectedId || newMode) return;
    if (!sortedConversations.length) return;
    const first = sortedConversations[0];
    setSelectedId(first.id);
    if (context.type === "target" && context.id) {
      setScopeTargetId(context.id);
      setScopeNamespace("");
    } else {
      setScopeTargetId(first.scope?.target_id ?? "");
      setScopeNamespace(first.scope?.namespace ?? "");
    }
    setScopeExplicit(false);
  }, [open, selectedId, newMode, sortedConversations, context.type, context.id]);

  useEffect(() => {
    if (!open) return;
    if (pageKeyRef.current === pageKey) return;
    pageKeyRef.current = pageKey;
    setScopeExplicit(false);
    if (context.type === "target" && context.id) {
      setScopeTargetId(context.id);
      setScopeNamespace("");
      return;
    }
    setScopeTargetId(selectedConversation?.scope?.target_id ?? "");
    setScopeNamespace(selectedConversation?.scope?.namespace ?? "");
  }, [
    open,
    pageKey,
    context.type,
    context.id,
    selectedConversation,
  ]);

  useEffect(() => {
    if (!open) return;
    const element = streamRef.current;
    if (!element) return;
    element.scrollTo({ top: element.scrollHeight, behavior: "smooth" });
  }, [
    open,
    messages.data?.items.length,
    run.text.length,
    run.tools.length,
    run.phase,
  ]);

  useEffect(() => {
    if (run.phase !== "completed" && run.phase !== "aborted") return;
    void queryClient.invalidateQueries({ queryKey: ["conversations"] });
    if (selectedId) {
      void queryClient.invalidateQueries({
        queryKey: ["messages", selectedId],
      });
    }
  }, [run.phase, selectedId, queryClient]);

  const persisted = Boolean(
    run.message &&
      messages.data?.items.some((item) => item.id === run.message?.id),
  );
  const abortedPersisted = Boolean(
    run.phase === "aborted" &&
      run.run &&
      messages.data?.items.some(
        (item) => item.run_id === run.run?.id && item.status === "aborted",
      ),
  );

  useEffect(() => {
    if (run.phase !== "completed" || !persisted) return;
    const timer = window.setTimeout(() => run.reset(), 260);
    return () => window.clearTimeout(timer);
  }, [persisted, run.phase, run.reset]);

  useEffect(() => {
    if (run.phase !== "aborted" || !abortedPersisted) return;
    const timer = window.setTimeout(() => run.reset(), 260);
    return () => window.clearTimeout(timer);
  }, [abortedPersisted, run.phase, run.reset]);

  const selectConversation = (id: string) => {
    if (run.running) return;
    setSelectedId(id);
    setNewMode(false);
    const conversation = sortedConversations.find((item) => item.id === id);
    if (context.type === "target" && context.id) {
      setScopeTargetId(context.id);
      setScopeNamespace("");
    } else {
      setScopeTargetId(conversation?.scope?.target_id ?? "");
      setScopeNamespace(conversation?.scope?.namespace ?? "");
    }
    setScopeExplicit(false);
    run.reset();
  };

  const startNewConversation = () => {
    if (run.running) return;
    setSelectedId(null);
    setNewMode(true);
    setScopeTargetId(context.type === "target" ? context.id ?? "" : "");
    setScopeNamespace("");
    setScopeExplicit(false);
    run.reset();
  };

  const send = async (value: string) => {
    const prompt = value.trim();
    if (!prompt || run.running || !user) return;
    setInput("");
    try {
      const namespace = scopeNamespace.trim();
      const scope =
        scopeExplicit && (scopeTargetId || namespace)
          ? {
              target_id: scopeTargetId || undefined,
              namespace: namespace || undefined,
            }
          : undefined;
      const pageContext = toPageContext(context, location.pathname);
      let incidentID = context.type === "incident" ? context.id : undefined;
      if (scopeExplicit) {
        pageContext.target_id = scopeTargetId || undefined;
        pageContext.incident_id = undefined;
        incidentID = undefined;
      }
      const started = await run.start({
        conversation_id: selectedId ?? undefined,
        mode: "chat",
        prompt,
        scope,
        page_context: pageContext,
        incident_id: incidentID,
      });
      if (!selectedId) {
        setSelectedId(started.conversation_id);
        setNewMode(false);
      }
      await queryClient.invalidateQueries({ queryKey: ["conversations"] });
      await queryClient.invalidateQueries({
        queryKey: ["messages", started.conversation_id],
      });
    } catch (error) {
      setInput(prompt);
      antdMessage.error(
        error instanceof Error ? error.message : "Agent 会话启动失败",
      );
    }
  };

  const suggestions = useMemo(() => {
    if (context.type === "incident") {
      return [
        "解释这个故障的根因，并列出证据",
        "哪些信号被拓扑抑制了？为什么？",
        canWrite ? "给出最小可逆的处置，并说明风险" : "给出只读排查建议",
        canWrite ? "回滚 checkout-api 到 revision 41" : null,
      ].filter(Boolean) as string[];
    }
    if (context.type === "target") {
      return [
        "这个目标当前健康吗？",
        "解释最近一次异常检查项",
        "建议先看哪些指标？",
      ];
    }
    const base = [
      "现在有哪些未关闭的故障？",
      "Redis 当前状态怎么样？",
      "解释 checkout-api 的 CrashLoopBackOff",
    ];
    if (canWrite) base.push("回滚 checkout-api 到 revision 41");
    return base;
  }, [context.type, canWrite]);

  const emptyMessages = !messages.isLoading && !messages.data?.items.length;

  return (
    <Drawer
      open={open}
      onClose={closeChat}
      width={640}
      className="chat-drawer"
      title={
        <div className="chat-drawer-head">
          <span className="chat-agent-mark">
            <RobotOutlined />
          </span>
          <span className="chat-drawer-copy">
            <strong>Agent 会话</strong>
          </span>
          <HelpHint title="Agent 会话">
            优先调用只读工具读取故障与信号；任何写入都会变成待审批操作，不会直接执行。
          </HelpHint>
          <span className="status-pill" data-tone="info">
            pi runtime
          </span>
        </div>
      }
    >
      <div className="chat-shell">
        <aside className="chat-conversations">
          <div className="chat-conversations-head">
            <span>会话</span>
            <Tooltip title="新建会话">
              <Button
                size="small"
                type="text"
                icon={<PlusOutlined />}
                onClick={startNewConversation}
                disabled={run.running}
              />
            </Tooltip>
          </div>
          <div className="chat-conversation-list">
            {conversations.isLoading ? (
              <div className="chat-list-state">
                <Spin size="small" />
              </div>
            ) : conversations.isError ? (
              <div className="chat-list-state">
                <span>会话加载失败</span>
                <Button
                  size="small"
                  type="link"
                  onClick={() => void conversations.refetch()}
                >
                  重试
                </Button>
              </div>
            ) : sortedConversations.length ? (
              sortedConversations.map((conversation) => (
                <button
                  key={conversation.id}
                  type="button"
                  className={`chat-conv-item${
                    selectedId === conversation.id ? " is-active" : ""
                  }`}
                  onClick={() => selectConversation(conversation.id)}
                  disabled={run.running}
                >
                  <span className="chat-conv-title">{conversation.title}</span>
                  <span className="chat-conv-scope">
                    {conversation.scope?.target_id
                      ? `目标 ${
                          targetNames.get(conversation.scope.target_id) ??
                          conversation.scope.target_id
                        }`
                      : "全局"}
                    {conversation.scope?.namespace
                      ? ` / ${conversation.scope.namespace}`
                      : ""}
                  </span>
                  <span className="chat-conv-meta">
                    <span>{conversation.message_count} 条</span>
                    <span>
                      {relativeTime(
                        conversation.last_message_at ?? conversation.updated_at,
                      )}
                    </span>
                  </span>
                </button>
              ))
            ) : (
              <div className="chat-list-empty">
                还没有会话。
                <br />
                直接在右侧提问即可创建。
              </div>
            )}
          </div>
          <div className="chat-conversations-foot">
            <span className="dot dot--live" />
            <span>{user?.display_name} · 会话按用户隔离</span>
          </div>
        </aside>

        <section className="chat-main">
          {context.type !== "none" ? (
            <div className="chat-context-bar">
              <RobotOutlined />
              <strong>页面上下文</strong>
              <span>{context.label}</span>
              <Link to={location.pathname} className="chat-context-open">
                查看页面 <ArrowRightOutlined />
              </Link>
            </div>
          ) : (
            <div className="chat-context-bar chat-context-bar--global">
              <RobotOutlined />
              <strong>全局工作台</strong>
              <span>未绑定具体故障；提问时可引用编号</span>
            </div>
          )}

          <div className="chat-scope-bar">
            <span className="chat-scope-label">会话作用域</span>
            <Select
              size="small"
              allowClear
              showSearch
              optionFilterProp="label"
              value={scopeTargetId || undefined}
              placeholder="自动选择集群"
              disabled={run.running}
              onChange={(value) => {
                setScopeTargetId(value ?? "");
                setScopeExplicit(true);
              }}
              options={clusterTargets.map((target) => ({
                value: target.id,
                label: target.name,
              }))}
              style={{ minWidth: 170 }}
            />
            <Input
              size="small"
              allowClear
              value={scopeNamespace}
              disabled={run.running}
              placeholder="namespace（可选）"
              onChange={(event) => {
                setScopeNamespace(event.target.value);
                setScopeExplicit(true);
              }}
              style={{ width: 170 }}
            />
            <span className="chat-scope-hint">切换后下一轮生效</span>
          </div>

          <div className="chat-stream" ref={streamRef}>
            {messages.isLoading && !run.running ? (
              <div className="chat-loading">
                <Spin size="small" />
                <span>正在读取会话</span>
              </div>
            ) : null}

            {selectedConversation?.page_context?.summary &&
            !emptyMessages ? (
              <div className="chat-history-context">
                <ClockCircleOutlined />
                <span>
                  会话创建于 {selectedConversation.created_at.slice(0, 10)} ·
                  「{selectedConversation.page_context.summary}」
                </span>
              </div>
            ) : null}

            {messages.data?.items.map((item) => (
              <MessageView
                key={item.id}
                message={item}
                userName={user?.display_name ?? "我"}
                linkOperations={canApprove}
              />
            ))}

            {run.phase !== "idle" ? (
              <div className="chat-message" data-role="assistant">
                <div className="chat-message-head">
                  <strong>Agent</strong>
                  <span>
                    {run.phase === "running" || run.phase === "starting" ? (
                      <span className="chat-live-dot" />
                    ) : null}
                    {phaseLabel(run.phase)}
                  </span>
                  {run.run ? (
                    <span className="mono">{run.run.id}</span>
                  ) : null}
                </div>
                <div className="chat-message-body">
                  {run.text ? (
                    <ReactMarkdown remarkPlugins={[remarkGfm]}>
                      {run.text}
                    </ReactMarkdown>
                  ) : run.phase === "failed" ? (
                    <span className="text-critical">
                      {run.error ?? "Agent 运行失败"}
                    </span>
                  ) : (
                    <span className="chat-thinking">
                      <LoadingOutlined spin />
                      {run.statusMessage ?? "正在读取上下文与工具结果…"}
                    </span>
                  )}
                </div>
                {run.tools.length ? (
                  <div className="chat-message-tools">
                    {run.tools.map((call) => (
                      <ToolCallCard
                        key={call.id}
                        call={call}
                        linkOperations={canApprove}
                      />
                    ))}
                  </div>
                ) : null}
                {run.phase === "running" || run.phase === "starting" ? (
                  <div className="chat-run-actions">
                    <span className="chat-run-status">
                      <LoadingOutlined spin />
                      {run.statusMessage ?? "工具调用中"}
                    </span>
                    {run.run ? (
                      <button
                        type="button"
                        className="chat-abort"
                        onClick={() => void run.abort()}
                      >
                        <StopOutlined />
                        中止
                      </button>
                    ) : null}
                  </div>
                ) : null}
                {run.phase === "aborted" ? (
                  <div className="chat-run-status">
                    <StopOutlined />
                    {run.statusMessage ?? "运行已中止"}
                  </div>
                ) : null}
                {run.diagnosis ? (
                  <div className="chat-diagnosis-link">
                    <Link to={`/incidents/${run.diagnosis.incident_id}`}>
                      Agent 诊断已写回故障 #{run.diagnosis.incident_id}{" "}
                      <ArrowRightOutlined />
                    </Link>
                  </div>
                ) : null}
              </div>
            ) : null}

            {!messages.isLoading &&
            emptyMessages &&
            run.phase === "idle" ? (
              <div className="chat-empty">
                <div className="chat-empty-mark">
                  <RobotOutlined />
                </div>
                <div className="chat-empty-title">把排障问题交给 Agent</div>
                <div className="chat-empty-copy">
                  它会先读故障与信号，再按需调用只读工具。任何写入都会变成待审批操作，
                  不会直接执行。
                </div>
                <div className="chat-suggestions">
                  {suggestions.map((suggestion) => (
                    <button
                      key={suggestion}
                      type="button"
                      className="chat-suggestion"
                      onClick={() => void send(suggestion)}
                    >
                      {suggestion}
                    </button>
                  ))}
                </div>
              </div>
            ) : null}

            {messages.isError ? (
              <div className="chat-error">
                <span>消息暂时不可用。</span>
                <Button
                  size="small"
                  type="link"
                  onClick={() => void messages.refetch()}
                >
                  重新加载
                </Button>
              </div>
            ) : null}
          </div>

          <div className="chat-composer">
            <Sender
              rootClassName="chat-sender"
              value={input}
              onChange={(value) => setInput(value)}
              onSubmit={(value) => void send(value)}
              loading={run.running}
              onCancel={() => void run.abort()}
              placeholder={
                context.type === "incident"
                  ? `针对 ${context.id ?? "当前故障"} 提问…`
                  : "问 Agent：现在有哪些故障？解释一下这个诊断…"
              }
              autoSize={{ minRows: 2, maxRows: 5 }}
              submitType="enter"
              footer={
                <div className="chat-composer-note">
                  Enter 发送 · Shift+Enter 换行 · 写操作一律进入审批
                </div>
              }
            />
            {!messages.data?.items.length && input ? (
              <button
                type="button"
                className="chat-send-inline"
                onClick={() => void send(input)}
              >
                <SendOutlined /> 发送
              </button>
            ) : null}
          </div>
        </section>
      </div>
    </Drawer>
  );
}
