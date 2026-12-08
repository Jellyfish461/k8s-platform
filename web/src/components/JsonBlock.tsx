import { CheckOutlined, CopyOutlined } from "@ant-design/icons";
import { useState } from "react";

export function JsonBlock({
  value,
  title,
  maxHeight,
}: {
  value: unknown;
  title?: string;
  maxHeight?: number;
}) {
  const [copied, setCopied] = useState(false);
  const text = JSON.stringify(value, null, 2);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1400);
    } catch {
      setCopied(false);
    }
  };
  return (
    <div className="json-block">
      <div className="json-block-head">
        <span>{title ?? "参数"}</span>
        <button type="button" onClick={() => void copy()}>
          {copied ? <CheckOutlined /> : <CopyOutlined />}
          {copied ? "已复制" : "复制"}
        </button>
      </div>
      <pre style={maxHeight ? { maxHeight, overflow: "auto" } : undefined}>
        <code>{text}</code>
      </pre>
    </div>
  );
}
