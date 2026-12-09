import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { hostname } from "node:os";

import { abortRun, runCount, sessionCount, startRun, subscribeRunEvents, type RunRequest } from "./runtime.js";

const host = process.env.AGENT_HOST ?? "0.0.0.0";
const port = Number.parseInt(process.env.AGENT_PORT ?? "8090", 10);
const version = process.env.AGENT_VERSION ?? "dev";
const internalToken = process.env.AGENT_INTERNAL_TOKEN ?? "";
const startedAt = new Date();

if (!Number.isFinite(port) || port < 1 || port > 65535) {
  throw new Error(`Invalid AGENT_PORT: ${process.env.AGENT_PORT ?? ""}`);
}

const server = createServer(async (request: IncomingMessage, response: ServerResponse) => {
  const url = new URL(request.url ?? "/", `http://${request.headers.host ?? "localhost"}`);
  try {
    if (request.method === "GET" && url.pathname === "/healthz") {
      writeJSON(response, 200, {
        status: "ok",
        service: "agent",
        version,
        hostname: hostname(),
        started_at: startedAt.toISOString(),
        runs: runCount(),
        sessions: sessionCount(),
      });
      return;
    }

    if (!internalToken || !authorize(request)) {
      writeJSON(response, 401, { error: { code: "unauthorized", message: "Internal token is required" } });
      return;
    }

    if (request.method === "POST" && url.pathname === "/runs") {
      const body = await readJSON(request);
      const validation = validateRunRequest(body);
      if (!validation.ok) {
        writeJSON(response, validation.status, { error: { code: validation.code, message: validation.message } });
        return;
      }
      await startRun(validation.request);
      writeJSON(response, 202, { id: validation.request.run_id, status: "running" });
      return;
    }

    const runMatch = url.pathname.match(/^\/runs\/([^/]+)\/events$/);
    if (request.method === "GET" && runMatch) {
      response.writeHead(200, {
        "content-type": "text/event-stream",
        "cache-control": "no-cache",
        connection: "keep-alive",
        "x-accel-buffering": "no",
      });
      subscribeRunEvents(decodeURIComponent(runMatch[1] ?? ""), response);
      return;
    }

    const abortMatch = url.pathname.match(/^\/runs\/([^/]+)\/abort$/);
    if (request.method === "POST" && abortMatch) {
      const runID = decodeURIComponent(abortMatch[1] ?? "");
      await abortRun(runID);
      writeJSON(response, 202, { id: runID, status: "aborting" });
      return;
    }

    writeJSON(response, 404, { error: { code: "not_found", message: "Route not found" } });
  } catch (error) {
    writeJSON(response, 500, {
      error: { code: "agent_failed", message: error instanceof Error ? error.message : "Agent request failed" },
    });
  }
});

server.listen(port, host, () => {
  console.log(
    JSON.stringify({
      level: "info",
      message: "agent listening",
      addr: `${host}:${port}`,
      version,
    }),
  );
});

function shutdown(signal: string): void {
  console.log(JSON.stringify({ level: "info", message: "agent shutting down", signal }));
  server.close((error) => {
    if (error) {
      console.error(JSON.stringify({ level: "error", message: "agent shutdown failed", error: error.message }));
      process.exitCode = 1;
    }
  });
}

process.on("SIGINT", () => shutdown("SIGINT"));
process.on("SIGTERM", () => shutdown("SIGTERM"));

function authorize(request: IncomingMessage): boolean {
  const header = request.headers.authorization ?? "";
  return header === `Bearer ${internalToken}`;
}

async function readJSON(request: IncomingMessage): Promise<unknown> {
  const chunks: Buffer[] = [];
  for await (const chunk of request) {
    chunks.push(Buffer.from(chunk as Buffer));
    if (chunks.reduce((total, item) => total + item.length, 0) > 1024 * 1024) {
      throw new Error("request body is too large");
    }
  }
  if (chunks.length === 0) return {};
  return JSON.parse(Buffer.concat(chunks).toString("utf8"));
}

type Validation = { ok: true; request: RunRequest } | { ok: false; status: number; code: string; message: string };

function validateRunRequest(value: unknown): Validation {
  if (!value || typeof value !== "object") {
    return { ok: false, status: 400, code: "invalid_request", message: "JSON object is required" };
  }
  const input = value as Record<string, unknown>;
  const runID = requiredString(input.run_id);
  const conversationID = requiredString(input.conversation_id);
  const prompt = requiredString(input.prompt);
  const userID = requiredString(input.user_id);
  const mcpToken = requiredString(input.mcp_token);
  const mode = input.mode;
  if (!runID || !conversationID || !prompt || !userID || !mcpToken) {
    return { ok: false, status: 400, code: "invalid_request", message: "run_id, conversation_id, prompt, user_id and mcp_token are required" };
  }
  if (mode !== "chat" && mode !== "diagnose") {
    return { ok: false, status: 400, code: "invalid_request", message: "mode must be chat or diagnose" };
  }
  const userRole = optionalString(input.user_role);
  const incidentID = optionalString(input.incident_id);
  return {
    ok: true,
    request: {
      run_id: runID,
      conversation_id: conversationID,
      mode,
      prompt,
      user_id: userID,
      ...(userRole ? { user_role: userRole } : {}),
      ...(incidentID ? { incident_id: incidentID } : {}),
      page_context: input.page_context,
      mcp_token: mcpToken,
      previous: Array.isArray(input.previous) ? input.previous as Array<{ role: string; content: string }> : [],
    },
  };
}

function requiredString(value: unknown): string {
  return typeof value === "string" && value.trim() ? value.trim() : "";
}

function optionalString(value: unknown): string | undefined {
  const result = requiredString(value);
  return result || undefined;
}

function writeJSON(response: ServerResponse, status: number, body: unknown): void {
  const payload = JSON.stringify(body);
  response.writeHead(status, {
    "content-type": "application/json; charset=utf-8",
    "content-length": Buffer.byteLength(payload),
    "cache-control": "no-store",
  });
  response.end(payload);
}
