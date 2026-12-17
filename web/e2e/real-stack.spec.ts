import { expect, type Page } from "@playwright/test";

import {
  apiJSON,
  apiRequest,
  apiSend,
  capture,
  login,
  test,
} from "./fixtures";
import {
  findClusterFinding,
  findPositionedIncident,
  findTargetIncident,
  findUnpositionedFinding,
  type IncidentDetailCase,
  type IncidentPageCase,
} from "./logic";

interface Target {
  id: string;
  name: string;
  kind: string;
  address?: string;
  port?: number;
}

interface TargetPage {
  items: Target[];
  total?: number;
}

interface CreatedConversation {
  id: string;
  title: string;
  mode: string;
  scope?: {
    target_id?: string;
    namespace?: string;
    incident_id?: string;
  };
}

async function listIncidentDetails(
  page: Page,
  query = "",
  limit = 100,
  pageNumber = 1,
): Promise<IncidentDetailCase[]> {
  const suffix = query ? `&${query}` : "";
  const incidentPage = await apiJSON<IncidentPageCase>(
    page,
    `/api/v1/incidents?page=${pageNumber}&page_size=${limit}${suffix}`,
  );
  const details: IncidentDetailCase[] = [];
  for (const incident of incidentPage.items) {
    details.push(
      await apiJSON<IncidentDetailCase>(
        page,
        `/api/v1/incidents/${encodeURIComponent(incident.id)}`,
      ),
    );
  }
  return details;
}

async function findIncidentDetail(
  page: Page,
  queries: string[],
  picker: (details: IncidentDetailCase[]) => IncidentDetailCase | undefined,
): Promise<IncidentDetailCase | undefined> {
  for (const query of queries) {
    let pageNumber = 1;
    while (true) {
      const details = await listIncidentDetails(page, query, 100, pageNumber);
      const found = picker(details);
      if (found) return found;
      if (details.length < 100) break;
      pageNumber += 1;
    }
  }
  return undefined;
}

async function openIncidentDetail(
  page: Page,
  incident: IncidentDetailCase,
  screenshot: string,
): Promise<void> {
  await page.goto(`/incidents/${incident.incident.id}`);
  await expect
    .soft(page.locator(".incident-detail-head"))
    .toContainText(incident.incident.id);
  const sections = [
    ".signals-section",
    ".diagnosis-layout",
    ".logs-section",
    ".metrics-section",
    ".timeline-section",
    ".operations-section",
  ];
  for (const selector of sections) {
    const section = page.locator(selector);
    await expect.soft(section, `${selector} must render`).toBeVisible();
    await section.scrollIntoViewIfNeeded().catch(() => undefined);
  }
  await page.waitForTimeout(1500);
  await capture(page, screenshot);
}

