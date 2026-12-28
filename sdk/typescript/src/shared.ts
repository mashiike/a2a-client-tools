import { Ajv2020 } from "ajv/dist/2020.js";
import type { ValidateFunction } from "ajv";

export const EXTENSION_URI = "https://mashiike.github.io/experimental-ext-client-tools/v0";
export const SUBMIT_METHOD = "ClientTools.SubmitResults";

export type Json = null | boolean | number | string | Json[] | JsonObject;
export interface JsonObject { [key: string]: Json }

export interface ToolDefinition {
  name: string;
  description: string;
  inputSchema: JsonObject | boolean;
  timeoutMs?: number;
  returnsResult?: boolean;
  blocking?: boolean;
}

export interface ToolCall {
  definitionMessageId: string;
  taskId: string;
  contextId: string;
  callId: string;
  name: string;
  arguments: JsonObject;
}

export type Completed = { status: "completed"; result?: Json };
export type Failed = { status: "failed"; error: string };
export type TimedOut = { status: "timeout"; error: string };
export type Outcome = Completed | Failed | TimedOut;
export type InvocationResult = Outcome | { status: "pending"; call_id: string } | { status: "dispatched" };
export type CallSnapshot = ({ status: "pending" } | Outcome) & { call_id: string };
export interface AwaitToolCallsArgs {
  call_ids: readonly string[];
  mode?: "all" | "any";
  timeout_ms?: number;
}
export type AwaitResult = { results: CallSnapshot[] } | Failed;

export type Submission = { taskId: string; tenant?: string } & ResultEntry;
export type SubmitResultsParams = { taskId: string; tenant?: string; results: readonly ResultEntry[] };
export type Rejection = { index: number; reason: "invalid" | "unavailable" };
export type ResultEntry = { callId: string } & (
  { result: Json; error?: never } |
  { error: string; result?: never }
);

export const awaitToolCallsDefinition = {
  name: "await_tool_calls",
  description: "Read or wait for asynchronous client tool calls in the current task.",
  inputSchema: {
    type: "object",
    properties: {
      call_ids: { type: "array", items: { type: "string", minLength: 1 }, minItems: 1, uniqueItems: true },
      mode: { enum: ["all", "any"], default: "all" },
      timeout_ms: { type: "integer", minimum: 0, default: 30000 }
    },
    required: ["call_ids"],
    additionalProperties: false
  }
} satisfies ToolDefinition;

export function isObject(value: unknown): value is Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) return false;
  const prototype: unknown = Object.getPrototypeOf(value);
  return prototype === Object.prototype || prototype === null;
}

export function isJson(value: unknown, ancestors = new Set<object>()): value is Json {
  if (value === null || typeof value === "string" || typeof value === "boolean") return true;
  if (typeof value === "number") return Number.isFinite(value);
  if ((!Array.isArray(value) && !isObject(value)) || ancestors.has(value)) return false;
  if (Object.getOwnPropertySymbols(value).length) return false;
  ancestors.add(value);
  const descriptors = Object.getOwnPropertyDescriptors(value);
  const entries = Object.entries(descriptors).filter(([key]) => !Array.isArray(value) || key !== "length");
  const valid = Array.isArray(value)
    ? entries.length === value.length && entries.every(([key, descriptor], index) =>
      key === String(index) && "value" in descriptor && isJson(descriptor.value, ancestors))
    : entries.every(([, descriptor]) =>
      descriptor.enumerable && "value" in descriptor && isJson(descriptor.value, ancestors));
  ancestors.delete(value);
  return valid;
}

export interface RegisteredTool {
  definition: Readonly<ToolDefinition>;
  validate: ValidateFunction;
}

const schemaMaps = ["properties", "patternProperties", "dependentSchemas", "$defs", "definitions"];
const schemaArrays = ["prefixItems", "allOf", "anyOf", "oneOf"];
const schemaSingles = [
  "additionalProperties", "unevaluatedProperties", "propertyNames", "items", "unevaluatedItems",
  "contains", "not", "if", "then", "else", "contentSchema"
];

