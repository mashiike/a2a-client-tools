# Go reference SDK design

**Proposed API · Go 1.26 · a2a-go/v2 v2.9.0**  
[Extension](../../docs/v1/index.md) · [SDK contract](../specification.md) · [Conformance](../../conformance/README.md)

## Start with an existing Go executor

The host already has an [ExecutorContext and an iter.Seq2 event stream](https://pkg.go.dev/github.com/a2aproject/a2a-go/v2/a2asrv#AgentExecutor). Keep iteration under the caller's control. The following names are proposed for the reference implementation. They have not been compiled.

| Integration point | Proposed Go surface |
| --- | --- |
| HTTP setup | Create one clienttools.Server with host authorization and deadline options. WrapHandler(next http.Handler) routes callbacks. |
| Executor entry | server.Definitions(ctx, execCtx) returns a copy of the task definitions and an error. |
| Sequential invocation | server.Invoke(ctx, execCtx, yield, name, args) returns (Result, error). Pass the iterator's existing yield function directly. |
| Caller already multiplexes events | server.Prepare(ctx, execCtx, name, args) returns a prepared call and error. The caller forwards call.Event() through its existing loop, then calls call.Dispatched(ctx) for the mode-specific result or call.FailDispatch(err) if forwarding failed before handoff. |
| Local waits | server.AwaitToolCalls(ctx, taskID, request) returns an ordered snapshot or failure. Provide the local tool definition separately. |
| Task termination | server.CloseTask(ctx, taskID) releases waiters and retires the authorized task state. |

The convenience invocation uses the prepared-call path. A prepared call reserves correlation before exposing the event. Its deadline starts at handoff. Preserve an outcome that arrives before handoff confirmation. If a send fails without settlement, remove provisional state and return no usable promise.

### Iterator rules

Only the iterator owner calls yield, serially. Emit the initial Task before any invocation. On the sequential path yield the WORKING event, then wait only when required. Serve callbacks independently on the HTTP path. A false return from yield ends iteration immediately. Propagate a stop indication through the Go error channel so the executor returns without yielding again. The event was already handed to the consumer. Neither boolean value confirms remote delivery. An already submitted call can still settle under its task deadline.

Concurrent callers can use the prepared path to feed an existing event loop. Perform any blocking wait outside the loop that must forward events. The SDK does not require a separate event pump or a scheduling policy.

## Task and HTTP integration

Advertise the extension and use [ExtensionsFrom, Requested and Activate](https://github.com/a2aproject/a2a-go/blob/v2.9.0/a2asrv/extensions.go). Validate initial metadata at request admission so invalid catalogs can return Invalid params before SSE begins. In the standard executor context, StoredTask distinguishes an existing task from an initial request. TaskID alone is already populated. Initialize once using the authorized task identity, including tenant where applicable. Reuse the catalog across executions and ignore subsequent tools before decoding. Never retain yield in task state. An execution ending for user input leaves the task open.

The [official JSON-RPC handler](https://github.com/a2aproject/a2a-go/blob/v2.9.0/a2asrv/jsonrpc.go) rejects unknown methods. Place the method router behind shared authentication. Inspect a bounded request envelope, restore the body for the standard handler and leave the response writer intact for SSE. Intercept only `ClientTools.SubmitResult`. Check activation, tenant and task authorization explicitly on this path. Do not assume downstream interceptors ran. Echo the request ID and return an empty result or a protocol error.

## Values and outcomes

- Definition uses string name and description, JSON input schema, optional boolean pointers and an optional positive timeout in milliseconds. Decode omitted flags as true, preserve explicit false, and reject explicit null for flags before applying defaults.
- Handler input and result values use json.RawMessage. Zero-length output denotes absence. The bytes for JSON null denote a present value. Copy mutable byte slices at registry boundaries. Validate JSON and schema constraints before execution.
- Result carries status and only the fields allowed by the shared SDK contract. A failed validation, dispatch or execution returns a failed Result. Expiry returns timeout. Reserve the Go error channel for interrupted local waits or unusable SDK state. Never report local context cancellation as a tool timeout.
- AwaitToolCalls accepts the shared call_ids, mode and timeout_ms. Represent omitted timeout separately from zero. Return failed for an invalid group. The harness chooses whether to expose this operation.

## Completion and waiting

Use one immutable outcome and a completion signal per pending call. Protect settlement with a short critical section. Notify all waiters on the winning completion, expiry or task closure. Start the effective deadline at dispatch and stop the timer on settlement. Await groups share one wait budget. Check readiness before sleeping and take an ordered snapshot after wakeup. Context cancellation detaches one waiter. A task lifetime must survive an individual request context ending.

## A2A client adapter

Use a2aclient.AttachServiceParams to request the extension and attach the catalog to the initial message metadata without dropping unrelated entries. Consume SendStreamingMessage events in order. Reserve the call ID before handing execution to a separate goroutine. Return ordinary events to the host. Allow a local handler to return a structured failure. Keep callbacks off the stream reader.

Submit through the configured http.Client and selected endpoint with the same credential policy, version, extension and tenant. Preserve request IDs within a single exchange and correlate by task and call across exchanges. Retry ambiguous transport failures with the saved outcome only. The default client ignores history and secondary subscriptions.

## Verification

Run GG, GT as client and TG as server in the shared plan, plus S01–S06 under the race detector. In particular, force yield to stop while a producer is waiting, race a callback with expiry, and check for blocked goroutines.
