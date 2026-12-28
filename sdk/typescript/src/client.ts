import { Extensions, Role, TaskState, type Message, type SendMessageRequest, type StreamResponse } from "@a2a-js/sdk";
import {
  ServiceParameters, withA2AExtensions, withA2AVersion, type Client, type RequestOptions
} from "@a2a-js/sdk/client";
import {
  compileDelta, type Deletion, type RegisteredTool, expectsCallback, EXTENSION_URI, isJson, isNonempty, isObject, SUBMIT_METHOD,
  type JsonObject, type Submission, type SubmitResultsParams, type ToolCall, type ToolDefinition, type Rejection
} from "./shared.js";

export interface LocalTool {
  definition: ToolDefinition;
  handle: (call: ToolCall, signal: AbortSignal) => unknown | Promise<unknown>;
  allow?: (call: ToolCall, signal: AbortSignal) => boolean | Promise<boolean>;
}

export interface ClientOptions {
  endpoint: string;
  tenant?: string;
  fetch?: typeof fetch;
  headers?: HeadersInit;
  onError?: (error: Error, call: Readonly<ToolCall>) => void;
}

export interface PrepareOptions {
  /** Set false for read-only streams such as subscriptions. */
  execute?: boolean;
  signal?: AbortSignal;
  headers?: HeadersInit;
  tenant?: string;
}

export interface PreparedClientTools {
  message: Message;
  handleParts: (event: StreamResponse) => ToolCall[];
  handleEvent: (event: StreamResponse) => ToolCall | undefined;
  stop: () => void;
}

export class ToolExecutionError extends Error {
  constructor(readonly code: string, message: string) {
    super(message);
    this.name = "ToolExecutionError";
  }
}

export class SubmissionRejected extends Error {
  constructor(readonly code: number | undefined, readonly reason?: Rejection["reason"]) {
    super("The agent rejected the tool callback.");
    this.name = "SubmissionRejected";
  }
}

function isTerminal(state: TaskState | undefined): boolean {
  return state === TaskState.TASK_STATE_COMPLETED || state === TaskState.TASK_STATE_FAILED ||
    state === TaskState.TASK_STATE_REJECTED || state === TaskState.TASK_STATE_CANCELED;
}

function sanitize(value: string, fallback: string): string {
  return value.replace(/[\x00-\x1f\x7f]/g, " ").trim().slice(0, 512) || fallback;
}

function callbackFailure(error: unknown): { code: string; message: string } {
  if (error instanceof ToolExecutionError) {
    return { code: sanitize(error.code, "TOOL_FAILED"), message: sanitize(error.message, "Client tool failed.") };
  }
  return { code: "TOOL_FAILED", message: "Client tool failed." };
}

function decodeCalls(event: StreamResponse, task: { id: string; contextId: string }): ToolCall[] {
  const payload = event.payload;
  if (payload?.$case !== "statusUpdate") return [];
  const { taskId, contextId, status } = payload.value;
  if (taskId !== task.id || contextId !== task.contextId || status?.state !== TaskState.TASK_STATE_WORKING) return [];
  const message = status.message;
  if (message?.role !== Role.ROLE_AGENT || message.taskId !== taskId || message.contextId !== contextId ||
    !message.extensions.includes(EXTENSION_URI)) return [];
  const calls: ToolCall[] = [];
  for (const part of message.parts) {
    if (part.content?.$case !== "data") continue;
    const data: unknown = part.content.value;
    if (!isObject(data) || data.type !== "client_tool_call" || !isNonempty(data.name) ||
      !isNonempty(data.callId) || !isNonempty(data.definitionMessageId) ||
      !isObject(data.arguments) || !isJson(data.arguments)) continue;
    calls.push({ taskId, contextId, definitionMessageId: data.definitionMessageId,
      callId: data.callId, name: data.name, arguments: structuredClone(data.arguments) });
  }
  return calls;
}

