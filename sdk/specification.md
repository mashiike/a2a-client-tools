# Client Tools SDK specification

**Design draft · No SDK implementation yet**

This draft defines language-independent SDK behavior. The [v1 extension specification](../docs/v1/index.md) defines the wire contract. JSON examples below describe the model-facing interface shared across implementations.

## 1. Client registration

A client associates each definition with one local handler before starting a task. The SDK snapshots the catalog at task creation and sends only the definitions. Registration rejects duplicate names and invalid schemas. Handlers and device credentials stay local.

By default the client SDK executes calls only on the stream that registered the tools. It treats history and subscriptions as read-only. Applications can choose another execution policy, such as displaying a toast on every subscribed device. Each executor checks the task, reserves the call ID locally before scheduling work, validates arguments and enforces local permissions. Handlers run independently of stream consumption.

Apply the protocol defaults before execution. Each omitted flag means true. Use the registered timeoutMs as a server-side deadline hint only. Preserve JSON null as a value. A missing value is distinct from JSON null. A handler failure, denied permission or invalid handler output becomes a sanitized tool failure. When neither flag is set, report errors locally only. Otherwise submit the outcome automatically. Retry transport failures with the original outcome and bounded backoff while the task is active. Stop on expiry or rejection. Never rerun the handler to retry delivery.

## 2. Server behavior

The host obtains a task-scoped tool registry from the authenticated request. It can enumerate definitions and expose them to a model under names that cannot collide with built-in tools. It resolves the original registered name before dispatch.

Validate arguments before dispatch. Validation or dispatch failure produces an error without a usable promise. Successful dispatch alone does not establish execution success.

| returnsResult | blocking | When control returns | Outcome available to the caller |
| --- | --- | --- | --- |
| false | false | After dispatch | Dispatch receipt only |
| true | false | After dispatch | Task-local promise for the eventual result |
| false | true | After settlement | Completion without a value, or an error |
| true | true | After settlement | A JSON value, including null, or an error |

A caller can stop waiting without canceling the underlying operation. Other waiters continue independently. Repeated reads of a settled call yield the same outcome within its task. The tool deadline expires the call itself.

## 3. Runtime responsibilities

1. For calls requiring a callback, reserve the pending record before publishing the invocation. Look up the task within the authorized scope and key its calls by call ID. Apply the host’s authorization policy to each submission.
2. Service callbacks independently of blocked agent execution. Concurrent submissions for the same call must settle it at most once.
3. Validate and store the winning outcome before acknowledging it. Wake all current waiters and retain the outcome for later readers. Acknowledge identical retries while the outcome is available without generating a second completion event. Reject conflicting outcomes.
4. Distinguish local dispatch errors, client execution failures, deadline expiry and task closure. Release pending waiters on task closure and stop local timers. A client may still be running.
5. Keep accepted outcomes discoverable throughout the task, even after a caller reads them. Discard task-scoped registrations at termination.

## 4. Tool results presented to the model

The server SDK maps call outcomes to the following results. These objects are local to the harness. The client only implements the callback defined in the extension.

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

- Omitted boolean flags default to true. Explicit false values survive serialization and decoding.

- With the default client policy, replaying a notification or opening a second subscription does not run the handler again.

- A zero-budget read leaves a slow call pending. A later read returns its value.
- A tool deadline yields timeout for both a blocking invocation and a promise read.
- A failure satisfies any. An all snapshot preserves input order even after reverse completion.

- A callback arriving before dispatch returns is observable on the first promise read.
- Two concurrent waiters receive the same value even if a third stops waiting.
- A blocked animation leaves the stream reader free to process a toast.
- A failed acknowledgement triggers resubmission without a second handler invocation.
- Task cancellation releases blocked calls. A lookup in a different task cannot retrieve the canceled task’s outcome, even if both tasks use the same call ID.

## 7. Language and runtime bindings — TBD

- Go server SDK — TBD. Public types, method signatures, error representation, context handling and A2A SDK integration.
- Browser client SDK — TBD. Handler registration API, asynchronous return types, cancellation primitives and transport integration.
