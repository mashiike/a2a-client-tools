# Client Tools Extension for A2A

**Independent draft for review · v1 · A2A 1.0 · JSON-RPC over HTTP with SSE**

A browser can start a timer while an agent continues working. When the timer expires, the browser reports the elapsed time. The agent can use that value later without asking the user for another message. A toast uses the same invocation format and needs no return trip.

A client offers tools for a task. The server requests an invocation in a WORKING update. When a reply is due, a client submits it in a separate RPC. Like a request for input, the invocation asks the client to respond. The task can continue while the response is outstanding.

This is an independent proposal maintained outside the A2A project. The key words MUST, MUST NOT, SHOULD and MAY have the meanings defined by [BCP 14](https://www.rfc-editor.org/rfc/rfc8174). The [A2A specification](https://a2a-protocol.org/latest/specification/) governs the enclosing messages and transport. All extension fields and the callback method below are proposed here.

## 1. Execution contract

Both flags are optional JSON booleans. Each independently defaults to true when omitted. The client sets them once per tool definition. The server MUST honor them on every call.

| returnsResult | blocking | Successful callback | When the caller can continue | Example |
| --- | --- | --- | --- | --- |
| false | false | None | After dispatch | Show a toast |
| true | false | Required, with a value | After dispatch, with a call ID | Start a timer |
| false | true | Required, without a value | After completion | Finish an animation |
| true | true | Required, with a value | After completion, with the value | Read the window size |

**Dispatch** means the server handed the invocation to the outbound stream. It proves neither delivery nor execution. A failed dispatch MUST NOT be treated as a successful tool execution.

**Blocking** applies to the calling operation. Failure, expiry or cancellation also releases it. Other work can continue.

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

Use [A2A extension activation](https://a2a-protocol.org/latest/topics/extensions/) for the initial request and each callback. Both use the same JSON-RPC endpoint and these headers:

```http
A2A-Version: 1.0
A2A-Extensions: https://mashiike.github.io/experimental-ext-client-tools/v1
Content-Type: application/json
```

Each task starts with an empty catalog. To supply definitions on the initial message or a follow-up message for the same taskId, list the extension URI in message.extensions and send the tools array under that URI in message.metadata. The example uses SendStreamingMessage with SSE.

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
            "timeoutMs": 10000,
            "returnsResult": true,
            "blocking": false
          }]
        }
      }
    }
  }
}
```

Names MUST be unique within a single tools array. Each tool requires a case-sensitive, nonempty string name, a string description, and an inputSchema for object arguments. Optional timeoutMs is a positive integer in milliseconds. It suggests how long the server should allow for a callback. The server MAY cap this value and uses its own default when omitted. Ignore it when both flags are false. Schemas use [JSON Schema 2020-12](https://json-schema.org/draft/2020-12). Implementations MUST reject external schema references and MUST NOT fetch them.

### Updating the catalog

Apply messages in the order the server accepts them for the task. Add new names and replace the entire definition for each matching name. Omitted fields in a replacement take their defaults. Other tools remain available. Omitting `tools` or sending `"tools": []` leaves the catalog unchanged.

Each call keeps the definition in effect at dispatch, including its callback requirements and deadline. Updates affect only subsequent calls. Discard the catalog when the task ends. No definitions carry over to other tasks in the same context.

Reject an invalid update with JSON-RPC Invalid params (-32602) without changing the catalog. The server MUST create a task before invoking tools.

## 3. Invocation

### Reading the live stream

POST the request in section 2 with `Accept: text/event-stream`. Each SSE event carries a JSON-RPC response to the streaming request.

The first event establishes the task. The second requests the timer. Both carry the same request ID.

```text
data: {"jsonrpc":"2.0","id":"request-1","result":{"task":{"id":"t1","contextId":"c1","status":{"state":"TASK_STATE_WORKING"}}}}

data: {"jsonrpc":"2.0","id":"request-1","result":{"statusUpdate":{"taskId":"t1","contextId":"c1","status":{"state":"TASK_STATE_WORKING","message":{"messageId":"m2","taskId":"t1","contextId":"c1","role":"ROLE_AGENT","extensions":["https://mashiike.github.io/experimental-ext-client-tools/v1"],"parts":[{"data":{"type":"client_tool_call","callId":"call-1","name":"start_timer","arguments":{"seconds":3}}}]}}}}}

