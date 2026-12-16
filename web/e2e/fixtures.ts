import { expect, test as base, type Page } from "@playwright/test";

import { apiFailureLabel, sanitizeSensitiveText } from "./logic";

export interface NetworkObservation {
  apiFailures: string[];
  consoleErrors: string[];
  pageErrors: string[];
}

export const test = base.extend<{ observation: NetworkObservation }>({
  observation: [
    async ({ page }, use) => {
    const observation: NetworkObservation = {
      apiFailures: [],
      consoleErrors: [],
      pageErrors: [],
    };
    page.on("response", (response) => {
      const url = new URL(response.url());
      const failure = apiFailureLabel(
        response.request().method(),
        response.status(),
        url.pathname,
      );
      if (failure) {
        observation.apiFailures.push(failure);
      }
    });
    page.on("console", (message) => {
      if (message.type() === "error") {
        observation.consoleErrors.push(
          sanitizeSensitiveText(message.text()),
        );
      }
    });
    page.on("pageerror", (error) => {
      observation.pageErrors.push(sanitizeSensitiveText(error.message));
    });

    await use(observation);
    await page.waitForTimeout(300);
    const errorStates = await page
      .locator(".error-state, .ant-alert-error, .chat-error")
      .allTextContents();
    const failures = [
      ...observation.apiFailures.map((value) => `API ${value}`),
      ...observation.consoleErrors.map((value) => `console ${value}`),
      ...observation.pageErrors.map((value) => `pageerror ${value}`),
      ...errorStates
        .map((value) => sanitizeSensitiveText(value.replace(/\s+/g, " ").trim()))
        .filter(Boolean)
        .map((value) => `error-state ${value}`),
    ];
    expect(failures, failures.join("\n")).toEqual([]);
    },
    { auto: true },
  ],
});

export async function login(page: Page): Promise<void> {
  const email = process.env.PLATFORM_ADMIN_EMAIL;
  const password = process.env.PLATFORM_ADMIN_PASSWORD;
  if (!email || !password) {
    throw new Error(
      "PLATFORM_ADMIN_EMAIL and PLATFORM_ADMIN_PASSWORD are required",
    );
  }
  await page.goto("/login");
  await page.getByPlaceholder("you@example.com").fill(email);
  await page.getByPlaceholder("输入登录密码").fill(password);
  await page.getByRole("button", { name: "进入工作台" }).click();
  await expect(page).toHaveURL(/\/incidents$/);
  await expect(page.locator(".app-shell")).toBeVisible();
}

export async function apiJSON<T>(page: Page, path: string): Promise<T> {
  return page.evaluate(async (apiPath) => {
    const token = window.localStorage.getItem("kubesignal.token");
    const response = await fetch(apiPath, {
      headers: token ? { Authorization: `Bearer ${token}` } : {},
    });
    const body = await response.json();
    if (!response.ok) {
      throw new Error(
        `${response.status} ${response.statusText}: ${JSON.stringify(body)}`,
      );
    }
    return body;
  }, path);
}

export async function apiSend<T>(
  page: Page,
  method: "POST" | "PUT" | "PATCH" | "DELETE",
  path: string,
  body?: unknown,
): Promise<T> {
  return page.evaluate(
    async ({ method, path, body }) => {
      const token = window.localStorage.getItem("kubesignal.token");
      const headers: Record<string, string> = {};
      if (token) headers.Authorization = `Bearer ${token}`;
      if (body !== undefined) headers["Content-Type"] = "application/json";
      const response = await fetch(path, {
        method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      const payload = await response.json();
      if (!response.ok) {
        throw new Error(
          `${response.status} ${response.statusText}: ${JSON.stringify(payload)}`,
        );
      }
      return payload;
    },
    { method, path, body },
  ) as Promise<T>;
}

export interface ApiRequestResult<T> {
  status: number;
  ok: boolean;
  body: T;
}

export async function apiRequest<T>(
  page: Page,
  method: "POST" | "PUT" | "PATCH" | "DELETE",
  path: string,
  body?: unknown,
): Promise<ApiRequestResult<T>> {
  const token = await page.evaluate(() =>
    window.localStorage.getItem("kubesignal.token"),
  );
  const headers: Record<string, string> = {};
  if (token) headers.Authorization = `Bearer ${token}`;
  const response = await page.request.fetch(path, {
    method,
    headers,
    data: body,
  });
  return {
    status: response.status(),
    ok: response.ok(),
    body: (await response.json()) as T,
  };
}

export async function capture(
  page: Page,
  name: string,
  fullPage = true,
): Promise<void> {
  const directory = process.env.E2E_SCREENSHOT_DIR;
  if (!directory) return;
  const prefix = process.env.E2E_SHOT_PREFIX || "current";
  const { mkdir } = await import("node:fs/promises");
  const path = await import("node:path");
  await mkdir(directory, { recursive: true });
  await page.evaluate(() => {
    const pattern =
      /https?:\/\/[^\s"'<>]+|\b(?:\d{1,3}\.){3}\d{1,3}\b/g;
    const walker = document.createTreeWalker(
      document.body,
      NodeFilter.SHOW_TEXT,
    );
    const nodes: Text[] = [];
    while (walker.nextNode()) {
      const node = walker.currentNode as Text;
      if (node.nodeValue && pattern.test(node.nodeValue)) {
        (node as Text & { __originalValue?: string }).__originalValue =
          node.nodeValue;
        node.nodeValue = node.nodeValue
          .replace(/https?:\/\/[^\s"'<>]+/g, "<url>")
          .replace(/\b(?:\d{1,3}\.){3}\d{1,3}\b/g, "<ip>");
        nodes.push(node);
      }
    }
    (window as typeof window & { __redactedNodes?: Text[] }).__redactedNodes =
      nodes;
  });
  try {
    await page.screenshot({
      path: path.join(directory, `${prefix}-${name}.png`),
      fullPage,
    });
  } finally {
    await page.evaluate(() => {
      const holder = window as typeof window & { __redactedNodes?: Text[] };
      for (const node of holder.__redactedNodes ?? []) {
        const original = (node as Text & { __originalValue?: string })
          .__originalValue;
        if (original !== undefined) node.nodeValue = original;
      }
      delete holder.__redactedNodes;
    });
  }
}