function combineSignals(signal: AbortSignal | undefined, timeoutMs: number): {
  signal: AbortSignal;
  cleanup: () => void;
} {
  const controller = new AbortController();
  const abort = () => controller.abort(signal?.reason);
  if (signal?.aborted) abort();
  else signal?.addEventListener("abort", abort, { once: true });
  const timer = setTimeout(() => controller.abort(new Error("Tool callback deadline exceeded.")), timeoutMs);
  return {
    signal: controller.signal,
    cleanup: () => {
      clearTimeout(timer);
      signal?.removeEventListener("abort", abort);
    }
  };
}

function pause(ms: number, signal: AbortSignal): Promise<void> {
  if (signal.aborted) return Promise.resolve();
  return new Promise(resolve => {
    const timer = setTimeout(finish, ms);
    function finish() {
      clearTimeout(timer);
      signal.removeEventListener("abort", finish);
      resolve();
    }
    signal.addEventListener("abort", finish, { once: true });
  });
}

export function createClientToolsClient(options: ClientOptions) {
  type Version = { catalog: Map<string, RegisteredTool>; handlers: Map<string, Pick<LocalTool, "handle" | "allow">> };
  type LocalTask = { versions: Map<string, Version>; handled: Set<string> };
  const tasks = new Map<string, LocalTask>();
  const fetchImpl = options.fetch ?? globalThis.fetch;
  const configuredHeaders = new Headers(options.headers);

  function requestHeaders(overrides?: HeadersInit): Headers {
    const headers = new Headers(configuredHeaders);
    new Headers(overrides).forEach((value, key) => headers.set(key, value));
    headers.set("A2A-Version", "1.0");
    const extensions = Extensions.parseServiceParameter(headers.get("A2A-Extensions") ?? undefined) ?? [];
    headers.set("A2A-Extensions", Extensions.toServiceParameter(Array.from(new Set([...extensions, EXTENSION_URI]))));
    return headers;
  }

  async function submitResult(submission: Submission, optionsForCall: { headers?: HeadersInit; signal?: AbortSignal } = {}): Promise<void> {
    const { taskId, tenant, ...item } = submission;
    const rejected = await submitResults({ taskId, ...(tenant === undefined ? {} : { tenant }), results: [item] }, optionsForCall);
    if (rejected.length) throw new SubmissionRejected(undefined, rejected[0]!.reason);
  }

  async function submitResults(submission: SubmitResultsParams, optionsForCall: { headers?: HeadersInit; signal?: AbortSignal } = {}): Promise<Rejection[]> {
    if (!submission.taskId || !submission.results.length) throw new TypeError("Expected a task and nonempty results.");
    const id = globalThis.crypto.randomUUID();
    const headers = requestHeaders(optionsForCall.headers);
    headers.set("Content-Type", "application/json");
    headers.set("Accept", "application/json");
    const tenant = options.tenant ?? submission.tenant;
    if (options.tenant !== undefined && submission.tenant !== undefined && submission.tenant !== options.tenant) {
      throw new TypeError("Callback tenant differs from the configured tenant.");
    }
    const params = tenant === undefined ? submission : { ...submission, tenant };
    if (!isJson(params)) throw new TypeError("Callback parameters must be JSON.");
    const init: RequestInit = {
      method: "POST",
      headers,
      redirect: "error",
      body: JSON.stringify({ jsonrpc: "2.0", method: SUBMIT_METHOD, id, params })
    };
    if (optionsForCall.signal !== undefined) init.signal = optionsForCall.signal;
    const response = await fetchImpl(options.endpoint, init);
    const body: unknown = await response.json().catch(() => undefined);
    if (isObject(body) && body.jsonrpc === "2.0" && body.id === id) {
      if (!Object.hasOwn(body, "result") && isObject(body.error) && Number.isInteger(body.error.code) &&
        typeof body.error.message === "string") {
        throw new SubmissionRejected(body.error.code as number);
      }
      if (response.ok && !Object.hasOwn(body, "error") && isObject(body.result)) {
        const rejected = body.result.rejected;
        if (Array.isArray(rejected) && rejected.every((item, i) =>
            isObject(item) && typeof item.index === "number" && Number.isInteger(item.index) &&
            item.index >= 0 && item.index < submission.results.length &&
            (!i || item.index > rejected[i - 1].index) &&
            (item.reason === "invalid" || item.reason === "unavailable"))) return rejected;
      }
    }
    if (response.status >= 400 && response.status < 500 && response.status !== 408 && response.status !== 429) {
      throw new SubmissionRejected(undefined);
    }
    throw new Error("The tool callback acknowledgement could not be verified.");
  }

  function prepare(message: Message, tools: readonly (LocalTool | Deletion)[], settings: PrepareOptions = {}): PreparedClientTools {
    const expectedTaskId = message.taskId;
    const expectedContextId = message.contextId;
    const { tools: catalog, removed } = compileDelta(tools.map(t => "definition" in t ? t.definition : t));
    const handlers = new Map<string, Pick<LocalTool, "handle" | "allow">>();
    for (const tool of tools) if ("definition" in tool) {
      handlers.set(tool.definition.name, { ...tool });
    }
    const prepared = { ...message };
    const extension = message.metadata?.[EXTENSION_URI] as unknown;
    const metadata = isObject(extension) ? { ...extension } : {};
    delete metadata.tools;
    if (tools.length) {
      if (!message.messageId) throw new TypeError("Missing message ID.");
      metadata.tools = [
        ...Array.from(catalog.values(), ({ definition }) => definition),
        ...Array.from(removed, name => ({ name, deleted: true }))
      ];
      prepared.extensions = Array.from(new Set([...message.extensions, EXTENSION_URI]));
    }
    if (tools.length || isObject(extension)) {
      prepared.metadata = { ...message.metadata, [EXTENSION_URI]: metadata };
    }
    const controller = new AbortController();
    let local: LocalTask | undefined;
    let key: string | undefined;
    let task: { id: string; contextId: string } | undefined;
    function stop() {
      settings.signal?.removeEventListener("abort", stop);
      controller.abort();
    }
    if (settings.signal?.aborted) stop();
    else settings.signal?.addEventListener("abort", stop, { once: true });

    const report = (error: Error, call: ToolCall) => {
      try { options.onError?.(error, call); } catch { /* Application diagnostics do not affect tool delivery. */ }
    };

    async function execute(call: ToolCall): Promise<void> {
      const version = local?.versions.get(call.definitionMessageId);
      const registered = version?.catalog.get(call.name);
      const handler = version?.handlers.get(call.name);
      if (!registered || !handler) {
        report(new Error("Unknown client tool."), call);
        return;
      }
      const tool = registered.definition;
      const callback = expectsCallback(tool);
      const started = performance.now();
      const budget = tool.timeoutMs ?? 30000;
      const key: { taskId: string; callId: string; tenant?: string } = { taskId: call.taskId, callId: call.callId };
      if (settings.tenant !== undefined) key.tenant = settings.tenant;
      let submission: Submission;
      try {
        if (!registered.validate(call.arguments)) throw new ToolExecutionError("INVALID_ARGUMENTS", "Invalid tool arguments.");
        if (handler.allow && !await handler.allow(structuredClone(call), controller.signal)) {
          throw new ToolExecutionError("DENIED", "Permission denied.");
        }
        controller.signal.throwIfAborted();
        const result = await handler.handle(structuredClone(call), controller.signal);
        const value = tool.returnsResult === false ? null : result;
        if (!isJson(value)) throw new ToolExecutionError("INVALID_RESULT", "Tool returned a non-JSON result.");
        submission = { ...key, result: structuredClone(value) };
      } catch (error) {
        if (controller.signal.aborted) return;
        const failure = callbackFailure(error);
        if (!callback) {
          report(new ToolExecutionError(failure.code, failure.message), call);
          return;
        }
        submission = { ...key, error: failure.code };
      }
      if (!callback) return;

      for (let attempt = 0; attempt < 4 && !controller.signal.aborted; attempt++) {
        const remaining = budget - (performance.now() - started);
        if (attempt > 0 && remaining <= 0) break;
        const timed = combineSignals(controller.signal, attempt === 0 ? 2000 : Math.min(remaining, 2000));
        try {
          const requestOptions: { headers?: HeadersInit; signal: AbortSignal } = { signal: timed.signal };
          if (settings.headers !== undefined) requestOptions.headers = settings.headers;
          await submitResult(submission, requestOptions);
          return;
        } catch (error) {
          if (error instanceof SubmissionRejected) {
            report(error, call);
            return;
          }
        } finally {
          timed.cleanup();
        }
        if (attempt < 3) await pause(Math.min(Math.max(0, budget - (performance.now() - started)), 50 * 2 ** attempt), controller.signal);
      }
      if (!controller.signal.aborted) report(new Error("Tool callback could not be delivered."), call);
    }

    function finish() {
      if (key && tasks.get(key) === local) tasks.delete(key);
      stop();
    }

    function handleParts(event: StreamResponse): ToolCall[] {
      const payload = event.payload;
      if (payload?.$case === "task" && task === undefined) {
        const { id, contextId, status } = payload.value;
        if (isNonempty(id) && isNonempty(contextId) &&
          (!expectedTaskId || id === expectedTaskId) && (!expectedContextId || contextId === expectedContextId)) {
          task = { id, contextId };
          key = JSON.stringify([settings.tenant ?? options.tenant ?? "", id]);
          if (settings.execute !== false && !controller.signal.aborted) {
            local = tasks.get(key) ?? { versions: new Map(), handled: new Set() };
            tasks.set(key, local);
            if (tools.length && !local.versions.has(message.messageId)) {
              local.versions.set(message.messageId, { catalog, handlers });
            }
          }
          if (isTerminal(status?.state)) finish();
        }
      }
      if (!task) return [];
      if (payload?.$case === "statusUpdate" && payload.value.taskId === task.id &&
        payload.value.contextId === task.contextId && isTerminal(payload.value.status?.state)) finish();
      const calls = decodeCalls(event, task);
      for (const call of calls) {
        if (!local || controller.signal.aborted || local.handled.has(call.callId)) continue;
        if (!local.versions.has(call.definitionMessageId)) {
          report(new Error("Unknown definition message."), call);
          continue;
        }
        local.handled.add(call.callId);
        void execute(structuredClone(call)).catch(() => report(new Error("Tool handling failed."), call));
      }
      return calls;
    }

    // Preserve the original single-call return type while dispatching every part.
    function handleEvent(event: StreamResponse) {
      return handleParts(event)[0];
    }

    return { message: prepared, handleParts, handleEvent, stop };
  }

  async function* sendMessageStream(
    client: Client,
    params: SendMessageRequest,
    tools: readonly (LocalTool | Deletion)[],
    requestOptions: RequestOptions = {}
  ): AsyncGenerator<StreamResponse, void, undefined> {
    if (!params.message) throw new TypeError("An A2A message is required.");
    if (client.transport.protocolName !== "JSONRPC" || client.protocolVersion !== "1.0") {
      throw new TypeError("Client Tools requires the A2A 1.0 JSON-RPC binding.");
    }
    // Resolve the tenant once for both requests. The selected interface's tenant is passed to this helper.
    const tenant = options.tenant ?? params.tenant;
    if (options.tenant !== undefined && params.tenant && params.tenant !== options.tenant) {
      throw new TypeError("Message tenant differs from the configured tenant.");
    }
    const headers = requestHeaders(requestOptions.serviceParameters);
    const outbound = Object.fromEntries(headers.entries());
    const extensions = Extensions.parseServiceParameter(outbound["a2a-extensions"]) ?? [EXTENSION_URI];
    delete outbound["a2a-version"];
    delete outbound["a2a-extensions"];
    const serviceParameters = ServiceParameters.createFrom(outbound, withA2AExtensions(...extensions), withA2AVersion("1.0"));
    const sessionSettings: PrepareOptions = { headers, tenant };
    if (requestOptions.signal !== undefined) sessionSettings.signal = requestOptions.signal;
    const session = prepare(params.message, tools, sessionSettings);
    try {
      for await (const event of client.sendMessageStream(
        { ...params, message: session.message, tenant },
        { ...requestOptions, serviceParameters }
      )) {
        session.handleEvent(event);
        yield event;
      }
    } finally {
      session.stop();
    }
  }

  return { prepare, submitResult, submitResults, sendMessageStream };
}