test("login and every user-facing page use the real stack", async ({
  page,
}) => {
  await login(page);
  const expectedCommit = process.env.EXPECTED_COMMIT?.slice(0, 7);
  if (expectedCommit) {
    await expect
      .soft(page.locator(".build-chip"))
      .toContainText(expectedCommit, { timeout: 5_000 });
  }
  await expect
    .soft(page.getByRole("heading", { name: "故障", exact: true }))
    .toBeVisible();
  await expect.soft(page.getByText("未关闭").first()).toBeVisible();
  await capture(page, "incidents");

  await page.goto("/");
  await expect.soft(page).toHaveURL(/\/incidents$/);

  const routes: [string, string[]][] = [
    ["/inspections", ["巡检报告", "报告总数"]],
    ["/approvals", ["审批队列", "待审批"]],
    ["/targets", ["业务集群", "中间件目标"]],
    ["/settings", ["通知与升级", "变更策略", "团队成员"]],
    ["/knowledge", ["知识库", "知识条目"]],
    ["/guide", ["使用指南", "平台不是告警看板，而是排障与处置的工作台"]],
  ];
  for (const [route, expected] of routes) {
    await page.goto(route);
    await page.waitForLoadState("domcontentloaded");
    for (const text of expected) {
      await expect
        .soft(page.getByText(text).first(), `${route} ${text}`)
        .toBeVisible();
    }
    await page.waitForTimeout(800);
    await capture(page, route.slice(1));

    if (route === "/inspections" && (await page.locator(".inspection-row").count())) {
      await page.locator(".inspection-row").first().click();
      await expect.soft(page).toHaveURL(/\/inspections\/.+/);
      await expect.soft(page.locator(".back-link")).toBeVisible();
      await capture(page, "inspection-detail");
    }
    if (route === "/targets" && (await page.locator(".target-card").count())) {
      await page.locator(".target-card").first().click();
      await expect
        .soft(page.locator(".ant-drawer-content"))
        .toContainText("Kubernetes 集群");
      await capture(page, "target-detail");
    }
    if (route === "/knowledge" && (await page.locator(".knowledge-item").count())) {
      await page.locator(".knowledge-item").first().click();
      await expect
        .soft(page.locator(".knowledge-preview-actions"))
        .toBeVisible();
      await capture(page, "knowledge-detail");
    }
  }

  const targets = await apiJSON<TargetPage>(
    page,
    "/api/v1/targets?page_size=100",
  );
  const clusters = targets.items.filter((target) => target.kind === "cluster");
  expect
    .soft(clusters, "目标页必须包含两个真实集群目标")
    .toHaveLength(2);
});

