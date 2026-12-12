import type {
  AgentRun,
  CreateRunRequest,
  Diagnosis,
  Message,
  RunEvent,
  ToolCall,
  ToolCallStatus,
} from "@/api/types";
import {
  demoConversations,
  demoDiagnoses,
  demoMainIncidentId,
  demoMessages,
  nextId,
} from "@/api/mock/data";

interface StreamOptions {
  run: AgentRun;
  request: CreateRunRequest;
  onEvent: (event: RunEvent) => void;
  onDone?: () => void;
}

let seq = 0;
const at = () => new Date().toISOString();

function event<T extends RunEvent["type"]>(
  type: T,
  data: Extract<RunEvent, { type: T }>["data"],
  runId: string,
): Extract<RunEvent, { type: T }> {
  return {
    run_id: runId,
    seq: ++seq,
    at: at(),
    type,
    data,
  } as Extract<RunEvent, { type: T }>;
}

function buildDiagnosis(incidentId: string): Diagnosis {
  return {
    id: nextId("diag-agent"),
    incident_id: incidentId,
    source: "agent",
    summary:
      "容器启动时读取 PAYMENT_GATEWAY_URL 失败，revision 42 引用了尚未同步的 ConfigMap。建议回滚到 revision 41，再修复配置后重新发布。",
    root_causes: [
      {
        cause: "Deployment revision 42 的 envFrom 指向不存在的 ConfigMap",
        confidence: 0.91,
        evidence: [
          {
            kind: "log",
            summary:
              "容器日志：panic: required environment variable PAYMENT_GATEWAY_URL is empty",
            ref: "query_logs",
            observed_at: at(),
          },
          {
            kind: "resource",
            summary:
              "Deployment 最近变更新增 configMapRef=payment-gateway-config",
            ref: "describe_resource",
            observed_at: at(),
          },
        ],
      },
    ],
    steps: [
      {
        order: 1,
        title: "读取故障与规则诊断",
        detail: "聚合 4 条信号和已有规则诊断。",
        tool: "get_incident",
        status: "completed",
        started_at: at(),
        finished_at: at(),
      },
      {
        order: 2,
        title: "检索 crash 前日志",
        detail: "定位到 PAYMENT_GATEWAY_URL 缺失导致的 panic。",
        tool: "query_logs",
        status: "completed",
        started_at: at(),
        finished_at: at(),
      },
      {
        order: 3,
        title: "核对 Deployment 配置",
        detail: "确认 revision 42 新增了未同步的 ConfigMap 引用。",
        tool: "describe_resource",
        status: "completed",
        started_at: at(),
        finished_at: at(),
      },
    ],
    remediation: [
      {
        id: nextId("rem"),
        title: "回滚 checkout-api 到 revision 41",
        description: "回滚到上一稳定版本，待恢复后再修复并重新发布配置。",
        tool: "rollback_workload",
        params: {
          namespace: "business",
          workload: "checkout-api",
          revision: 41,
        },
        risk: "high_risk",
        requires_approval: true,
        status: "proposed",
      },
    ],
    kb_refs: ["kb-sop-crashloop"],
    model: "deepseek-chat",
    run_id: "",
    created_at: at(),
  };
}

