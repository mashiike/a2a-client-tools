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

The stream reader checks the task and session, reserves the call ID before scheduling work, validates arguments and applies local permission checks. It runs handlers independently of stream consumption, including blocking handlers. Never execute a call from replayed history or a subscription.

For a successful handler, validate its return value against any output schema. Preserve JSON null as a value. Undefined is a missing value. A thrown exception, denied permission or invalid handler output becomes a sanitized tool failure. When neither flag is set, report errors locally only. Otherwise submit the outcome automatically. Retry transport failures with the original outcome and bounded backoff until the deadline. Never rerun the handler to retry delivery.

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

1. Reserve the pending record before publishing an invocation. Use the task and call IDs as the key and bind the record to the originating client session.
2. Service callbacks independently of blocked agent execution. Never hold a registry lock across stream I/O or a wait. In a multi-instance deployment, route callbacks to the owner or use shared state with atomic settlement.
3. Validate and store the winning outcome before acknowledging it. Wake all current waiters and retain the outcome for later readers. A retry must not generate a second completion event.
4. Distinguish local dispatch errors, client execution failures, deadline expiry and task closure. Release pending waiters on task closure and stop local timers. A client may still be running.
5. Keep accepted outcomes discoverable throughout the task, even after a caller reads them. Discard task-scoped registrations at termination.

## 4. Optional model integration

For a nonblocking timer, return a dispatch receipt with its call ID to the model. The host may announce completion at the next inference boundary. An optional local await_tool_calls tool can retrieve the outcome without polling or adding a second tool result for the original model call. Neither action sends another A2A request.

If the answer depends on the timer, await it before completing the task. If the answer only confirms dispatch, say that the request was sent. Never claim that the timer finished without a successful outcome.

## 5. SDK acceptance checks

- A callback arriving before Invoke returns is observable through the handle.
- Two concurrent waiters receive the same value even if a third stops waiting.
- A blocked animation leaves the stream reader free to process a toast.
- A failed acknowledgement triggers resubmission without a second handler invocation.
- Task cancellation releases blocked calls and prevents reuse of their IDs in another task registry.
