import {
  AlertOutlined,
  AuditOutlined,
  BookOutlined,
  CheckCircleOutlined,
  ClusterOutlined,
  CompassOutlined,
  MessageOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
} from "@ant-design/icons";
import { Alert, Button } from "antd";
import { Link, useSearchParams } from "react-router-dom";

import { protectedNamespaces } from "@/api/generated/operations";
import { useAuth } from "@/auth/AuthProvider";
import { PageHead, StatusPill } from "@/components/Primitives";

const steps = [
  {
    index: "01",
    title: "确认目标与连接",
    copy: "先确认业务集群目标在线，再检查 Prometheus、Loki 与中间件目标是否可读。",
    action: "打开目标管理",
    to: "/targets",
    icon: <ClusterOutlined />,
  },
  {
    index: "02",
    title: "接入告警与事件",
    copy: "Alertmanager webhook 与 Kubernetes Warning 事件会进入收敛管道，重复信号自动合并。",
    action: "查看故障列表",
    to: "/incidents",
    icon: <AlertOutlined />,
  },
  {
    index: "03",
    title: "阅读规则诊断",
    copy: "每条故障至少有一条规则诊断；零命中时也会给出“原因未知 + 通用步骤”。",
    action: "打开一个故障",
    to: "/incidents",
    icon: <BookOutlined />,
  },
  {
    index: "04",
    title: "按需使用 Agent",
    copy: "在故障页点“一键诊断”或打开全局聊天。Agent 只读工具会留下操作审计。",
    action: "了解 Agent 能力",
    to: "/incidents",
    icon: <MessageOutlined />,
  },
  {
    index: "05",
    title: "审批与可控自治",
    copy: "写入默认进入审批；审批者不能批准自己发起的操作。低风险白名单自动执行默认关闭。",
    action: "查看审批队列",
    to: "/approvals",
    icon: <AuditOutlined />,
  },
];

const roleNotes = {
  admin: {
    title: "管理员",
    copy: "维护目标、成员与自治设置，也可以审批和执行操作。",
    icon: <SettingOutlined />,
  },
  approver: {
    title: "审批者",
    copy: "处理高风险操作审批；不能审批自己发起的操作。",
    icon: <AuditOutlined />,
  },
  viewer: {
    title: "只读",
    copy: "查看故障、巡检、知识库与 Agent 对话，不进入审批与设置。",
    icon: <CompassOutlined />,
  },
} as const;

export function GuidePage() {
  const { user } = useAuth();
  const [params] = useSearchParams();
  const welcome = params.get("welcome") === "1";
  const role = user?.role ?? "viewer";
  const roleNote = roleNotes[role];

  return (
    <div className="guide-page">
      <PageHead
        kicker="GETTING STARTED / 使用指南"
        title="从第一条信号开始"
        description="按顺序完成下面五步，即可从接入信号走到一次受审批保护的处置。"
        actions={<StatusPill tone="info">当前角色：{roleNote.title}</StatusPill>}
      />

      {welcome ? (
        <Alert
          className="guide-welcome"
          type="success"
          showIcon
          icon={<CheckCircleOutlined />}
          message="账号已创建，平台初始化完成"
          description="你现在是平台管理员。建议先确认目标连接，再在设置页创建值班同学账号并分配审批者角色。"
          closable
        />
      ) : null}

      <section className="surface guide-intro">
        <div>
          <span className="guide-intro-kicker">SIGNAL → INCIDENT → ACTION</span>
          <h2>平台不是告警看板，而是排障与处置的工作台</h2>
          <p>
            告警、事件和巡检发现先收敛成故障；规则诊断与 Agent 诊断并列展示；
            所有写入都经过护栏与审批。你不需要先理解全部配置，按下面的顺序走一遍即可。
          </p>
        </div>
        <div className="guide-intro-badge">
          <SafetyCertificateOutlined />
          <strong>人负责最后一步</strong>
          <span>Agent 只提出建议，审批与执行全程留痕。</span>
        </div>
      </section>

      <div className="guide-steps">
        {steps.map((step) => (
          <Link className="surface guide-step" to={step.to} key={step.index}>
            <span className="guide-step-index">{step.index}</span>
            <span className="guide-step-icon">{step.icon}</span>
            <span className="guide-step-main">
              <strong>{step.title}</strong>
              <span>{step.copy}</span>
            </span>
            <span className="guide-step-action">{step.action} →</span>
          </Link>
        ))}
      </div>

      <div className="guide-grid">
        <section className="surface guide-card">
          <div className="section-head">
            <div>
              <div className="section-title">角色与可见范围</div>
            </div>
          </div>
          <div className="guide-role">
            <span className="guide-role-icon">{roleNote.icon}</span>
            <div>
              <strong>{roleNote.title}</strong>
              <p>{roleNote.copy}</p>
            </div>
          </div>
          <ul className="guide-list">
            <li>管理员可维护目标、成员与自动执行白名单。</li>
            <li>审批者与管理员可进入审批队列；只读角色不可见。</li>
            <li>所有角色都可以查看故障、巡检、知识库与 Agent 对话。</li>
          </ul>
        </section>

        <section className="surface guide-card guide-card--guardrail">
          <div className="section-head">
            <div>
              <div className="section-title">
                <SafetyCertificateOutlined /> 安全边界
              </div>
            </div>
          </div>
          <ul className="guide-list">
            <li>
              {protectedNamespaces.map((namespace) => (
                <code key={namespace}>{namespace}</code>
              ))}
              的写入由工具层硬拒绝，审批与白名单都不能绕过。
            </li>
            <li>高风险操作默认进入审批；发起者不能审批自己的操作。</li>
            <li>低风险白名单自动执行默认关闭，开启后仍保留完整操作记录。</li>
            <li>中间件凭据只从业务集群 Secret 读取，不在平台持久化。</li>
          </ul>
        </section>
      </div>

      <section className="surface guide-next">
        <div>
          <span className="guide-intro-kicker">NEXT STEP</span>
          <h3>现在开始第一步</h3>
          <p>确认目标连接后，回到故障列表等待第一条告警，或用 Agent 询问当前状态。</p>
        </div>
        <div className="guide-next-actions">
          <Link to="/targets">
            <Button size="large">查看目标</Button>
          </Link>
          <Link to="/incidents">
            <Button type="primary" size="large">
              进入故障列表
            </Button>
          </Link>
          {user?.role === "admin" ? (
            <Link to="/settings">
              <Button size="large">配置自治</Button>
            </Link>
          ) : null}
        </div>
      </section>
    </div>
  );
}