export function streamMockRun({
  run,
  request,
  onEvent,
  onDone,
}: StreamOptions): () => void {
  seq = 0;
  const timers: number[] = [];
  let cancelled = false;
  let messageContent = "";
  const toolCalls: ToolCall[] = [];
  const messageId = nextId("msg");
  const diagnosis =
    request.mode === "diagnose" && request.incident_id
      ? buildDiagnosis(request.incident_id)
      : undefined;

  const schedule = (delayMs: number, callback: () => void) => {
    const timer = window.setTimeout(() => {
      if (!cancelled) callback();
    }, delayMs);
    timers.push(timer);
  };

  schedule(120, () => {
    onEvent(event("run.status", { status: "running", message: "正在读取故障上下文" }, run.id));
  });

  const tool = (
    delayMs: number,
    toolCallId: string,
    toolName: string,
    params: Record<string, unknown>,
    status: ToolCallStatus,
    summary: string,
    operationId?: string,
  ) => {
    schedule(delayMs, () => {
      toolCalls.push({
        id: toolCallId,
        tool: toolName,
        args: params,
        status: "running",
        risk: status === "waiting_approval" ? "high_risk" : "read",
        requires_approval: status === "waiting_approval",
        started_at: at(),
      });
      onEvent(
        event(
          "tool.started",
          {
            tool_call_id: toolCallId,
            tool: toolName,
            params,
            status: "running",
            risk: status === "waiting_approval" ? "high_risk" : "read",
            requires_approval: status === "waiting_approval",
          },
          run.id,
        ),
      );
    });
    schedule(delayMs + 520, () => {
      const recorded = toolCalls.find((call) => call.id === toolCallId);
      if (recorded) {
        recorded.status = status;
        recorded.result_summary = summary;
        recorded.operation_id = operationId;
        recorded.finished_at = at();
      }
      onEvent(
        event(
          "tool.finished",
          {
            tool_call_id: toolCallId,
            tool: toolName,
            params,
            status,
            summary,
            ...(operationId ? { operation_id: operationId } : {}),
            requires_approval: status === "waiting_approval",
          },
          run.id,
        ),
      );
    });
  };

  tool(
    520,
    "tc-live-1",
    "get_incident",
    { incident_id: request.incident_id ?? demoMainIncidentId },
    "executed",
    "返回 4 条信号、2 条诊断与 1 条待审批操作",
  );

  if (request.mode === "diagnose") {
    tool(
      1450,
      "tc-live-2",
      "query_logs",
      { namespace: "business", pod: "checkout-api-*", window: "30m" },
      "executed",
      "检索 4 行 panic 日志：PAYMENT_GATEWAY_URL 为空",
    );
    tool(
      2450,
      "tc-live-3",
      "describe_resource",
      { kind: "deployment", namespace: "business", name: "checkout-api" },
      "executed",
      "revision 42 新增 envFrom.configMapRef=payment-gateway-config",
    );
  } else {
    const wantsWrite = /回滚|处置|恢复|重启|删除/.test(request.prompt);
    if (wantsWrite) {
      tool(
        1550,
        "tc-live-write",
        "rollback_workload",
        { namespace: "business", workload: "checkout-api", revision: 41 },
        "waiting_approval",
        "已创建待审批操作 op-20261208-0118",
        "op-20261208-0118",
      );
    }
  }

  const chunks =
    request.mode === "diagnose"
      ? [
          "已完成只读排查。",
          "容器在启动阶段 panic，原因是 revision 42 新增的环境变量没有对应 ConfigMap。",
          "这解释了 43 分钟内 12 次重启。",
          "最小可逆恢复是回滚到 revision 41；修复配置后再重新发布。",
        ]
      : /回滚|处置|恢复/.test(request.prompt)
        ? [
            "可以回滚，但我不会直接执行。",
            "已创建一个高危操作并送到审批队列，",
            "操作编号是 op-20261208-0118。",
            "审批通过后执行器会完成回滚，并同步聊天卡片。",
          ]
        : [
            "当前最需要关注的是 checkout-api 的 CrashLoop。",
            "根因候选指向 revision 42 的 ConfigMap 引用缺失；",
            "规则诊断与 Agent 诊断结论一致。",
            "另有一条 NodeNotReady 下游告警已被拓扑抑制。",
          ];

  const start = request.mode === "diagnose" ? 3100 : 2200;
  chunks.forEach((chunk, index) => {
    schedule(start + index * 300, () => {
      messageContent += chunk;
      onEvent(
        event(
          "message.delta",
          { message_id: messageId, delta: chunk },
          run.id,
        ),
      );
    });
  });

  if (diagnosis) {
    diagnosis.run_id = run.id;
    schedule(4550, () => {
      demoDiagnoses.push(diagnosis);
    });
  }

  schedule(4750, () => {
    const message: Message = {
      id: messageId,
      conversation_id: run.conversation_id,
      role: "assistant",
      content: messageContent || "已完成诊断。",
      status: "complete",
      created_at: at(),
      run_id: run.id,
      diagnosis_id: diagnosis?.id,
      tool_calls: toolCalls.length ? toolCalls : undefined,
    };
    demoMessages[run.conversation_id] = [
      ...(demoMessages[run.conversation_id] ?? []),
      message,
    ];
    const conversation = demoConversations.find(
      (item) => item.id === run.conversation_id,
    );
    if (conversation) {
      conversation.message_count += 1;
      conversation.active_run_id = undefined;
      conversation.last_message_at = at();
      conversation.updated_at = at();
    }
    run.status = "completed";
    run.finished_at = at();
    run.tool_call_count = toolCalls.length;
    if (diagnosis) run.diagnosis_id = diagnosis.id;
    onEvent(
      event(
        "run.completed",
        {
          message,
          diagnosis,
          summary: diagnosis ? "Agent 诊断已写回故障" : "回复完成",
        },
        run.id,
      ),
    );
    onDone?.();
  });

  return () => {
    cancelled = true;
    for (const timer of timers) window.clearTimeout(timer);
  };
}
