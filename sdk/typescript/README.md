# TypeScript Client Tools SDK

Node.js 20 or later. The adapter uses the public APIs of [@a2a-js/sdk 1.3.0](https://www.npmjs.com/package/@a2a-js/sdk/v/1.3.0) for A2A 1.0 JSON-RPC and SSE. Use the [wire specification](../../docs/v1/index.md) for protocol details and the [SDK contract](../specification.md) for observable behavior.

```sh
npm ci
npm test
```

| Entry point | Exports |
| --- | --- |
| `@experimental-ext-client-tools/sdk` | Extension URI, JSON and tool types, and the `awaitToolCallsDefinition` |
| `@experimental-ext-client-tools/sdk/client` | Client adapter, local handler and permission hooks, and direct callback submission |
| `@experimental-ext-client-tools/sdk/server` | Task-scoped catalogs, call dispatch and waits, and Express callback middleware |

## Server

Advertise `EXTENSION_URI` on a streaming JSON-RPC interface. Create one adapter with `createClientTools({ authorize })`. The authorization function receives the official `ServerCallContext` and task ID. Return the host's authorized owner key or `undefined` for denied access. The adapter scopes state by tenant, owner and task ID.

Mount a bounded JSON parser and `tools.middleware({ userBuilder })` at the JSON-RPC route, before the official `jsonRpcHandler`. Supply the same authentication function and custom context builder to both handlers. The middleware handles only `ClientTools.SubmitResults` requests.

In the official request handler, call `admit` synchronously before returning the stream. This selects the extension and validates each delta before opening SSE.

```ts
class RequestHandler extends DefaultRequestHandler {
  override sendMessageStream(params: SendMessageRequest, context: ServerCallContext) {
    tools.admit(params, context, true);
    return super.sendMessageStream(params, context);
  }
}
```

In the executor, publish the initial Task and call `await tools.register(requestContext)` to bind the execution context. This returns the authorized scope for closing the task. Use `tools.definitions(requestContext)` to read the catalog and invoke a named tool on the supplied event bus.

```ts
const view = tools.snapshot(requestContext);
// view.definitions includes definitionMessageId for each entry.
const receipt = await view.invoke(eventBus, "timer", { value: 7 });
if (receipt.status === "pending") {
  const snapshot = await tools.awaitToolCalls(
    requestContext,
    { call_ids: [receipt.call_id], mode: "all", timeout_ms: 2500 },
    abortSignal,
  );
  // Read the same handle again if the snapshot is still pending.
}
```

Await blocking invocations before publishing a successful terminal status. On task termination, call `tools.closeTask(scope, requestContext.taskId)` to release waits and discard task state. The host is responsible for terminal and cancellation paths. A follow-up applies its delta when register binds the accepted request. State lives in the adapter process. Route a task's stream and callbacks to the same instance.

The default tool deadline is 30 seconds. Configure `deadlinePolicy.defaultMs` and `deadlinePolicy.maximumMs` to set the fallback and cap. A signal interrupts only the wait to which it is passed.

## Client

Create the official client from a card advertising the extension. Pass the endpoint and tenant of the selected interface to the adapter. Use one fetch and credential policy for the official transport and the adapter. For browser apps the callback sender accepts an injected fetch and has no Express runtime dependency.

```ts
const local = createClientToolsClient({ endpoint, tenant, fetch: authenticatedFetch });
const tools = [{
  definition: {
    name: "timer",
    description: "Return the value after a delay.",
    inputSchema: { type: "object", properties: { value: { type: "number" } }, required: ["value"] },
    blocking: false,
  },
  allow: () => true,
  handle: async (call: ToolCall, signal: AbortSignal) => {
    await delay(200, undefined, { signal });
    return call.arguments.value;
  },
}];

for await (const event of local.sendMessageStream(a2aClient, request, tools)) {
  // Handle all A2A events, including progress during asynchronous tools.
}
```

Omitting `allow` grants permission for calls that match the registered definition. A local handler may throw `ToolExecutionError` with an explicit code and message. Only the code is transmitted. Other handler exceptions use a generic failure code. The client retries an ambiguous callback acknowledgement with the same recorded outcome, up to four attempts. The client reports delivery rejection and failures of fire-and-forget tools through `onError`.

For an application that already consumes A2A events, use `prepare` to build the message and get a session with `handleEvent` and `stop`. Pass the prepared message to the official client with `withA2AExtensions(EXTENSION_URI)`. Feed decoded events to the session and call `stop()` when done. Initiating and follow-up sends execute tools by default. Set `execute: false` for a read-only subscriber. Reuse the adapter to keep older handlers available. Pass `[]` to resume unchanged or pass `[replacement, { name: "toast", deleted: true }]` as the tools argument to sendMessageStream. Each call uses the source definition even after a change.

See the [runnable example](../../examples/typescript/README.md) for both sides.

For mixed messages, `session.handleParts(event)` dispatches all eligible calls and returns every recognized call in Part order, including previously seen IDs. The original `session.handleEvent(event)` also dispatches all eligible calls and returns the first recognized call or undefined. Use one of these entry points per event. The streaming wrapper yields the original event.

Use `await client.submitResults({taskId, results})` for one POST. It returns `Rejection[]` with `index` and `reason` and throws on request failure. The local submitResult convenience function sends one entry using the same method and throws `SubmissionRejected` with the entry’s `reason` on rejection.
