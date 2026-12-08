import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { hostname } from "node:os";

const host = process.env.AGENT_HOST ?? "0.0.0.0";
const port = Number.parseInt(process.env.AGENT_PORT ?? "8090", 10);
const version = process.env.AGENT_VERSION ?? "dev";
const startedAt = new Date();

if (!Number.isFinite(port) || port < 1 || port > 65535) {
  throw new Error(`Invalid AGENT_PORT: ${process.env.AGENT_PORT ?? ""}`);
}

const server = createServer((request: IncomingMessage, response: ServerResponse) => {
  const url = new URL(request.url ?? "/", `http://${request.headers.host ?? "localhost"}`);

  if (request.method === "GET" && url.pathname === "/healthz") {
    writeJSON(response, 200, {
      status: "ok",
      service: "agent",
      version,
      hostname: hostname(),
      started_at: startedAt.toISOString(),
    });
    return;
  }

  writeJSON(response, 404, {
    error: {
      code: "not_found",
      message: "Route not found",
    },
  });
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

function writeJSON(response: ServerResponse, status: number, body: unknown): void {
  const payload = JSON.stringify(body);
  response.writeHead(status, {
    "content-type": "application/json; charset=utf-8",
    "content-length": Buffer.byteLength(payload),
    "cache-control": "no-store",
  });
  response.end(payload);
}
