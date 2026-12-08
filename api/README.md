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