function checkReferences(schema: unknown): void {
  if (!isObject(schema)) return;
  for (const key of ["$ref", "$dynamicRef", "$recursiveRef"]) {
    const reference = schema[key];
    if (typeof reference === "string" && reference !== "" && !reference.startsWith("#")) {
      throw new TypeError("External schema references are unsupported.");
    }
  }
  for (const key of schemaMaps) {
    const map = schema[key];
    if (isObject(map)) Object.values(map).forEach(checkReferences);
  }
  for (const key of schemaArrays) {
    const array = schema[key];
    if (Array.isArray(array)) array.forEach(checkReferences);
  }
  for (const key of schemaSingles) checkReferences(schema[key]);
  if (isObject(schema.dependencies)) Object.values(schema.dependencies).forEach(checkReferences);
}

function freezeJson(value: unknown): void {
  if (typeof value !== "object" || value === null) return;
  Object.values(value).forEach(freezeJson);
  Object.freeze(value);
}

export function compileCatalog(tools: unknown): Map<string, RegisteredTool> {
  const catalog = new Map<string, RegisteredTool>();
  if (tools === undefined) return catalog;
  if (!Array.isArray(tools)) throw new TypeError("Tools must be an array.");

  for (const tool of tools as unknown[]) {
    if (!isObject(tool) || typeof tool.name !== "string" || tool.name.length === 0 ||
      typeof tool.description !== "string" || catalog.has(tool.name) ||
      (!isObject(tool.inputSchema) && typeof tool.inputSchema !== "boolean") ||
      !isJson(tool.inputSchema)) {
      throw new TypeError("Invalid or duplicate tool definition.");
    }
    const { name, description, inputSchema, timeoutMs, returnsResult, blocking } = tool;
    if ((timeoutMs !== undefined && (typeof timeoutMs !== "number" || !Number.isInteger(timeoutMs) || timeoutMs <= 0 || timeoutMs > 2147483647)) ||
      (returnsResult !== undefined && typeof returnsResult !== "boolean") ||
      (blocking !== undefined && typeof blocking !== "boolean")) {
      throw new TypeError("Invalid tool flags or timeout.");
    }
    checkReferences(inputSchema);
    // Give each schema its own registry. IDs may legitimately repeat between tools.
    const checker = new Ajv2020({ strict: false, ownProperties: true, validateFormats: false });
    const schema = structuredClone(inputSchema);
    const validate = checker.compile(schema);
    const definition: ToolDefinition = { name, description, inputSchema: schema };
    if (timeoutMs !== undefined) definition.timeoutMs = timeoutMs;
    if (returnsResult !== undefined) definition.returnsResult = returnsResult;
    if (blocking !== undefined) definition.blocking = blocking;
    freezeJson(definition);
    catalog.set(name, { definition, validate });
  }
  return catalog;
}

export function expectsCallback(tool: ToolDefinition): boolean {
  return tool.returnsResult !== false || tool.blocking !== false;
}

export function failed(error: string): Failed {
  return { status: "failed", error };
}

export function isNonempty(value: unknown): value is string {
  return typeof value === "string" && value.length > 0;
}

export interface Deletion { name: string; deleted: true }

export function compileDelta(entries: unknown) {
  const removed = new Set<string>();
  const definitions: unknown[] = [];
  if (entries !== undefined && !Array.isArray(entries)) throw new TypeError("Expected a tool array.");
  for (const entry of entries ?? []) {
    if (isObject(entry) && Object.hasOwn(entry, "deleted")) {
      if (entry.deleted !== true || !isNonempty(entry.name) || Object.keys(entry).length !== 2 ||
          removed.has(entry.name)) throw new TypeError("Invalid tool deletion.");
      removed.add(entry.name);
    } else definitions.push(entry);
  }
  const tools = compileCatalog(definitions);
  for (const name of removed) if (tools.has(name)) throw new TypeError("Duplicate tool name.");
  return { tools, removed };
}
