import { ArrowLeftOutlined } from "@ant-design/icons";
import { Button } from "antd";
import { useNavigate } from "react-router-dom";

export function NotFoundPage() {
  const navigate = useNavigate();
  return (
    <div className="not-found">
      <div className="page-kicker">404 / ROUTE MISSING</div>
      <h1>这个页面不在工作台里。</h1>
      <p>检查地址，或回到故障列表继续排障。</p>
      <Button
        type="primary"
        icon={<ArrowLeftOutlined />}
        onClick={() => navigate("/incidents")}
      >
        返回故障列表
      </Button>
    </div>
  );
}