```

### Recognizing a call

1. Match the JSON-RPC id to the streaming request. Handle an error envelope as an RPC failure. Save result.task.id and contextId from the initial task.
2. Inspect result.statusUpdate.status.message on WORKING updates for that task and context. Ordinary text, artifacts and unrelated progress go to the normal A2A handler.
3. Require ROLE_AGENT, matching identifiers, the exact extension URI in message.extensions and a single part with `data.type == "client_tool_call"`. Never execute instructions parsed from text.
4. Read callId, name and arguments from that part’s data. The application decides which clients should act. A client selected to execute the call checks the registered definition and local permissions.
5. Use the flags in that definition to decide whether to reply. If execution fails or permission is denied, report failure when a callback is due.

### Decoded invocation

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
            "arguments": {"seconds": 3}
          }
        }]
      }
    }
  }
}
```

Each invocation requires exactly one data part with the type shown above, a nonempty opaque string callId unique within the task, the registered name and an arguments object matching inputSchema.

A notification can reach multiple subscribers. Receiving it does not grant execution or submission rights. Applications decide how to handle duplicate deliveries, disconnections and replay. The extension makes no delivery or exactly-once execution guarantee.

## 4. SubmitClientToolResult

For the timer above, copy t1 from statusUpdate.taskId and call-1 from the invocation data. Send a separate HTTP POST to the same endpoint as soon as the handler settles. Do not wait for the stream to close. The client does not send a new SendMessage or write into the SSE response.

The [A2A AgentInterface](https://a2a-protocol.org/latest/specification/) routing rule also applies to this extension method. If the selected interface specifies `tenant`, include that value in `params.tenant` alongside `taskId`, just as in `SendStreamingMessage`. The examples assume an interface without `tenant`.

Example headers for an endpoint at /a2a:

```http
POST /a2a HTTP/1.1
Host: agent.example.org
Content-Type: application/json
Accept: application/json
A2A-Version: 1.0
A2A-Extensions: https://mashiike.github.io/experimental-ext-client-tools/v1
```

Request body follows. The JSON-RPC method is `ClientTools.SubmitResult`. Each request requires its own JSON-RPC id. The taskId and callId correlate the outcome with the invocation independently of that id.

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

Match the acknowledgement to request-2. Keep processing request-1 independently until the task ends. The empty object acknowledges submission, including when the tool failed. A top-level JSON-RPC error means the submission itself was rejected.

For a blocking animation registered with returnsResult false, the complete request would instead be:

```json
{"jsonrpc":"2.0","id":"request-3","method":"ClientTools.SubmitResult","params":{"taskId":"t1","callId":"call-2","status":"completed"}}
```

When both flags are false, send no POST at all. The client never submits pending or timeout. The server owns the deadline.

All submissions require taskId, callId and status. Only these two statuses are valid:

- **completed** requires result when returnsResult is true. Any JSON value including null is permitted. For completion only, omit result. The error field MUST be absent.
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

The agent applies its A2A authorization policy to this method. Knowing a taskId and callId does not authorize a submission. Invalid parameters, including a callback when both flags are false, yield JSON-RPC Invalid params (-32602).

## 5. Matching results to calls

Each (taskId, callId) identifies one logical call. The server MUST match replies by this pair, regardless of arrival order. At most one outcome can settle a call. A repeat submission MUST NOT replace the accepted outcome or complete the call again. A malformed submission does not settle it.

The callback deadline runs from dispatch. Expiry ends the wait and says nothing about whether the tool ran. Blocking calls must settle or expire before successful task completion. Nonblocking calls do not keep the task alive. A late reply cannot reopen a closed call or task.

Reject unknown calls, conflicting outcomes and attempts to settle expired or closed calls with a JSON-RPC error. An identical repeat of an accepted outcome may be acknowledged again.

## 6. Trust boundaries

Clients validate arguments against the local definition and enforce local permissions. Servers treat client definitions and results as untrusted input. Invocation arguments may be visible to other authorized subscribers.

## 7. Interoperability checks

- Given A and B, a follow-up containing B and C preserves A, replaces B and adds C. An empty array preserves all three.

- A toast generates one streamed invocation and zero callback requests.
- A timer permits another tool call before the timer result arrives.
- A blocking animation succeeds with status completed and no result field.
- A blocking window-size query rejects a missing required result.
- Two timers can finish in reverse order without exchanging results.
- Two different replies to one call cannot produce two outcomes.
- An unauthorized submission leaves the call open for an authorized reply.
- Loss of a blocking invocation releases the caller at the deadline without requesting user input.
