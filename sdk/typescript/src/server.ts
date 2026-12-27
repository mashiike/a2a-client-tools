import { randomUUID } from "node:crypto";
import { isDeepStrictEqual } from "node:util";
import { Extensions, Message, Role, TaskState } from "@a2a-js/sdk";
import {
  AgentEvent, ServerCallContext, defaultServerCallContextBuilder,
  type ExecutionEventBus, type RequestContext, type ServerCallContextBuilder, type User
} from "@a2a-js/sdk/server";
import { JsonRpcRequestMalformedError } from "@a2a-js/sdk/errors";
import type { SendMessageRequest } from "@a2a-js/sdk";
import type { Request, RequestHandler } from "express";
import {
  compileDelta, expectsCallback, EXTENSION_URI, failed, isJson, isNonempty, isObject,
  SUBMIT_METHOD, type AwaitResult, type CallSnapshot, type InvocationResult,
  type Outcome, type RegisteredTool, type Submission, type ToolDefinition
} from "./shared.js";

const DEFAULT_DEADLINE_MS = 30000;
const MAX_TIMER_DELAY = 2147483647;
const timeoutOutcome = { status: "timeout", error: "Tool execution deadline exceeded." } as const;

type Authorize = (context: ServerCallContext, taskId: string) => string | undefined | Promise<string | undefined>;

export interface AuthorizedScope {
  owner: string;
  tenant?: string;
}

export interface ServerOptions {
  /** Return the host's task owner key, or undefined to deny. Check tenant access here. */
  authorize: Authorize;
  deadlinePolicy?: {
    defaultMs?: number;
    maximumMs?: number;
  };
}

interface Call {
  tool: RegisteredTool;
  deadline?: number;
  stopDeadline?: () => void;
  outcome?: Outcome;
  accepted?: Submission;
  dispatched: boolean;
  observers: Set<() => void>;
}

type Versioned = RegisteredTool & { definition: Readonly<ToolDefinition & { definitionMessageId: string }> };

interface TaskTools {
  catalog: Map<string, Versioned>;
  applied: Set<string>;
  calls: Map<string, Call>;
}

export interface MiddlewareOptions {
  /** Use the same authentication and context builders as the host A2A endpoint. */
  userBuilder: (request: Request) => User | undefined | Promise<User | undefined>;
  contextBuilder?: ServerCallContextBuilder;
}

export class SubmissionError extends Error {
  constructor(readonly code: number, message: string) {
    super(message);
    this.name = "SubmissionError";
  }
}

function invalidSubmission(message: string): never {
  throw new SubmissionError(-32602, message);
}

function taskKey(scope: AuthorizedScope, taskId: string): string {
  return JSON.stringify([scope.tenant ?? "", scope.owner, taskId]);
}

function readDelta(message: SendMessageRequest["message"]) {
  if (!message?.extensions.includes(EXTENSION_URI)) return;
  const metadata: unknown = message.metadata?.[EXTENSION_URI];
  if (metadata === undefined) return;
  if (!isObject(metadata)) throw new TypeError("Invalid client tools metadata.");
  const { tools, removed } = compileDelta(metadata.tools);
  if (!tools.size && !removed.size) return;
  if (!isNonempty(message.messageId)) throw new TypeError("Missing message ID.");
  return { id: message.messageId, tools, removed };
}

function apply(task: TaskTools, delta: ReturnType<typeof readDelta>) {
  if (!delta || task.applied.has(delta.id)) return;
  const next = new Map(task.catalog);
  for (const name of delta.removed) next.delete(name);
  for (const [name, tool] of delta.tools) {
    const definition = Object.freeze({ ...tool.definition, definitionMessageId: delta.id });
    next.set(name, { definition, validate: tool.validate });
  }
  task.catalog = next;
  task.applied.add(delta.id);
}

function timerUntil(deadline: number, callback: () => void): () => void {
  let timer: ReturnType<typeof setTimeout>;
  function check() {
    const remaining = deadline - performance.now();
    if (remaining <= 0) callback();
    else timer = setTimeout(check, Math.min(remaining, MAX_TIMER_DELAY));
  }
  // Always yield on the first check so the caller can install cleanup.
  timer = setTimeout(check, Math.max(0, Math.min(deadline - performance.now(), MAX_TIMER_DELAY)));
  return () => clearTimeout(timer);
}

function settle(call: Call, outcome: Outcome): void {
  if (call.outcome) return;
  call.outcome = outcome;
  call.stopDeadline?.();
  for (const wake of call.observers) wake();
}

