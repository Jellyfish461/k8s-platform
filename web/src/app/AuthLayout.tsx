import { SafetyCertificateOutlined } from "@ant-design/icons";
import type { PropsWithChildren } from "react";

import { protectedNamespaces } from "@/api/generated/operations";

const rail = [
  ["01", "信号收敛", "Alertmanager · Event · Finding"],
  ["02", "双层诊断", "规则引擎 + 只读 Agent 工具"],
  ["03", "审批执行", "护栏硬约束 · 全程留痕"],
];

export function AuthLayout({ children }: PropsWithChildren) {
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
          {rail.map(([index, title, copy]) => (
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
          <span>
            受保护命名空间 {protectedNamespaces.join(" / ")} 的写入由工具层硬拒绝
          </span>
        </div>
      </section>

      <section className="login-panel">
        <div className="login-card">{children}</div>
      </section>
    </div>
  );
}
