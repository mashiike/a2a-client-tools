# Client Tools SDK contract

**Language-independent draft · Reference SDKs**

This document defines what an application can do with either SDK and what it can observe. The [extension](../docs/v1/index.md) defines all peer communication. Names of local operations below describe capabilities. Each language chooses its own API. A caller can use every capability without an LLM.

## 1. Client capabilities

| Capability | Observable behavior |
| --- | --- |
| Offer tools | Associate definitions with local handlers. Validate each delta including deletions, duplicate names and schemas. Send definitions and deletion markers without local handlers. Preserve unrelated message metadata. |
| Recognize calls | Identify the task, source message, tool name, call and arguments from invocation events. Pass other A2A events through without triggering tools. |
| Execute locally | Check arguments and local permissions. By default execute once per task and call across initiating and follow-up streams of one client. Treat subscriptions as read-only. Resolve the original handler even after replacement when retained. Never fall back to a different version. Applications can choose a different policy. |
| Return outcomes | Apply the protocol flags. Preserve explicit false, distinguish JSON null from absence, and sanitize handler errors. Report failures locally when no reply is due. |
| Recover from a lost acknowledgement | Retry the same outcome with bounded backoff while the task is active. Stop on expiry or rejection. Never rerun a handler to retry delivery. |

Recognize every invocation Part independently, including multiple calls from different definition messages. Preserve unrelated content for the application. A slow handler must allow other calls and ordinary events to proceed. Deduplicate by task and call ID, never by the containing message ID. Servers may group invocations without changing the settlement or callback contract of any call.

## 2. Server capabilities

Expose the effective definitions for an authorized task, invoke a registered name with JSON arguments, receive outcomes and let callers retrieve asynchronous results. Expose each definition’s source message ID. Empty catalogs can receive additions. An inactive request cannot publish changes or dispatch new calls through its own binding. It leaves other bindings and existing calls alone. Missing local state for an existing task never authorizes a new registration.

### Acceptance and snapshots

Validate the whole delta before allowing any change. Publish one complete update when the host accepts the message for task processing. Receiving a request or negotiating activation alone is insufficient. A rejected message leaves the catalog intact. Concurrent updates serialize at publication. Deduplicate applied message IDs for the life of the task. No ordering is inferred from ID values.

Each acquisition returns a stable view. Additions, full replacements and deletions are visible on the next acquisition. The harness chooses when to refresh. Resolving a name through a retained view uses its original arguments schema, flags, timeout and source message ID, even after deletion. Dispatch still requires a live execution channel. A view does not keep a task alive. Pending results remain readable by their original call IDs independent of catalog changes.

A nonblocking call may remain unanswered when the task ends. Await any required outcome before final completion. Unavailable historical handlers may be skipped or fail according to the wire contract.

`blocking` controls when a single server SDK invocation returns to its caller. A synchronous invocation waits for settlement. An asynchronous invocation returns after dispatch. The independent `returnsResult` flag determines whether successful execution produces a value.

The harness decides how to schedule calls, manage threads and run inference. For example, it can start two synchronous invocations concurrently. Each waits for its own outcome. The harness also decides which tools to expose to a model, how to map names and when to pass results back.

Validate arguments before dispatch. Validation or dispatch failure produces an error without a usable promise. Successful dispatch alone does not establish execution success.

Clients can submit a nonempty list for one task and receive each rejected position and its reason (`invalid` or `unavailable`). Automatic handlers may send one ready outcome at a time. A rejected entry must not trigger retries of accepted neighbors. A valid failure code is an accepted outcome. Keep handler messages local. Expose the rejection reason for a single submission too. Distinguish per-entry rejection from a request-level failure.

## 3. Completion and lifetime

- Apply the host's authorization policy. Calls in different tasks remain independent even with identical call IDs.
- A reply can arrive before the invocation returns. It must remain observable. A blocking invocation still permits callback handling.
- At most one outcome wins. While retained, identical retries are acknowledged without a second completion. Conflicting outcomes are rejected.
- Concurrent and repeated reads see the same settled result until task termination. Stopping one wait leaves other waits and the call intact.
- Distinguish dispatch failure, client failure and tool expiry. Closing the task releases outstanding waits and makes its definitions unavailable to subsequent tasks. An interrupted execution can leave the task open.

## 4. Tool invocation results

The following statuses are local SDK values. On the wire a successful completion-only reply carries `result: null`. The SDK removes the value only for completion-only calls.

The server SDK returns the following results to its caller. The client sends the callback defined by the extension and never needs to construct these SDK results.

| blocking | returnsResult | Successful initial response |
| --- | --- | --- |
| false | false | `{"status":"dispatched"}` |
| false | true | `{"status":"pending","call_id":"call-1"}` |
| true | false | `{"status":"completed"}` |
| true | true | `{"status":"completed","result":3012}` |

For a successfully dispatched nonblocking call with a result, always return the pending receipt, even if the callback has already arrived. The call_id is the task-local promise handle, equal to the wire callId. Reading the handle immediately sees any stored outcome. No second identifier is required.

A blocking invocation returns its settled outcome. Preserve JSON null when a value is expected. Return a failed result for validation, dispatch or execution errors and a timeout result for expiry of the tool deadline. Use a nonempty sanitized error string in both cases. Dispatch failure creates no usable promise.

```json
{"status":"failed","error":"Permission denied."}
```

```json
{"status":"timeout","error":"Tool execution deadline exceeded."}
```

## 5. await_tool_calls

The SDK provides the tool definition and a local operation that callers can invoke directly. The harness decides whether to register it as a system tool for a model. Calling it makes no A2A request. Scope every lookup to the current task. Only handles from nonblocking calls with returnsResult true are eligible.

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

Each call to `await_tool_calls` returns its own snapshot. The original dispatch receipt remains unchanged.


## 6. Verification and bindings

The [shared checks](../conformance/README.md) exercise these capabilities through each SDK's public surface. The [Go](go/design.md) and [TypeScript](typescript/design.md) proposals specify integration with their respective official SDKs. Neither proposal defines requirements for the other.