function expire(call: Call): void {
  if (call.deadline !== undefined && performance.now() >= call.deadline) settle(call, timeoutOutcome);
}

function waitFor(calls: readonly Call[], ready: () => boolean, options: {
  signal?: AbortSignal;
  budget?: number;
}): Promise<void> {
  const { signal, budget } = options;
  signal?.throwIfAborted();
  if (ready() || budget === 0) return Promise.resolve();
  return new Promise<void>((resolve, reject) => {
    let stopTimer: (() => void) | undefined;
    function cleanup() {
      stopTimer?.();
      for (const call of calls) call.observers.delete(check);
      signal?.removeEventListener("abort", abort);
    }
    function finish() {
      cleanup();
      resolve();
    }
    function check() {
      if (ready()) finish();
    }
    function abort() {
      cleanup();
      reject(signal?.reason);
    }
    for (const call of calls) call.observers.add(check);
    signal?.addEventListener("abort", abort, { once: true });
    if (budget !== undefined) stopTimer = timerUntil(performance.now() + budget, finish);
  });
}

export function createClientTools({ authorize, deadlinePolicy }: ServerOptions) {
  const defaultMs = deadlinePolicy?.defaultMs ?? DEFAULT_DEADLINE_MS;
  const maximumMs = deadlinePolicy?.maximumMs ?? Number.MAX_SAFE_INTEGER;
  if (![defaultMs, maximumMs].every(value => Number.isSafeInteger(value) && value > 0)) {
    throw new TypeError("Deadline policy must use positive safe integer milliseconds.");
  }

  const tasks = new Map<string, TaskTools>();
  const admitted = new WeakMap<ServerCallContext, ReturnType<typeof readDelta>>();
  const requests = new WeakMap<RequestContext, { key: string; task: TaskTools | undefined }>();

  async function authorizedScope(context: ServerCallContext, taskId: string): Promise<AuthorizedScope | undefined> {
    const owner = await authorize(context, taskId);
    if (owner === undefined) return;
    return context.tenant === undefined ? { owner } : { owner, tenant: context.tenant };
  }

  // Call synchronously in the handler before returning the upstream generator.
  function admit(request: SendMessageRequest, context: ServerCallContext, streaming: boolean): void {
    if (!streaming || !context.requestedExtensions?.includes(EXTENSION_URI)) return;
    try {
      admitted.set(context, readDelta(request.message));
    } catch {
      throw new JsonRpcRequestMalformedError({ message: "Invalid client tools delta." });
    }
    context.addActivatedExtension(EXTENSION_URI);
  }

  /** Register the executor context after handing off its initial Task event. */
  async function register(context: RequestContext): Promise<AuthorizedScope | undefined> {
    const scope = await authorizedScope(context.context, context.taskId);
    if (!scope) return;
    const key = taskKey(scope, context.taskId);
    if (requests.has(context)) return scope;
    if (!context.task && !tasks.has(key)) {
      tasks.set(key, { catalog: new Map(), applied: new Set(), calls: new Map() });
    }
    const task = tasks.get(key);
    if (task) apply(task, admitted.get(context.context));
    admitted.delete(context.context);
    requests.set(context, { key, task: tasks.get(key) });
    return scope;
  }

  function getTask(context: RequestContext): TaskTools | undefined {
    const registration = requests.get(context);
    if (registration && tasks.get(registration.key) === registration.task) return registration.task;
  }

  function snapshot(context: RequestContext) {
    const catalog = context.context.activatedExtensions?.includes(EXTENSION_URI)
      ? getTask(context)?.catalog : undefined;
    return Object.freeze({
      definitions: Object.freeze(Array.from(catalog?.values() ?? [], tool => tool.definition)),
      invoke: (bus: ExecutionEventBus, name: string, args: unknown, signal?: AbortSignal) =>
        dispatch(context, bus, catalog?.get(name), name, args, signal)
    });
  }

  function definitions(context: RequestContext) {
    return snapshot(context).definitions;
  }

  function invoke(context: RequestContext, bus: ExecutionEventBus, name: string, args: unknown, signal?: AbortSignal) {
    return snapshot(context).invoke(bus, name, args, signal);
  }

  async function dispatch(
    context: RequestContext, bus: ExecutionEventBus, tool: Versioned | undefined,
    name: string, args: unknown, signal?: AbortSignal
  ): Promise<InvocationResult> {
    signal?.throwIfAborted();
    const task = getTask(context);
    if (!task || !tool || !context.context.activatedExtensions?.includes(EXTENSION_URI)) {
      return failed("Client tool is unavailable.");
    }
    try {
      if (!isObject(args) || !isJson(args) || !tool.validate(args)) {
        return failed("Invalid tool arguments.");
      }
    } catch {
      return failed("Tool arguments could not be validated.");
    }

    const callId = randomUUID();
    const call: Call = { tool, dispatched: false, observers: new Set() };
    const callback = expectsCallback(tool.definition);
    task.calls.set(callId, call);
    if (callback) {
      call.deadline = performance.now() + Math.min(tool.definition.timeoutMs ?? defaultMs, maximumMs);
      call.stopDeadline = timerUntil(call.deadline, () => settle(call, timeoutOutcome));
    }

    try {
      bus.publish(AgentEvent.statusUpdate({
        taskId: context.taskId,
        contextId: context.contextId,
        status: {
          state: TaskState.TASK_STATE_WORKING,
          timestamp: undefined,
          message: Message.fromJSON({
            messageId: randomUUID(),
            taskId: context.taskId,
            contextId: context.contextId,
            role: Role.ROLE_AGENT,
            extensions: [EXTENSION_URI],
            parts: [{ data: { type: "client_tool_call", definitionMessageId: tool.definition.definitionMessageId, callId, name, arguments: structuredClone(args) } }]
          })
        },
        metadata: undefined
      }));
    } catch {
      if (!call.accepted) {
        call.stopDeadline?.();
        task.calls.delete(callId);
        return failed("Client tool dispatch failed.");
      }
    }

    call.dispatched = true;
    if (!callback) {
      task.calls.delete(callId);
      return { status: "dispatched" };
    }
    if (tool.definition.blocking === false) return { status: "pending", call_id: callId };

    expire(call);
    await waitFor([call], () => call.outcome !== undefined, signal === undefined ? {} : { signal });
    return structuredClone(call.outcome!);
  }

  async function awaitToolCalls(context: RequestContext, args: unknown, signal?: AbortSignal): Promise<AwaitResult> {
    signal?.throwIfAborted();
    if (!isObject(args)) return failed("Invalid await_tool_calls arguments.");
    const { call_ids, mode = "all", timeout_ms = DEFAULT_DEADLINE_MS } = args;
    if (!Array.isArray(call_ids) || call_ids.length === 0 || !Array.from(call_ids).every(isNonempty) ||
      new Set(call_ids).size !== call_ids.length || (mode !== "all" && mode !== "any") ||
      typeof timeout_ms !== "number" || !Number.isInteger(timeout_ms) || timeout_ms < 0) {
      return failed("Invalid await_tool_calls arguments.");
    }
    const task = getTask(context);
    const calls: Call[] = [];
    for (const id of call_ids as string[]) {
      const call = task?.calls.get(id);
      if (!call?.dispatched || call.tool.definition.blocking !== false || call.tool.definition.returnsResult === false) {
        return failed("Unknown or ineligible tool call handle.");
      }
      calls.push(call);
    }
    calls.forEach(expire);
    const settled = (call: Call) => call.outcome !== undefined;
    const options = signal === undefined ? { budget: timeout_ms } : { budget: timeout_ms, signal };
    await waitFor(calls, () => mode === "any" ? calls.some(settled) : calls.every(settled), options);
    calls.forEach(expire);
    const results: CallSnapshot[] = calls.map((call, index) => ({
      ...(call.outcome ? structuredClone(call.outcome) : { status: "pending" }),
      call_id: call_ids[index] as string
    }));
    return { results };
  }

  function closeTask(scope: AuthorizedScope, taskId: string): void {
    const key = taskKey(scope, taskId);
    const task = tasks.get(key);
    if (!task) return;
    tasks.delete(key);
    for (const call of task.calls.values()) settle(call, failed("Task closed before the tool settled."));
  }

  function acceptResults(scope: AuthorizedScope, taskId: string, results: unknown[]) {
    if (!tasks.has(taskKey(scope, taskId)) || !results.length) invalidSubmission("Invalid task or results.");
    const rejected: number[] = [];
    results.forEach((entry, index) => {
      try {
        if (!isObject(entry)) invalidSubmission("Invalid result entry.");
        acceptResult(scope, { ...entry, taskId, tenant: scope.tenant });
      } catch (error) {
        if (!(error instanceof SubmissionError)) throw error;
        rejected.push(index);
      }
    });
    return { rejected };
  }

  function acceptResult(scope: AuthorizedScope, params: unknown): void {
    if (!isObject(params) || !isNonempty(params.taskId) || !isNonempty(params.callId) ||
      (params.tenant !== undefined && typeof params.tenant !== "string") ||
      (params.tenant ?? "") !== (scope.tenant ?? "")) {
      invalidSubmission("Invalid tool callback parameters.");
    }
    const call = tasks.get(taskKey(scope, params.taskId))?.calls.get(params.callId);
    if (!call || !expectsCallback(call.tool.definition)) invalidSubmission("Unknown or ineligible tool call.");

    const identity = { taskId: params.taskId, callId: params.callId };
    let submission: Submission;
    let outcome: Outcome;
    if (params.status === "completed" && !Object.hasOwn(params, "error")) {
      if (call.tool.definition.returnsResult === false) {
        if (Object.hasOwn(params, "result")) invalidSubmission("Completion-only callbacks must omit result.");
        submission = { ...identity, status: "completed" };
        outcome = { status: "completed" };
      } else {
        if (!Object.hasOwn(params, "result") || !isJson(params.result)) invalidSubmission("Expected a JSON result.");
        const result = structuredClone(params.result);
        submission = { ...identity, status: "completed", result };
        outcome = { status: "completed", result };
      }
    } else if (params.status === "failed" && !Object.hasOwn(params, "result") &&
      isObject(params.error) && isNonempty(params.error.code) && isNonempty(params.error.message)) {
      submission = { ...identity, status: "failed", error: { code: params.error.code, message: params.error.message } };
      outcome = failed("Client tool reported an execution failure.");
    } else {
      invalidSubmission("Invalid tool callback outcome.");
    }

    expire(call);
    if (call.accepted && isDeepStrictEqual(call.accepted, submission)) return;
    if (call.outcome) invalidSubmission("Tool call has already settled.");
    call.accepted = submission;
    settle(call, outcome);
  }

  function middleware({ userBuilder, contextBuilder = defaultServerCallContextBuilder }: MiddlewareOptions): RequestHandler {
    return async (req, res, next) => {
      const body: unknown = req.body;
      if (req.method !== "POST" || !isObject(body) || body.method !== SUBMIT_METHOD) {
        next();
        return;
      }

      const id = body.id === null || typeof body.id === "string" || typeof body.id === "number" ? body.id : null;
      try {
        if (body.jsonrpc !== "2.0" || !Object.hasOwn(body, "id") || id !== body.id) {
          throw new SubmissionError(-32600, "Invalid JSON-RPC request.");
        }
        const requestedVersion = req.header("A2A-Version");
        if (requestedVersion !== "1.0") throw new SubmissionError(-32009, "Unsupported A2A version.");
        const extensions = Extensions.parseServiceParameter(req.header("A2A-Extensions"));
        if (!extensions?.includes(EXTENSION_URI)) throw new SubmissionError(-32008, "Client tools extension is required.");
        const params = body.params;
        if (!isObject(params) || !isNonempty(params.taskId) ||
          !Array.isArray(params.results) || !params.results.length ||
          (params.tenant !== undefined && typeof params.tenant !== "string")) {
          invalidSubmission("Invalid tool callback parameters.");
        }

        const user = await userBuilder(req);
        const context = contextBuilder({ extensions, user, headers: req.headers, requestedVersion });
        if (typeof params.tenant === "string" && params.tenant !== "" && context.tenant === undefined) {
          context.setTenant(params.tenant);
        }
        const scope = await authorizedScope(context, params.taskId);
        if (!scope) throw new SubmissionError(-32001, "Tool call is unavailable.");
        context.addActivatedExtension(EXTENSION_URI);
        res.setHeader("A2A-Extensions", EXTENSION_URI);
        const result = acceptResults(scope, params.taskId, params.results);
        res.json({ jsonrpc: "2.0", id, result });
      } catch (error) {
        const rpcError = error instanceof SubmissionError
          ? { code: error.code, message: error.message }
          : { code: -32603, message: "Tool callback failed." };
        res.json({ jsonrpc: "2.0", id, error: rpcError });
      }
    };
  }

  return { admit, register, snapshot, authorizedScope, definitions, invoke, awaitToolCalls, closeTask, acceptResult, acceptResults, middleware };
}
