# Client Tools SDK specification

**Design draft · No SDK implementation yet**

This document defines the proposed developer experience for a Go server and a browser client. The [v1 extension specification](../docs/v1/index.md) owns wire formats, validation rules and deadlines. The interfaces below are illustrative. Other implementations can interoperate without exposing these APIs.

## 1. Client registration

A client associates each definition with one local handler before starting a task. The SDK snapshots the catalog at task creation and sends only the definitions. Registration rejects duplicate names and invalid schemas. Handlers and device credentials stay local.

```js
// Browser pseudocode. timerDefinition is the catalog entry from the protocol example.
client.register(timerDefinition, async ({ seconds }, { signal }) => {
  const start = performance.now()
  await sleep(seconds * 1000, signal)
  return Math.round(performance.now() - start)
})
```

By default the browser SDK executes calls only on the stream that registered the tools. It treats history and subscriptions as read-only. Applications can choose another execution policy, such as displaying a toast on every subscribed device. Each executor checks the task, reserves the call ID locally before scheduling work, validates arguments and enforces local permissions. Handlers run independently of stream consumption.

Apply the protocol defaults before execution. Each omitted flag means true. Use the registered timeoutMs as a server-side deadline hint only. Preserve JSON null as a value. Undefined is a missing value. A thrown exception, denied permission or invalid handler output becomes a sanitized tool failure. When neither flag is set, report errors locally only. Otherwise submit the outcome automatically. Retry transport failures with the original outcome and bounded backoff while the task is active. Stop on expiry or rejection. Never rerun the handler to retry delivery.

## 2. Server interface

The host obtains a task-scoped tool registry from the authenticated request. It can enumerate definitions and expose them to a model under names that cannot collide with built-in tools. It resolves the original registered name before dispatch.

Proposed Go API, with supporting types omitted:

```go
type Tools interface {
    Definitions() []Definition
    Invoke(ctx context.Context, name string, args json.RawMessage) (Call, error)
    Lookup(callID string) (Call, error)
}

type Call interface {
    ID() string
    Status() Status
    Await(ctx context.Context) (json.RawMessage, error)
}
```

| returnsResult | blocking | Invoke returns | Await on the returned handle |
| --- | --- | --- | --- |
| false | false | Dispatched handle | ErrNoCallback |
| true | false | Pending or already settled handle | Wait for the value or return a stored outcome |
| false | true | Settled handle | Return nil on success |
| true | true | Settled handle | Return the stored value |

Invoke validates the request before sending. Validation and dispatch failures return a nil handle and an error. Once dispatched, blocking calls wait internally using Await and return the handle alongside any wait error. Nonblocking calls return immediately after dispatch. A dispatched handle alone never establishes client success.

Await distinguishes an absent value (nil bytes) from JSON null (the bytes of `null`). It supports repeated and concurrent reads. An expired wait context cancels only that wait. It leaves the underlying call available via Lookup until the task ends. A tool deadline expires the call itself. Lookup never crosses task boundaries.

## 3. Runtime responsibilities

1. Reserve the pending record before publishing an invocation. Look up the task within the authorized scope and key its calls by call ID. Apply the host’s authorization policy to each submission.
2. Service callbacks independently of blocked agent execution. Never hold a registry lock across stream I/O or a wait. In a multi-instance deployment, route callbacks to the owner or use shared state with atomic settlement.
3. Validate and store the winning outcome before acknowledging it. Wake all current waiters and retain the outcome for later readers. Acknowledge identical retries while the outcome is available without generating a second completion event. Reject conflicting outcomes.
4. Distinguish local dispatch errors, client execution failures, deadline expiry and task closure. Release pending waiters on task closure and stop local timers. A client may still be running.
5. Keep accepted outcomes discoverable throughout the task, even after a caller reads them. Discard task-scoped registrations at termination.

## 4. Tool results presented to the model

The server SDK maps Call handles to the following results. These objects are local to the harness. The browser only implements the callback defined in the extension.

| blocking | returnsResult | Successful initial response |
| --- | --- | --- |
| false | false | `{"status":"dispatched"}` |
| false | true | `{"status":"pending","call_id":"call-1"}` |
| true | false | `{"status":"completed"}` |
| true | true | `{"status":"completed","result":3012}` |

For a successfully dispatched nonblocking call with a result, always return the pending receipt, even if the callback has already arrived. The call_id is the task-local promise handle, equal to the wire callId. Reading the handle immediately sees any stored outcome. No second identifier is required.

A blocking call waits for the same stored outcome internally. Preserve JSON null when a value is expected. Return a failed result for validation, dispatch or execution errors and a timeout result for expiry of the tool deadline. Use a nonempty sanitized error string in both cases. Dispatch failure creates no usable promise.

```json
{"status":"failed","error":"Permission denied."}
```

```json
{"status":"timeout","error":"Tool execution deadline exceeded."}
```

## 5. await_tool_calls

Expose this local system tool when the model can receive promise handles. It makes no A2A request. Scope every lookup to the current task. Only handles from nonblocking calls with returnsResult true are eligible.

| Argument | Contract |
| --- | --- |
| call_ids | Required nonempty array of distinct, nonempty string handles |
| mode | Optional string, either all (default) or any |
| timeout_ms | Optional nonnegative integer, default 30000. Zero reads a snapshot without waiting. |

Validate the entire request before waiting. Invalid inputs, unknown handles and ineligible calls return a single failed result without disclosing other tasks. For valid inputs, wait concurrently with one shared time budget. In any mode return when at least one call is terminal, including one already settled. In all mode wait until every call is terminal. Completed, failed and timeout are terminal. In either mode return immediately when the wait budget expires.

Return one snapshot in input order, including pending calls. Each entry adds call_id to its current result. A wait timeout leaves unfinished calls pending and never extends or cancels their execution deadlines. Repeated reads do not consume outcomes.

Example arguments and response for two timers:

```json
{"call_ids":["call-1","call-2"],"mode":"any","timeout_ms":5000}
```

```json
{
  "results": [
    {"call_id":"call-1","status":"pending"},
    {"call_id":"call-2","status":"completed","result":3012}
  ]
}
```

Wait on the remaining handle alone to avoid immediately matching the already completed call:

```json
{"call_ids":["call-1"]}
```

```json
{"results":[{"call_id":"call-1","status":"timeout","error":"Tool execution deadline exceeded."}]}
```

If the answer depends on a timer, await it before task completion. Return the snapshot as the result of await_tool_calls. Never submit a second model tool result for the original invocation.

## 6. SDK acceptance checks

- With default browser settings, replaying a notification or opening a second subscription does not run the handler again.

- A zero-budget read leaves a slow call pending. A later read returns its value.
- A tool deadline yields timeout for both a blocking invocation and a promise read.
- A failure satisfies any. An all snapshot preserves input order even after reverse completion.

- A callback arriving before Invoke returns is observable through the handle.
- Two concurrent waiters receive the same value even if a third stops waiting.
- A blocked animation leaves the stream reader free to process a toast.
- A failed acknowledgement triggers resubmission without a second handler invocation.
- Task cancellation releases blocked calls and prevents reuse of their IDs in another task registry.
