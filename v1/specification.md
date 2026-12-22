# Client Tools Extension for A2A

**Independent draft for review · v1 · A2A 1.0 · JSON-RPC over HTTP with SSE**

A browser can start a timer while an agent continues working. When the timer expires, the browser reports the elapsed time. The agent can use that value later without asking the user for another message. A toast uses the same invocation format and needs no return trip.

The client defines and executes tools. The server chooses when to invoke them. Only definitions, arguments and outcomes cross the wire. This document defines a message profile and one extension operation. It adds no task states. Model APIs, futures, polling tools and scheduling within the agent are implementation choices.

This is an independent proposal maintained outside the A2A project. The key words MUST, MUST NOT, SHOULD and MAY have the meanings defined by [BCP 14](https://www.rfc-editor.org/rfc/rfc8174). The [A2A specification](https://a2a-protocol.org/latest/specification/) governs the enclosing messages and transport. All extension fields and the callback method below are proposed here.

## 1. Execution contract

Both flags are required JSON booleans. The client sets them once per tool definition. The server MUST honor them on every call.

| returnsResult | blocking | Successful callback | When the caller can continue | Example |
| --- | --- | --- | --- | --- |
| false | false | None | After dispatch | Show a toast |
| true | false | Required, with a value | After dispatch, with a call ID | Start a timer |
| false | true | Required, without a value | After completion | Finish an animation |
| true | true | Required, with a value | After completion, with the value | Read the window size |

**Dispatch** means the server handed the invocation to the outbound stream. It proves neither delivery nor execution. A local send failure MUST be reported to the caller as a dispatch failure.

**Blocking** applies only to the calling operation. Independent work and callback handling MUST remain possible. A blocking call also unblocks on failure, expiry or cancellation. An asynchronous result MUST be available to the agent by call ID while the task remains active. The agent MAY explicitly await it later.

A callback is required if either flag is true. Failure replaces the successful callback in any of these three cases. With both flags false the client MUST NOT send a callback, even on failure.

The server MUST NOT enter TASK_STATE_INPUT_REQUIRED solely to invoke a tool or wait for a callback. A separate need for user input still follows core A2A rules.

## 2. Discovery and registration

The extension identifier is `https://mashiike.github.io/experimental-ext-client-tools/v1`. Compare it as an exact string. The URI identifies this draft and need not resolve.

Agent Card excerpt for a server supporting all four combinations on its JSON-RPC interface:

```json
{
  "capabilities": {
    "streaming": true,
    "extensions": [{
      "uri": "https://mashiike.github.io/experimental-ext-client-tools/v1",
      "required": false,
      "description": "Invoke tools provided by the initiating client."
    }]
  }
}
```

Clients MUST verify support before relying on tools. For both the initial request and each callback, use the same JSON-RPC endpoint and authenticated client session with these HTTP headers:

```http
A2A-Version: 1.0
A2A-Extensions: https://mashiike.github.io/experimental-ext-client-tools/v1
Content-Type: application/json
```

The client requests an SSE response for SendStreamingMessage. The initial message MUST list the URI in extensions and put the tool catalog under that URI in metadata. The catalog is immutable and scoped to the newly created task. It MUST NOT carry over to another task in the same context.

```json
{
  "jsonrpc": "2.0",
  "id": "request-1",
  "method": "SendStreamingMessage",
  "params": {
    "message": {
      "messageId": "m1",
      "role": "ROLE_USER",
      "parts": [{"text": "Start a three-second timer and tell me how long it ran."}],
      "extensions": ["https://mashiike.github.io/experimental-ext-client-tools/v1"],
      "metadata": {
        "https://mashiike.github.io/experimental-ext-client-tools/v1": {
          "tools": [{
            "name": "start_timer",
            "description": "Start a local timer and return the elapsed time in milliseconds.",
            "inputSchema": {
              "type": "object",
              "properties": {"seconds": {"type": "integer", "minimum": 1}},
              "required": ["seconds"],
              "additionalProperties": false
            },
            "outputSchema": {"type": "integer", "minimum": 0},
            "returnsResult": true,
            "blocking": false
          }]
        }
      }
    }
  }
}
```

The tools array MUST be nonempty. Each tool requires a unique, case-sensitive, nonempty string name, a string description, an inputSchema for object arguments and both flags. Optional outputSchema applies to the success value and MUST be absent when returnsResult is false. Schemas use [JSON Schema 2020-12](https://json-schema.org/draft/2020-12). Implementations MUST reject external schema references and MUST NOT fetch them.

The server MUST reject invalid catalogs atomically with JSON-RPC Invalid params (-32602). Client tools MUST NOT shadow privileged server tools. The server can use separate namespaces internally. A server accepting a catalog MUST create a task before invoking tools.

## 3. Invocation

The server emits a TaskStatusUpdateEvent in TASK_STATE_WORKING. The following is the **result member** of a streamed JSON-RPC response after the initial Task event:

```json
{
  "statusUpdate": {
    "taskId": "t1",
    "contextId": "c1",
    "status": {
      "state": "TASK_STATE_WORKING",
      "message": {
        "messageId": "m2",
        "taskId": "t1",
        "contextId": "c1",
        "role": "ROLE_AGENT",
        "extensions": ["https://mashiike.github.io/experimental-ext-client-tools/v1"],
        "parts": [{
          "data": {
            "type": "client_tool_call",
            "callId": "call-1",
            "name": "start_timer",
            "arguments": {"seconds": 3},
            "timeoutMs": 10000
          }
        }]
      }
    }
  }
}
```

Each invocation message contains exactly one data part. The type above, a nonempty opaque callId unique within the task, the registered name and an arguments object are required. Both parties MUST validate arguments against inputSchema before use. The server MUST register pending calls before dispatch to handle immediate callbacks.

For calls requiring a callback, timeoutMs MUST be a positive integer measured from dispatch on the server. Otherwise it MUST be omitted. The deadline bounds waiting and does not guarantee that local execution stops.

Only the registering client on the original live stream MAY execute an invocation. History, snapshots and subscription streams MUST NOT trigger execution. The client MUST deduplicate by taskId and callId before starting work. The server MUST restrict task visibility to authorized viewers and MUST NOT assume invocation arguments are private to one subscriber. If the transport cannot distinguish the executing client session, the server MUST decline registration.

## 4. SubmitClientToolResult

The client sends a separate HTTP POST while the original stream remains open. The JSON-RPC method is `ClientTools.SubmitResult`. Each request requires its own JSON-RPC id. The taskId and callId correlate the outcome with the invocation independently of that id.

```json
{
  "jsonrpc": "2.0",
  "id": "request-2",
  "method": "ClientTools.SubmitResult",
  "params": {
    "taskId": "t1",
    "callId": "call-1",
    "status": "completed",
    "result": 3012
  }
}
```

The server records the outcome before acknowledging it. Acceptance does not imply the agent has consumed the result.

```json
{"jsonrpc": "2.0", "id": "request-2", "result": {}}
```

All submissions require taskId, callId and status. Only these two statuses are valid:

- **completed** requires result when returnsResult is true. Any JSON value including null is permitted subject to outputSchema. For completion only, omit result. The error field MUST be absent.
- **failed** requires an error object containing nonempty string code and message fields. The result field MUST be absent. A failed tool is a valid submission and receives the same acknowledgement.

Example params for a failed timer:

```json
{
  "taskId": "t1",
  "callId": "call-1",
  "status": "failed",
  "error": {"code": "TIMER_UNAVAILABLE", "message": "The timer could not start."}
}
```

The server MUST authenticate and authorize the submitting session against the original registration before looking up or disclosing outcomes. A call ID alone grants no authority. Use these JSON-RPC errors for rejected submissions after authentication:

| Code | Meaning |
| --- | --- |
| -32602 | Invalid parameters, output schema violation or callback forbidden by the flags |
| -32080 | Unknown task or call, or a different client session |
| -32081 | Conflicting outcome for a settled call |
| -32082 | Expired call or closed task with no previously accepted outcome for this call |

## 5. Races, retries and task lifetime

The first valid outcome or expiry wins atomically. A malformed submission leaves a pending call open. If the acknowledgement is lost, the client MAY retry with the same params and a fresh request id. While the call record is retained, the server MUST acknowledge identical retries without repeating effects and reject conflicting submissions. Compare decoded JSON values, ignoring object member order. Retain accepted records at least until task termination. After eviction, return unknown call.

A timeout MUST release waiters and surface a local timeout to the agent. Final task completion MUST wait for blocking calls to settle or expire. Cancellation or failure releases all waiters immediately. Nonblocking calls do not keep a task alive. If the agent needs a timer result for its answer, it must await that result before completing the task. A terminal task closes all pending calls. Late callbacks MUST NOT reopen it.

Status delivery is best effort. A disconnected stream can lose invocations. This draft provides no replay, remote cancellation or exactly-once execution guarantee. Clients SHOULD stop outstanding work on cancellation where possible. Applications requiring durable side effects need additional safeguards.

## 6. Trust boundaries

Clients MUST allow only locally registered operations and enforce local policy for each invocation. A server cannot grant itself device permissions. Servers MUST treat descriptions, schemas, results and errors as untrusted data. Both parties SHOULD bound catalog size, payload size, concurrency and execution time. Use authenticated, encrypted transport and avoid secrets in task history.

## 7. Review checklist

- A toast generates one streamed invocation and zero callback requests.
- A timer permits another tool call before the timer result arrives.
- A blocking animation succeeds with status completed and no result field.
- A blocking window-size query rejects a missing required result.
- Two timers can finish in reverse order without exchanging results.
- A duplicate event runs once, and a retried submission wakes the caller once.
- A second subscriber cannot settle the original client's pending call.
- Loss of a blocking invocation releases the caller at the deadline without requesting user input.
