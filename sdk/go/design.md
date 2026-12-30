# Go reference SDK

**Go 1.26 · a2a-go/v2 v2.9.0**  
[Extension](../../docs/v0.1/index.md) · [SDK contract](../specification.md) · [Conformance](../../conformance/README.md)

## Server setup

Reuse the official A2A request handler and iterator-based executor.

```go
ext := clienttools.New(clienttools.WithResultAuthorization(authorize))
handler := a2asrv.NewHandler(ext.WrapExecutor(executor), ext.HandlerOption())
rpc := ext.WrapHandler(a2asrv.NewJSONRPCHandler(handler))
```

Advertise `*clienttools.Extension()` among the card's capabilities, enable streaming and mount `rpc` at the JSON-RPC endpoint. Mount the endpoint behind the host's HTTP authentication and request-size limit. The extension router reads the request envelope and passes ordinary methods to the original handler with the body restored and the response writer intact. The `authorize` hook receives the authenticated request, tenant and task ID and applies the host task authorization policy. Without a hook, submissions are denied.

Inside the executor, obtain `session := clienttools.FromContext(ctx)`. Pairs of application and tool events go through the same serialized iterator. Yield the initial Task before invoking any tools. For example, an executor can yield `a2a.NewSubmittedTask(execCtx, execCtx.Message)` when `execCtx.StoredTask == nil`.

| Operation | Go API |
| --- | --- |
| Inspect the effective catalog | `session.Definitions()` |
| Invoke a registered name | `session.Invoke(ctx, name, args)` |
| Read asynchronous outcomes | `session.AwaitToolCalls(ctx, request)` |
| Obtain the local await definition | `clienttools.AwaitToolDefinition()` |
| Retire a task through a host lifecycle hook | `ext.CloseTask(tenant, taskID)` |

The handler option validates every activated delta before SSE begins. The executor wrapper commits it at the official handoff, before calling the application. The local manager in v2.9.0 can reject a concurrent send before this point. A custom host injecting messages outside Execute needs an equivalent acceptance hook. The catalog is keyed by tenant and task ID.

Use `view := session.Tools()` to pin definitions, inspect `view.Definitions()[i].DefinitionMessageID` and call `view.Invoke(ctx, name, args)` on the same execution. Session shortcuts acquire the latest view per operation. Views share the live iterator and stop dispatching when that iterator stops. Follow-up messages with no retained task state have an empty catalog. Task cancellation and terminal events retire the scope automatically. If a host retires tasks outside the wrapped executor, it can call `CloseTask` directly. An execution that ends in INPUT_REQUIRED retains its task scope.

`Invoke` reserves correlation and starts the effective deadline immediately before handing the WORKING event to the iterator. Callbacks can settle a call before the iterator returns. A false response from the iterator ends the execution's event sink and surfaces `ErrStreamStopped` without giving out a handle. Invocation and await release the event lock before waiting, so callbacks and unrelated progress can continue during a blocking call. The host may run concurrent invocations with its own scheduling policy and should join its producers before returning from execution. The default deadline is 30 seconds, capped at 5 minutes. `WithDeadlines` configures both values.

`Definition` uses `ExecutionMode` (`ModeSync`, `ModeAsync`, `ModeFireAndForget`) and an optional integer timeout pointer. The zero mode is omitted and defaults to `sync`. Handler inputs and results use `json.RawMessage`. A nil result is absent, while `json.RawMessage("null")` is an explicit result. A result includes its status and any applicable value, call ID or sanitized error. The Go error channel reports interrupted waits and stopped iteration. For `AwaitRequest`, an empty `Mode` uses `all`, and a nil timeout uses the default budget. A pointer to zero reads a snapshot.

## Client setup

Select the advertised 1.0 JSON-RPC interface and pass it to `clienttools.NewClient` with the definitions and handlers. The wrapper uses the official `SendStreamingMessage` and service parameters. Callbacks use the same HTTP client, headers, selected endpoint and tenant. Authentication can be configured through `ClientOptions.Headers` or a shared HTTP transport. Headers configured separately on the caller's context through the official SDK apply to the stream. Configure shared callback credentials through `ClientOptions`.

Calls are identified by the initial task and context IDs and the tagged WORKING update. Reuse one Client across sends. SendStreamingMessage resumes an existing task without changes. Use `client.SendUpdate(ctx, req, clienttools.Update{Tools: replacements, Delete: []string{"toast"}})` for a delta. The client retains handlers by source message until observed task termination and deduplicates calls across sends. SubscribeToTask is read-only. Ordinary events remain available through the iterator while handlers run. A tool can supply a `Permit` check and return `ToolError` to expose a public code while keeping the message local. Generic handler errors are sanitized. `ClientOptions.OnError` receives asynchronous submission failures and handler failures that require no callback.

A lost acknowledgement may be retried with the same request and outcome while the task is active. The client never reruns a handler to retry delivery. The A2A Go client decodes structured data numbers as Go float64 before this adapter sees them. Applications that require exact values outside that representation can use strings in tool arguments.

## Run and verify

From `examples/go`, start the server in one shell and run the client in a second shell.

```sh
go run ./server 8080
go run ./client http://127.0.0.1:8080/a2a
```

The pair runs a timer, toast, animation and size query. The client prints `PASS` after seeing one execution of each tool and a completed task. To run the Go SDK checks, run `go test -race ./...` from `sdk/go`.

The client scans every Part of a matching update. It dispatches each previously unseen call independently. It consumes call-only updates and yields mixed updates intact so the application can process other Parts. Do not execute the tool Parts again.

Use `client.SubmitResults(ctx, taskID, []clienttools.Submission{...})` for a single POST. It returns `[]clienttools.Rejection` (Index and Reason) and a separate request error. The automatic handler submits one entry promptly and retries ambiguous delivery. Use json.RawMessage("null") for a JSON null result. A nil Result omits the field. Use ``json.RawMessage(`"DENIED"`)`` for a failure code.
