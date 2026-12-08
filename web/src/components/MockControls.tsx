import {
  ApiOutlined,
  ExperimentOutlined,
  SearchOutlined,
} from "@ant-design/icons";
import {
  Alert,
  Drawer,
  Input,
  Segmented,
  Switch,
  Tooltip,
} from "antd";
import { useMemo, useState } from "react";

import { useMockSettings, type MockDataState } from "@/api/mock/MockProvider";

const stateOptions: { label: string; value: MockDataState }[] = [
  { label: "正常", value: "normal" },
  { label: "空", value: "empty" },
  { label: "加载", value: "loading" },
  { label: "错误", value: "error" },
];

function groupPath(path: string): string {
  const part = path.split("/").filter(Boolean)[2] ?? "system";
  return part;
}

export function MockControls({
  open,
  onClose,
}: {
  open: boolean;
  onClose: () => void;
}) {
  const {
    operations,
    isMocked,
    setMocked,
    setAllMocked,
    allMocked,
    state,
    setState,
  } = useMockSettings();
  const [query, setQuery] = useState("");

  const filtered = useMemo(() => {
    const normalized = query.trim().toLowerCase();
    if (!normalized) return operations;
    return operations.filter(
      (operation) =>
        operation.path.toLowerCase().includes(normalized) ||
        operation.summary.toLowerCase().includes(normalized) ||
        operation.operationId.toLowerCase().includes(normalized),
    );
  }, [operations, query]);

  const groups = useMemo(() => {
    const result = new Map<string, typeof operations[number][]>();
    for (const operation of filtered) {
      const key = groupPath(operation.path);
      const list = result.get(key) ?? [];
      list.push(operation);
      result.set(key, list);
    }
    return [...result.entries()];
  }, [filtered]);

  return (
    <Drawer
      title={
        <div className="drawer-title">
          <ExperimentOutlined />
          <span>Mock 与演示状态</span>
        </div>
      }
      width={430}
      open={open}
      onClose={onClose}
      className="mock-drawer"
    >
      <Alert
        type="info"
        showIcon
        message="OpenAPI 契约驱动"
        description="每个接口可单独切到真实后端。关闭全部 mock 后，页面会显示统一的“后端未就绪”状态，不会崩溃。"
      />

      <div className="mock-controls-block">
        <div className="mock-control-row">
          <div>
            <div className="mock-control-title">全部接口 mock</div>
            <div className="mock-control-copy">关闭后向前端代理发送真实请求</div>
          </div>
          <Switch checked={allMocked} onChange={setAllMocked} />
        </div>
        <div className="mock-control-row">
          <div>
            <div className="mock-control-title">数据状态</div>
            <div className="mock-control-copy">用于验收空 / 加载 / 错误三态</div>
          </div>
          <Segmented
            size="small"
            options={stateOptions}
            value={state}
            onChange={(value) => setState(value as MockDataState)}
          />
        </div>
      </div>

      <Input
        allowClear
        prefix={<SearchOutlined />}
        placeholder="筛选 path / operationId"
        value={query}
        onChange={(event) => setQuery(event.target.value)}
        style={{ margin: "16px 0 8px" }}
      />

      <div className="mock-groups">
        {groups.map(([group, list]) => (
          <div className="mock-group" key={group}>
            <div className="mock-group-head">
              <span className="mono">/{group}</span>
              <span>{list.length} 个接口</span>
            </div>
            {list.map((operation) => (
              <Tooltip
                key={operation.operationId}
                title={`${operation.method.toUpperCase()} ${operation.path}`}
                placement="left"
              >
                <div className="mock-operation">
                  <div className="mock-operation-main">
                    <span className="mock-method">{operation.method.toUpperCase()}</span>
                    <span className="mock-operation-summary">{operation.summary}</span>
                  </div>
                  <Switch
                    size="small"
                    checked={isMocked(operation.operationId)}
                    onChange={(checked) =>
                      setMocked(operation.operationId, checked)
                    }
                  />
                </div>
              </Tooltip>
            ))}
          </div>
        ))}
        {groups.length === 0 ? (
          <div className="mock-empty">
            <ApiOutlined />
            没有匹配的接口
          </div>
        ) : null}
      </div>
    </Drawer>
  );
}
