# API contract

`openapi.yaml` is the single source of truth for the browser API, generated
TypeScript types, mock handlers, and the chat / diagnosis SSE event schema.

Generate types and the operation registry:

```bash
node scripts/openapi-generate.mjs
```

Verify committed generated files are current:

```bash
node scripts/openapi-generate.mjs --check
```

Generated files live in `web/src/api/generated/` and must not be edited by hand.
`operations.ts` exports the complete `operations` array (operationId, method,
path, summary) used by the per-endpoint mock / real switch.
Changes after ticket 09 may add fields and operations, but must not rewrite
existing field names.

## Ingress and internal endpoints

`openapi.yaml` describes the browser contract. Two non-browser surfaces are
intentionally implemented alongside it:

- `POST /api/v1/webhooks/alertmanager` accepts Alertmanager v4 webhook
  payloads and runs them through convergence. Repeated fingerprints update one
  signal (`count` / `last_seen`), related signals within the group window share
  an incident, and a signal arriving after the seal window opens a new linked
  incident.
- `POST /api/v1/internal/session-tokens` is called by platform internals (and
  later the Agent run path). It requires `Authorization: Bearer
  <MCP_INTERNAL_TOKEN>` and accepts
  `{conversation_id, user_id, mode: "chat" | "diagnose"}`.
- `GET /api/v1/targets` and the target CRUD / status / test-connection
  endpoints are part of the browser contract. The `business` cluster target is
  ensured at platform startup; kubeconfig contents are never stored in
  PostgreSQL, only the mounted path.

`mcp-server` exposes MCP Streamable HTTP at `POST /mcp`. It accepts either the
same internal token (initiator `system`) or a platform-issued session token
(initiator `agent:<conversation_id>`). `initialize`, `tools/list`,
`tools/call`, and `ping` are supported; every `tools/call` creates an
`executing` operation and completes it as `succeeded` or `failed`.
Read-only tools include `list_incidents`, `get_incident`, and `get_events`
(namespace / pod / time range over converged Warning event signals).

```sh
make fake-alert SCENARIO=single
make fake-alert SCENARIO=repeat
make fake-alert SCENARIO=related
make fake-alert SCENARIO=recurrence

curl -sS -X POST http://127.0.0.1:8081/mcp \
  -H "Authorization: Bearer $MCP_INTERNAL_TOKEN" \
  -H 'Content-Type: application/json' \
  --data '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}'
```

`SCENARIO=recurrence` waits 11 minutes by default. For a fast local check, set
`PLATFORM_CONVERGENCE_SEAL_WINDOW=10s` in `deploy/.env`, restart platform, then
run `RECURRENCE_WAIT=12s make fake-alert SCENARIO=recurrence`.

Convergence windows, severity aliases, severity order, and the default severity
are configured with `PLATFORM_CONVERGENCE_*` variables in `deploy/.env.example`.
Redis contains only rebuildable fingerprint / group windows; PostgreSQL remains
the source of truth for incidents and signals.
