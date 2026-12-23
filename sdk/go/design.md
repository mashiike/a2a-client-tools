# Go reference SDK design

**Proposed API · Go 1.26 · a2a-go/v2 v2.9.0**  
[Extension](../../docs/v1/index.md) · [SDK contract](../specification.md) · [Conformance](../../conformance/README.md)

Use one module at `sdk/go` with package `clienttools`. Both peers can use it independently. API names describe planned behavior and have not been compiled.

## Public surface

| Entry point | Responsibility |
| --- | --- |
| NewServer(options) | Own task registries, default deadline, upper bound and host authorization hook. |
| Server.WrapHandler(next http.Handler) http.Handler | Route the callback at the A2A endpoint. |
| Server.Bind(ctx, task, publisher) | Return task-scoped Tools after authorization and catalog validation. Rebind on accepted follow-ups. |
| Tools.Definitions() | Return a defensive copy of the effective definitions. |
| Tools.Invoke(ctx context.Context, name string, args json.RawMessage) | Return an invocation Result and an optional Go error as described below. |
| Tools.AwaitToolCalls(ctx, request) | Return an ordered snapshot or a failed request. Expose the corresponding local tool definition separately. |
| Server.CloseTask(scope, taskID) | Release waiters and remove the registry at terminal state. |
| NewClient(options), Client.Prepare, Client.HandleEvent | Attach definitions, recognize calls and dispatch local handlers. |
| Client.SubmitResult(ctx, submission) | Send a callback directly for hosts that manage execution themselves. |

Here scope is the host's authorized task namespace, including the selected tenant when present. A publisher accepts one A2A event and reports whether dispatch succeeded. The host controls the lifetime of each binding. The SDK does not schedule other invocations.

## Values and outcomes

- Definition uses string name and description, JSON input schema, optional boolean pointers and an optional positive timeout in milliseconds. Decode omitted flags as true, preserve explicit false, and reject explicit null for flags before applying defaults.
- Handler input and result values use json.RawMessage. Zero-length output denotes absence. The bytes for JSON null denote a present value. Copy mutable byte slices at registry boundaries. Validate JSON and schema constraints before execution.
- Result carries status and only the fields allowed by the shared SDK contract. A failed validation, dispatch or execution returns a failed Result. Expiry returns timeout. Reserve the Go error channel for interrupted local waits or unusable SDK state. Never report local context cancellation as a tool timeout.
- AwaitToolCalls accepts the shared call_ids, mode and timeout_ms. Represent omitted timeout separately from zero. Return failed for an invalid group. The harness chooses whether to expose this operation.

## A2A server adapter

1. Advertise the extension on the Agent Card. Use [ExtensionsFrom, Requested and Activate](https://github.com/a2aproject/a2a-go/blob/v2.9.0/a2asrv/extensions.go) for the standard request path. Validate the entire update before applying it in task acceptance order. Store definitions across executor invocations. An executor returning for user input leaves the task open.
2. Adapt the [AgentExecutor iterator](https://pkg.go.dev/github.com/a2aproject/a2a-go/v2/a2asrv#AgentExecutor) with a single event pump. Only its owner calls yield. Forward the initial Task before any invocation. A producer hands the pump a status event and receives dispatch confirmation after yield accepts it. Never wait for a blocking tool on the only path capable of yielding its event. On early iterator exit, unblock pending publishers and report unsuccessful dispatch.
3. Register the call and capture its definition before publishing a WORKING event via a2a.NewStatusUpdateEvent. Do not hold the registry lock during publication. If a callback wins before dispatch returns, preserve it. A nonblocking promise receipt remains pending on first return. A send failure without settlement removes provisional state.
4. The [official JSON-RPC handler](https://github.com/a2aproject/a2a-go/blob/v2.9.0/a2asrv/jsonrpc.go) rejects unknown methods. Place the method router behind shared authentication. Inspect a bounded request envelope, restore the body for the standard handler and leave the response writer intact for SSE. Intercept only `ClientTools.SubmitResult`. Check activation, tenant and task authorization explicitly on this path. Do not assume downstream interceptors ran. Echo the request ID and return an empty result or a protocol error.

## Completion and waiting

Use one immutable outcome and a completion signal per pending call. Protect settlement with a short critical section. Notify all waiters on the winning completion, expiry or task closure. Start the effective deadline at dispatch and stop the timer on settlement. Await groups share one wait budget. Check readiness before sleeping and take an ordered snapshot after wakeup. Context cancellation detaches one waiter. A task lifetime must survive an individual request context ending.

## A2A client adapter

Use a2aclient.AttachServiceParams to request the extension and merge the catalog into message metadata without dropping unrelated entries. Consume SendStreamingMessage events in order. Reserve the call ID before handing execution to a separate goroutine. Return ordinary events to the host. Allow a local handler to return a structured failure. Keep callbacks off the stream reader.

Submit through the configured http.Client and selected endpoint with the same credential policy, version, extension and tenant. Preserve request IDs within a single exchange and correlate by task and call across exchanges. Retry ambiguous transport failures with the saved outcome only. The default client ignores history and secondary subscriptions.

## Verification

Run GG, GT as client and TG as server in the shared plan, plus S01–S06 under the race detector. In particular, force yield to stop while a producer is waiting, race a callback with expiry, and check for blocked goroutines. Exercise W10 at an accepted follow-up boundary because the [local manager](https://github.com/a2aproject/a2a-go/blob/v2.9.0/internal/taskexec/local_manager.go) rejects concurrent execution of the same task.
