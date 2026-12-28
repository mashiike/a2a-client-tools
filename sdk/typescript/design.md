# TypeScript reference SDK design

**Reference API · Node.js 20+ reference runner · @a2a-js/sdk v1.3.0**  
[Extension](../../docs/v0/index.md) · [SDK contract](../specification.md) · [Conformance](../../conformance/README.md)

Expose shared types, client helpers and server integration separately. Keep Express and Node-specific imports out of the client entry point. Both roles run in Node for interoperability tests. Applications can supply a browser fetch implementation.

## Start with an existing TypeScript executor

Inside [AgentExecutor.execute](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/server/agent_execution/agent_executor.ts), use the supplied RequestContext and ExecutionEventBus directly. This example pins a timer definition.

```ts
// The task has already been announced on this stream.
const view = tools.snapshot(requestContext);
const receipt = await view.invoke(eventBus, "start_timer", { seconds: 3 })
if (receipt.status === "pending") {
  const snapshot = await tools.awaitToolCalls(requestContext, {
    call_ids: [receipt.call_id],
    timeout_ms: 0
  })
  // A pending snapshot can be read again later.
}
```

Create tools once with createClientTools({ authorize, deadlinePolicy }). Mount tools.middleware() before the standard JSON-RPC handler. Use tools.definitions(requestContext) for a read-only view. Pass the bus only to invoke. Use tools.closeTask(authorizedScope, taskId) on terminal state. Neither a bus replacement nor the end of one execute call ends an interrupted task.

For clients, createClientToolsClient({ fetch }) provides prepare, handleEvent and submitResults for direct submissions. The client entry point has no Express dependency.

## Promise semantics

The Promise returned by invoke describes the duration of the SDK operation. The task-local handle in a pending receipt identifies a separate future outcome. Returning the internal completion Promise directly would make JavaScript await it and break W02.

| InvocationResult discriminator | Additional fields | Resolution point |
| --- | --- | --- |
| dispatched | none | Publication accepted, no callback |
| pending | call_id | Publication accepted, callback expected, nonblocking |
| completed | result only when requested | Successful blocking completion |
| failed | error | Validation or dispatch failure, or blocking execution failure |
| timeout | error | Blocking tool deadline elapsed |

Use a discriminated union. Keep completion promises private. A nonblocking call with a result always resolves to a pending receipt after dispatch, including when completion has already arrived. Direct callers can immediately read the stored outcome via awaitToolCalls. The harness owns scheduling, model exposure and result delivery.

Use optional boolean properties with explicit validation and defaults only for missing fields. Preserve false and zero wait budgets. Treat undefined as missing and null as a JSON value. Reject non-JSON output before serialization. Map handler exceptions to sanitized failure outcomes. Reserve rejected SDK promises for local interruption or unusable SDK state.

## Server integration

1. Advertise the URI. Check requested extensions and call [addActivatedExtension](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/server/context.ts) before response headers are committed. At admission validate every activated delta before opening SSE. In the [standard request context](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/server/agent_execution/request_context.ts) use the optional task object to identify existing tasks. The resolved userMessage.taskId can be populated even on creation. After the official handoff call register once per authorized RequestContext. It atomically publishes a fresh map for each accepted delta. Each snapshot retains its map and exposes definitionMessageId on its definitions.
2. After publishing the initial task, reserve the call before invoking eventBus.publish(AgentEvent.statusUpdate(...)). The [bus](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/server/events/execution_event_bus.ts) returns void. Normal return indicates local handoff only. A synchronous exception before handoff clears unsettled provisional state. Keep listening for submissions independently of the execute Promise.
3. Use shared authentication and bounded JSON parsing before the method middleware. Pass ordinary methods to the [official handler](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/server/transports/jsonrpc/jsonrpc_transport_handler.ts). Route only `ClientTools.SubmitResults` locally. Apply the same activation, tenant routing and task authorization policies before accessing outcomes. Validate the payload, settle once and acknowledge with the matching request ID. A failed tool still yields RPC success.
4. Settle each call once before yielding control to asynchronous work. Clear timers and notify observers. Retain outcomes for repeated reads. Use a single budget for group waits, check current readiness first, and remove listeners after any, all, expiry or local abort. An AbortSignal stops its caller's wait. Only the tool deadline or task lifetime ends the pending operation in the absence of a callback.

## Client integration

Use the [public client API](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/client/index.ts) with withA2AExtensions and sendMessageStream. Pass only changed tools and deletions on follow-ups. Preserve unrelated metadata. Translate typed events at the boundary. The [ProtoJSON codec](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/types/protojson.ts) represents alternatives with $case and value. Keep those wrappers out of extension JSON.

Reserve the call ID before invoking the handler. Start handler work without awaiting its completion in the stream loop. Observe every rejection. Pass through ordinary progress. One adapter retains handlers by tenant, task and source message until observed termination. Activated follow-ups share duplicate suppression. Check local permissions and validate arguments before execution.

Use an injected fetch function for the callback POST. The concrete transport has [callExtensionMethod](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/client/transports/json_rpc_transport.ts), but the public Client and Transport interfaces do not expose it. Avoid deep imports. Share endpoint, tenant and credential policy with the A2A client. Check the JSON-RPC envelope and ID even on HTTP success. Retry ambiguous transport failures with the stored outcome without executing the handler again.

## Verification

Run TT, TG as client and GT as server, plus S01–S06. Use controlled handler release to detect accidental Promise adoption in W02. Verify that W03 sends null on the wire and omits the local value, W05 preserves null and S02 removes stale wait listeners. Test the middleware with both ordinary streamed requests and independent callback requests.


Use `await client.submitResults({taskId, results})` for one POST. It returns `Rejection[]` with `index` and `reason` and throws on request failure. The local submitResult convenience function sends one entry using the same method and throws `SubmissionRejected` with the entry’s `reason` on rejection.
