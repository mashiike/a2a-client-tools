# TypeScript reference SDK design

**Proposed API · Node.js 20+ reference runner · @a2a-js/sdk v1.3.0**  
[Extension](../../docs/v1/index.md) · [SDK contract](../specification.md) · [Conformance](../../conformance/README.md)

Expose shared types, client helpers and server integration separately. Keep Express and Node-specific imports out of the client entry point. Both roles run in Node for interoperability tests. Applications can supply a browser fetch implementation. API names are proposals, not compiled declarations.

## Public surface

| Entry point | Responsibility |
| --- | --- |
| createServer(options) | Own task registries, deadline policy and authorization hook. |
| server.middleware() | Route the callback before the standard Express JSON-RPC handler. |
| server.bind(requestContext, eventBus) | Apply an accepted catalog and return task-scoped tools. |
| tools.definitions() | Return a read-only copy of the current catalog. |
| tools.invoke(name, args, options?) | Resolve a Promise of InvocationResult according to the execution flags. |
| tools.awaitToolCalls(request, options?) | Resolve an ordered snapshot or failed request. Provide the local tool definition separately. |
| server.closeTask(scope, taskId) | Settle pending waits and discard the terminal task registry. |
| createClient(options), client.prepare, client.handleEvent | Register handlers, prepare an outgoing message and consume invocation events. |
| client.submitResult(submission) | Submit a host-managed outcome using the configured fetch adapter. |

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

1. Advertise the URI. Check requested extensions and call [addActivatedExtension](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/server/context.ts) before response headers are committed. Read the accepted message metadata. Validate updates before merging into a Map scoped by authorized tenant and task. Replace whole definitions. Keep task state through separate user input.
2. Within [AgentExecutor.execute](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/server/agent_execution/agent_executor.ts), bind the SDK to the supplied ExecutionEventBus. Publish the initial Task first. Register each call with its effective definition before publishing AgentEvent.statusUpdate. Keep the executor active for results the caller needs. Publication failure without settlement clears provisional state.
3. Use shared authentication and bounded JSON parsing before the method middleware. Pass ordinary methods to the [official handler](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/server/transports/jsonrpc/jsonrpc_transport_handler.ts). Route only `ClientTools.SubmitResult` locally. Apply the same activation, tenant routing and task authorization policies before accessing outcomes. Validate the payload, settle once and acknowledge with the matching request ID. A failed tool still yields RPC success.
4. Settle each call once before yielding control to asynchronous work. Clear timers and notify observers. Retain outcomes for repeated reads. Use a single budget for group waits, check current readiness first, and remove listeners after any, all, expiry or local abort. An AbortSignal stops its caller's wait. Only the tool deadline or task lifetime ends the pending operation in the absence of a callback.

## Client integration

Use the [public client API](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/client/index.ts) with withA2AExtensions and sendMessageStream. Preserve unrelated metadata. Translate typed events at the boundary. The [ProtoJSON codec](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/types/protojson.ts) represents alternatives with $case and value. Keep those wrappers out of extension JSON.

Reserve the call ID before invoking the handler. Start handler work without awaiting its completion in the stream loop. Observe every rejection. Pass through ordinary progress. By default only the initiating stream dispatches local work. Check local permissions and validate arguments before execution.

Use an injected fetch function for the callback POST. The concrete transport has [callExtensionMethod](https://github.com/a2aproject/a2a-js/blob/v1.3.0/src/client/transports/json_rpc_transport.ts), but the public Client and Transport interfaces do not expose it. Avoid deep imports. Share endpoint, tenant and credential policy with the A2A client. Check the JSON-RPC envelope and ID even on HTTP success. Retry ambiguous transport failures with the stored outcome without executing the handler again.

## Verification

Run TT, TG as client and GT as server, plus S01–S06. Use controlled handler release to detect accidental Promise adoption in W02. Verify that W03 omits result, W05 preserves null and S02 removes stale wait listeners. Test the middleware with both ordinary streamed requests and independent callback requests.