test("chat drawer calls the real Agent and MCP", async ({ page }) => {
  await login(page);
  const suffix = `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
  const diagnoseConversation = await apiSend<CreatedConversation>(
    page,
    "POST",
    "/api/v1/conversations",
    { title: `诊断会话-${suffix}`, mode: "diagnose" },
  );
  const chatConversation = await apiSend<CreatedConversation>(
    page,
    "POST",
    "/api/v1/conversations",
    { title: `聊天会话-${suffix}`, mode: "chat" },
  );
  const mismatch = await apiRequest<{
    error?: { code?: string; message?: string };
  }>(page, "POST", "/api/v1/runs", {
    conversation_id: diagnoseConversation.id,
    mode: "chat",
    prompt: "错误地复用诊断会话",
    scope: { namespace: "fault-mode-mismatch" },
  });
  expect(mismatch.status).toBe(409);
  expect(mismatch.body.error?.code).toBe("conversation_mode_mismatch");
  expect(mismatch.body.error?.message).toBeTruthy();
  const afterDiagnose = await apiJSON<
    CreatedConversation & {
      active_run_id?: string;
      message_count?: number;
    }
  >(page, `/api/v1/conversations/${diagnoseConversation.id}`);
  expect(afterDiagnose.mode).toBe("diagnose");
  expect(afterDiagnose.scope).toEqual(diagnoseConversation.scope);
  expect(afterDiagnose.active_run_id ?? "").toBe("");
  expect(afterDiagnose.message_count ?? 0).toBe(0);
  const diagnoseMessages = await apiJSON<{ total: number; items: unknown[] }>(
    page,
    `/api/v1/conversations/${diagnoseConversation.id}/messages`,
  );
  expect(diagnoseMessages.total).toBe(0);
  expect(diagnoseMessages.items).toHaveLength(0);
  await page.locator(".chat-trigger").click();
  await expect.soft(page.locator(".ant-drawer-content")).toBeVisible();
  await expect
    .soft(page.locator(".chat-conversation-list"))
    .not.toContainText(diagnoseConversation.title);
  await expect
    .soft(page.locator(".chat-conversation-list"))
    .toContainText(chatConversation.title);
  await page
    .locator(".chat-conv-item", { hasText: chatConversation.title })
    .click();
  const input = page.getByPlaceholder(/问 Agent/);
  const runRequestPromise = page.waitForRequest(
    (request) =>
      request.method() === "POST" &&
      new URL(request.url()).pathname === "/api/v1/runs",
  );
  await input.fill("现在有哪些故障？请调用 list_incidents 并用中文简要回答。");
  await input.press("Enter");
  const runRequest = await runRequestPromise;
  expect(runRequest.postDataJSON()).toMatchObject({
    conversation_id: chatConversation.id,
    mode: "chat",
  });
  await page.waitForFunction(
    () => {
      if (document.querySelector(".chat-error")) return true;
      const message = document.querySelector(
        '.chat-message[data-role="assistant"]',
      );
      const body = message?.querySelector(".chat-message-body")?.textContent;
      return Boolean(
        message && body?.trim() && !message.querySelector(".anticon-loading"),
      );
    },
    undefined,
    { timeout: 180_000 },
  );
  await expect.soft(page.locator(".chat-error")).toHaveCount(0);
  if (await page.locator(".chat-error").count()) return;
  await expect
    .soft(
      page.locator(".chat-message-tools").filter({ hasText: "list_incidents" }),
    )
    .not.toHaveCount(0, { timeout: 180_000 });
  await capture(page, "chat");
});

test("positioned workload alert detail renders every section", async ({
  page,
}) => {
  await login(page);
  const positioned = await findIncidentDetail(
    page,
    ["signal_kind=alert", "signal_kind=event"],
    findPositionedIncident,
  );
  expect.soft(positioned, "需要一条有位置的工作负载告警或事件故障").toBeTruthy();
  if (!positioned) return;
  await openIncidentDetail(page, positioned, "incident-positioned");
});

test("unpositioned PVC finding detail stays free of 4xx", async ({ page }) => {
  await login(page);
  const finding = await findIncidentDetail(
    page,
    ["signal_kind=finding&q=PVC"],
    findUnpositionedFinding,
  );
  expect.soft(finding, "需要一条无位置的 PVC 巡检发现故障").toBeTruthy();
  if (!finding) return;
  await openIncidentDetail(page, finding, "incident-unpositioned");
  await expect.soft(page.locator(".error-state")).toHaveCount(0);
  await expect
    .soft(page.getByText("缺少命名空间，日志查询不可用"))
    .toBeVisible();
  await expect
    .soft(page.getByText("缺少命名空间，指标查询不可用"))
    .toBeVisible();
});

test("cluster-level CrashLoop finding detail renders", async ({ page }) => {
  await login(page);
  const finding = await findIncidentDetail(
    page,
    ["signal_kind=finding&q=CrashLoop", "signal_kind=finding"],
    (details) => findClusterFinding(details, "CrashLoopBackOff"),
  );
  expect.soft(finding, "需要一条 CrashLoop Top N 集群级巡检发现").toBeTruthy();
  if (!finding) return;
  await openIncidentDetail(page, finding, "incident-cluster-finding");
  await expect.soft(page.locator(".error-state")).toHaveCount(0);
  await expect
    .soft(page.getByText("缺少命名空间，日志查询不可用"))
    .toBeVisible();
  await expect
    .soft(page.getByText("缺少命名空间，指标查询不可用"))
    .toBeVisible();
});

test("second cluster incident is visible and uses the selected target", async ({
  page,
}) => {
  await login(page);
  const targets = await apiJSON<TargetPage>(
    page,
    "/api/v1/targets?page_size=100",
  );
  const second = targets.items.find(
    (target) =>
      target.kind === "cluster" &&
      (target.id === "second" || target.name.toLowerCase().includes("second")),
  );
  expect.soft(second, "平台必须注册第二集群目标").toBeTruthy();
  if (!second) return;
  const details = await listIncidentDetails(
    page,
    `target_id=${encodeURIComponent(second.id)}`,
  );
  const incident = findTargetIncident(details, second.id);
  expect.soft(incident, "第二集群必须有真实故障").toBeTruthy();
  if (!incident) return;
  await openIncidentDetail(page, incident, "incident-second-cluster");
});
