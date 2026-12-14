#!/usr/bin/env node
import { execFileSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const specPath = join(root, "api", "openapi.yaml");
const outDir = join(root, "web", "src", "api", "generated");
const schemaPath = join(outDir, "schema.d.ts");
const operationsPath = join(outDir, "operations.ts");
const agentOutDir = join(root, "agent", "src", "api", "generated");
const agentSchemaPath = join(agentOutDir, "schema.d.ts");
const agentContractsPath = join(agentOutDir, "contracts.ts");
const checkOnly = process.argv.includes("--check");
const npx = process.platform === "win32" ? "npx.cmd" : "npx";

const webRequire = createRequire(join(root, "web", "package.json"));
const parseYAML = webRequire("yaml").parse;

mkdirSync(outDir, { recursive: true });

function generateSchema(targetPath) {
  const args = [
    "--yes",
    "openapi-typescript@7",
    "api/openapi.yaml",
    "--output",
    targetPath,
  ];
  if (process.platform === "win32") {
    const npxCli = join(
      dirname(process.execPath),
      "node_modules",
      "npm",
      "bin",
      "npx-cli.js",
    );
    if (existsSync(npxCli)) {
      execFileSync(process.execPath, [npxCli, ...args], {
        cwd: root,
        stdio: "inherit",
      });
      return;
    }
    execFileSync(npx, args, {
      cwd: root,
      stdio: "inherit",
      shell: true,
    });
    return;
  }
  execFileSync(npx, args, { cwd: root, stdio: "inherit" });
}

function parseOperations(source) {
  const spec = parseYAML(source);
  const operations = [];
  const seen = new Set();

  for (const [path, pathItem] of Object.entries(spec.paths ?? {})) {
    for (const method of [
      "get", "post", "put", "patch", "delete", "head", "options", "trace",
    ]) {
      const operation = pathItem[method];
      if (!operation?.operationId) continue;
      if (seen.has(operation.operationId)) {
        throw new Error(`duplicate operationId: ${operation.operationId}`);
      }
      seen.add(operation.operationId);
      const real = operation["x-real-slice"];
      if (real !== undefined && typeof real !== "boolean") {
        throw new Error(`x-real-slice must be boolean: ${operation.operationId}`);
      }
      operations.push({
        operationId: operation.operationId,
        method: method.toUpperCase(),
        path,
        summary: operation.summary || "",
        real: real === true,
      });
    }
  }

  if (operations.length === 0) {
    throw new Error("no operations found in api/openapi.yaml");
  }
  return operations;
}

function parseMockHandlerIds() {
  const source = readFileSync(
    join(root, "web", "src", "api", "mock", "handlers.ts"),
    "utf8",
  );
  return new Set([...source.matchAll(/gate\("([A-Za-z0-9_.-]+)"/g)].map((match) => match[1]));
}

function parseProtectedNamespaces() {
  const source = readFileSync(
    join(root, "internal", "operations", "policy.go"),
    "utf8",
  );
  const isProtectedBody = source.match(
    /func IsProtectedNamespace\(namespace string\) bool \{\s*return namespace == ([^}]+)\}/,
  );
  if (!isProtectedBody) {
    throw new Error("cannot derive protected namespaces from operations policy");
  }
  const names = [...isProtectedBody[1].matchAll(/([A-Za-z0-9_]+)/g)]
    .map((match) => match[1])
    .filter((name) => name.startsWith("Target"));
  if (names.length === 0) {
    throw new Error("operations policy has no protected namespaces");
  }
  return names.map((name) => {
    const match = source.match(new RegExp(`const (?:\\([^)]*?)?${name}\\s+=\\s+"([^"]+)"`)) ??
      source.match(new RegExp(`${name}\\s+=\\s+"([^"]+)"`));
    if (!match) throw new Error(`cannot resolve protected namespace constant: ${name}`);
    return match[1];
  });
}

function parseOperationTools(source) {
  const spec = parseYAML(source);
  const property = spec.components?.schemas?.CreateOperationRequest?.properties?.tool;
  if (!Array.isArray(property?.enum) || property.enum.length === 0) {
    throw new Error("CreateOperationRequest.tool has no operation tools");
  }
  const tools = property.enum.filter((tool) => typeof tool === "string");
  if (tools.length !== property.enum.length) {
    throw new Error("CreateOperationRequest.tool enum contains a non-string");
  }
  if (new Set(tools).size !== tools.length) {
    throw new Error("CreateOperationRequest.tool enum contains duplicates");
  }
  return tools;
}

function renderOperations(
  operations,
  mockHandlerIds,
  protectedNamespaces,
  operationTools,
) {
  const rows = operations
    .map(
      ({ operationId, method, path, summary, real }) =>
        `  { operationId: ${JSON.stringify(operationId)}, method: ${JSON.stringify(method)}, path: ${JSON.stringify(path)}, summary: ${JSON.stringify(summary)}, real: ${real}, mockHandler: ${mockHandlerIds.has(operationId)} },`,
    )
    .join("\n");
  const operationMap = operations
    .map((operation, index) =>
      `  [${JSON.stringify(operation.operationId)}]: operations[${index}],`)
    .join("\n");

  return `// Code generated by scripts/openapi-generate.mjs. DO NOT EDIT.
// Source: api/openapi.yaml

export const operations = [
${rows}
] as const;

export const operationTools = ${JSON.stringify(operationTools)} as const;
export type OperationTool = (typeof operationTools)[number];

export type Operation = (typeof operations)[number];
export type OperationId = (typeof operations)[number]["operationId"];
export type MockHandlerOperationId = Extract<Operation, { mockHandler: true }>["operationId"];

const operationsById = {
${operationMap}
} as const;

export function getOperation<T extends OperationId>(operationId: T): Extract<Operation, { operationId: T }> {
  const operation = operationsById[operationId];
  if (!operation) throw new Error(\`unknown operation: \${operationId}\`);
  return operation as unknown as Extract<Operation, { operationId: T }>;
}

type PathParameterNames<Path extends string> =
  Path extends \`\${string}{\${infer name}}/\${infer rest}\`
    ? name | PathParameterNames<rest>
    : Path extends \`\${string}{\${infer name}}\`
      ? name
      : never;

export type OperationParameters<T extends OperationId> =
  [PathParameterNames<Extract<Operation, { operationId: T }>["path"]>] extends [never]
    ? Record<string, never>
    : Record<PathParameterNames<Extract<Operation, { operationId: T }>["path"]>, string | number>;

export function operationPath<T extends OperationId>(
  operationId: T,
  parameters: OperationParameters<T> = {} as OperationParameters<T>,
): string {
  return getOperation(operationId).path.replace(
    /\{([^}]+)\}/g,
    (_, name) => encodeURIComponent(String((parameters as Record<string, string | number>)[name])),
  );
}

export function operationInit<T extends OperationId>(
  operationId: T,
  init: RequestInit = {},
): RequestInit {
  return { ...init, method: getOperation(operationId).method };
}

export const protectedNamespaces = ${JSON.stringify(protectedNamespaces)} as const;

export function isProtectedNamespace(namespace: string): boolean {
  return (protectedNamespaces as readonly string[]).includes(namespace);
}
`;
}

function renderAgentContracts(source) {
  const spec = parseYAML(source);
  const schemas = spec.components?.schemas;
  for (const name of ["AgentRunRequest", "RunEvent", "DiagnosisOutput", "ResearchOutput"]) {
    if (!schemas?.[name]) {
      throw new Error(`missing OpenAPI component schema: ${name}`);
    }
  }
  const document = JSON.stringify({ components: { schemas } }, null, 2);
  return `// Code generated by scripts/openapi-generate.mjs. DO NOT EDIT.
// Source: api/openapi.yaml

import type { components } from "./schema.js";

type Schemas = components["schemas"];

export type AgentRunRequest = Schemas["AgentRunRequest"];
export type RunEvent = Schemas["RunEvent"];
export type DiagnosisOutput = Schemas["DiagnosisOutput"];
export type ResearchOutput = Schemas["ResearchOutput"];

type JsonSchema = {
  type?: string;
  enum?: unknown[];
  required?: string[];
  properties?: Record<string, JsonSchema>;
  additionalProperties?: boolean | JsonSchema;
  items?: JsonSchema;
  minLength?: number;
  minimum?: number;
  maximum?: number;
  $ref?: string;
};

const document = ${document} as { components: { schemas: Record<string, JsonSchema> } };

function resolveSchema(schema: JsonSchema): JsonSchema {
  if (!schema.$ref) return schema;
  const name = schema.$ref.replace(/^#\\/components\\/schemas\\//, "");
  const resolved = document.components.schemas[name];
  if (!resolved) throw new Error(\`unknown schema reference: \${schema.$ref}\`);
  return resolved;
}

function validateValue(schema: JsonSchema, value: unknown, path: string): string[] {
  const resolved = resolveSchema(schema);
  const errors: string[] = [];
  if (resolved.enum && !resolved.enum.includes(value)) {
    return [\`\${path} must be one of \${resolved.enum.join(", ")}\`];
  }
  switch (resolved.type) {
    case "string":
      if (typeof value !== "string") return [\`\${path} must be a string\`];
      if (resolved.minLength !== undefined && value.length < resolved.minLength) {
        return [\`\${path} must be at least \${resolved.minLength} characters\`];
      }
      return errors;
    case "integer":
      if (typeof value !== "number" || !Number.isInteger(value)) return [\`\${path} must be an integer\`];
      break;
    case "number":
      if (typeof value !== "number") return [\`\${path} must be a number\`];
      break;
    case "boolean":
      if (typeof value !== "boolean") return [\`\${path} must be a boolean\`];
      return errors;
    case "array":
      if (!Array.isArray(value)) return [\`\${path} must be an array\`];
      if (resolved.items) {
        value.forEach((item, index) => errors.push(...validateValue(resolved.items!, item, \`\${path}[\${index}]\`)));
      }
      return errors;
    case "object":
      if (!value || typeof value !== "object" || Array.isArray(value)) {
        return [\`\${path} must be an object\`];
      }
      break;
    default:
      return errors;
  }
  const numericValue = value as number;
  if ((resolved.minimum !== undefined && numericValue < resolved.minimum) ||
      (resolved.maximum !== undefined && numericValue > resolved.maximum)) {
    errors.push(\`\${path} is outside its numeric bounds\`);
  }
  if (resolved.type !== "object") return errors;
  const record = value as Record<string, unknown>;
  for (const name of resolved.required ?? []) {
    if (!(name in record) || record[name] === undefined) errors.push(\`\${path}.\${name} is required\`);
  }
  const properties = resolved.properties ?? {};
  for (const [name, property] of Object.entries(properties)) {
    if (record[name] !== undefined) errors.push(...validateValue(property, record[name], \`\${path}.\${name}\`));
  }
  const additional = resolved.additionalProperties;
  for (const [name, value] of Object.entries(record)) {
    if (name in properties) continue;
    if (additional === true) continue;
    if (additional && typeof additional === "object") {
      errors.push(...validateValue(additional, value, \`\${path}.\${name}\`));
      continue;
    }
    errors.push(\`\${path}.\${name} is unknown\`);
  }
  return errors;
}

export function validateAgentRunRequest(value: unknown): { ok: true; request: AgentRunRequest } | { ok: false; message: string } {
  const errors = validateValue(document.components.schemas.AgentRunRequest!, value, "request");
  if (errors.length > 0) return { ok: false, message: errors.join("; ") };
  return { ok: true, request: value as AgentRunRequest };
}
`;
}

const spec = readFileSync(specPath, "utf8");
const operations = parseOperations(spec);
const mockHandlerIds = parseMockHandlerIds();
const protectedNamespaces = parseProtectedNamespaces();
const operationTools = parseOperationTools(spec);
const renderedOperations = renderOperations(
  operations,
  mockHandlerIds,
  protectedNamespaces,
  operationTools,
);

if (checkOnly) {
  const tempDir = mkdtempSync(join(tmpdir(), "k8s-platform-openapi-"));
  const tempSchema = join(tempDir, "schema.d.ts");
  const tempAgentSchema = join(tempDir, "agent-schema.d.ts");
  try {
    generateSchema(tempSchema);
    generateSchema(tempAgentSchema);
    if (!existsSync(schemaPath)) {
      throw new Error(`missing generated schema: ${schemaPath}`);
    }
    const expectedSchema = readFileSync(tempSchema, "utf8");
    const actualSchema = readFileSync(schemaPath, "utf8");
    if (expectedSchema !== actualSchema) {
      throw new Error(
        "generated OpenAPI schema is stale; run `node scripts/openapi-generate.mjs`",
      );
    }
    if (!existsSync(operationsPath)) {
      throw new Error(`missing generated operations: ${operationsPath}`);
    }
    if (readFileSync(operationsPath, "utf8") !== renderedOperations) {
      throw new Error(
        "generated OpenAPI operations are stale; run `node scripts/openapi-generate.mjs`",
      );
    }
    for (const [generatedPath, currentPath] of [
      [tempAgentSchema, agentSchemaPath],
    ]) {
      if (!existsSync(currentPath) || readFileSync(currentPath, "utf8") !== readFileSync(generatedPath, "utf8")) {
        throw new Error("generated agent OpenAPI schema is stale; run `node scripts/openapi-generate.mjs`");
      }
    }
    const expectedContracts = renderAgentContracts(spec);
    if (!existsSync(agentContractsPath) || readFileSync(agentContractsPath, "utf8") !== expectedContracts) {
      throw new Error("generated agent contracts are stale; run `node scripts/openapi-generate.mjs`");
    }
    console.log(
      `OpenAPI generated files are current (${operations.length} operations).`,
    );
  } finally {
    rmSync(tempDir, { recursive: true, force: true });
  }
} else {
  generateSchema(schemaPath);
  mkdirSync(agentOutDir, { recursive: true });
  generateSchema(agentSchemaPath);
  writeFileSync(operationsPath, renderedOperations);
  writeFileSync(agentContractsPath, renderAgentContracts(spec));
  console.log(
    `Generated ${schemaPath}, ${agentSchemaPath}, ${agentContractsPath}, and ${operationsPath} (${operations.length} operations).`,
  );
}
