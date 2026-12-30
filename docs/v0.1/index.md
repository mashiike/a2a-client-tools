# Client Tools Extension for A2A

**Independent draft for review · v0.1 · A2A 1.0 · JSON-RPC over HTTP with SSE**

A browser can start a timer while an agent continues working. When the timer expires, the browser reports the elapsed time. The agent can use that value later without asking the user for another message. A toast uses the same invocation format and needs no return trip.

This specification is for a client implementing Client Tools over A2A. You need three exchanges: offer local tools when creating or continuing a task, recognize calls in WORKING updates, and submit outcomes when required. All examples use the same timer unless marked as alternatives.

This is an independent proposal maintained outside the A2A project. The key words MUST, MUST NOT, SHOULD and MAY have the meanings defined by [BCP 14](https://www.rfc-editor.org/rfc/rfc8174). The [A2A specification](https://a2a-protocol.org/latest/specification/) governs the enclosing messages and transport. All extension fields and the callback method below are proposed here.

For the reasoning behind these choices, see [Why Client Tools?](../rationale/).

## Versioning policy

The URI pattern is `https://mashiike.github.io/a2a-client-tools/v{version}`, where `{version}` is the extension version (for example, `0.1`). The identifier has no trailing slash. The documentation URL may end in a slash.

Compatible changes retain the same URI. Breaking changes MUST use a new URI, as required by [A2A §4.6.3](https://a2a-protocol.org/latest/specification/#463-extension-versioning-and-compatibility). The A2A core version and repository release tags are independent of the extension version. Do not derive the URI from a release tag.

## 1. Execution contract

A tool definition MAY specify one case-sensitive `executionMode`. Omission means `sync`. A receiver MUST reject the entire delta if a supplied mode is not one of the three strings below, including an empty string or JSON null.

| executionMode | When the caller proceeds | Success | Failure |
| --- | --- | --- | --- |
| `sync` (default) | After the call settles | `result` | `error` |
| `async` | After dispatch, with a handle for later use | `result` | `error` |
| `fire_and_forget` | After dispatch, without a handle | No submission | No submission |

For a recognized, available definition, the client MUST submit an outcome for `sync` and `async`. Success carries a JSON value, including explicit `null` when completion alone matters. The client MUST NOT submit any outcome for `fire_and_forget`, even on failure. Dispatch alone does not establish execution. See section 3 for unavailable definitions.

The mode controls one invocation. Other calls can proceed independently. [Compare the three message sequences](../execution-modes/).

The server MUST NOT enter TASK_STATE_INPUT_REQUIRED solely to invoke a tool or wait for a callback. A separate need for user input still follows core A2A rules.

## 2. Discovery and registration

The extension identifier is `https://mashiike.github.io/a2a-client-tools/v0.1`. Compare it as an exact string. The URI identifies this draft and need not resolve.

Client Tools v0.1 defines no configuration parameters in `AgentExtension.params`. Agents can omit this field. Clients offer tools in message metadata, not in the Agent Card. The JSON-RPC `params` objects below carry method arguments and are unrelated to this field.

Agent Card excerpt for a server supporting all three modes on its JSON-RPC interface:

```json
{
  "capabilities": {
    "streaming": true,
    "extensions": [{
      "uri": "https://mashiike.github.io/a2a-client-tools/v0.1",
      "required": false,
      "description": "Invoke tools provided by the initiating client."
    }]
  }
}
```

Use [A2A extension activation](https://a2a-protocol.org/latest/topics/extensions/) on each streaming request using Client Tools and on each callback. Use the same JSON-RPC endpoint and these headers:

```http
A2A-Version: 1.0
A2A-Extensions: https://mashiike.github.io/a2a-client-tools/v0.1
Content-Type: application/json
```

To offer tools, list the extension URI in message.extensions and supply the tools array under that URI in message.metadata on the initiating or follow-up message.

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
      "extensions": ["https://mashiike.github.io/a2a-client-tools/v0.1"],
      "metadata": {
        "https://mashiike.github.io/a2a-client-tools/v0.1": {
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
            "executionMode": "async"
          }]
        }
      }
    }
  }
}
```

Names MUST be unique within a single tools array. Each full definition requires a case-sensitive, nonempty string name, a string description, and an inputSchema for object arguments. Optional timeoutMs MUST be an integer from 1 through 2147483647 milliseconds, inclusive. This range fits signed 32-bit millisecond timers. Reject values outside the range as an invalid delta. It suggests how long the server should allow for a callback. The server MAY cap this value and uses its own default when omitted. The deadline has no effect for `fire_and_forget`. Schemas use [JSON Schema 2020-12](https://json-schema.org/draft/2020-12). Implementations MUST reject external schema references and MUST NOT fetch them.

### Task scope

A task starts with an empty tool set. Each accepted message using this extension can carry a delta. A request without activation, an omitted `tools` field or an empty array leaves the set unchanged. The server MUST create a task before invoking tools.

For example, the value under the extension URI in a follow-up message can replace the timer and remove a toast while leaving other tools unchanged.

```json
{
  "tools": [
    {
      "name": "start_timer",
      "description": "Start a short timer",
      "inputSchema": {
        "type": "object",
        "properties": { "seconds": { "type": "integer" } },
        "required": ["seconds"]
      },
      "executionMode": "async",
      "timeoutMs": 60000
    },
    { "name": "toast", "deleted": true }
  ]
}
```

- A full definition adds or completely replaces that name. Omitted options take their defaults. Unmentioned tools retain their definitions and source IDs.
- A deletion contains exactly a nonempty `name` and `deleted: true`. Deleting an absent name has no effect. A name MUST occur at most once per delta across both forms.
- Reject an invalid delta with Invalid params (-32602). Apply the entire valid delta atomically when the host accepts the message for the task. Rejected messages change nothing. The host decides which follow-ups to accept, including while WORKING.
- Apply concurrent changes in the server's acceptance order. Apply a given task and message ID at most once, including after intervening changes. Use a fresh message ID for new content. This rule concerns only the delta. A2A governs processing of the enclosing message.
- A replacement or deletion affects subsequent selections. A call selected earlier may still arrive using the earlier definition. Existing calls retain their original callback requirements and deadlines.

Discard the catalog at task termination. Each new task starts independently, even in the same context.

## 3. Invocation

### Reading the live stream

POST the request in section 2 with `Accept: text/event-stream`. Each SSE event carries a JSON-RPC response to the streaming request.

The first event establishes the task. The second requests the timer. Both carry the same request ID.

```text
data: {"jsonrpc":"2.0","id":"request-1","result":{"task":{"id":"t1","contextId":"c1","status":{"state":"TASK_STATE_WORKING"}}}}

data: {"jsonrpc":"2.0","id":"request-1","result":{"statusUpdate":{"taskId":"t1","contextId":"c1","status":{"state":"TASK_STATE_WORKING","message":{"messageId":"m2","taskId":"t1","contextId":"c1","role":"ROLE_AGENT","extensions":["https://mashiike.github.io/a2a-client-tools/v0.1"],"parts":[{"data":{"type":"client_tool_call","definitionMessageId":"m1","callId":"call-1","name":"start_timer","arguments":{"seconds":3}}}]}}}}}

```

### Recognizing a call

1. Match the JSON-RPC id to the streaming request. Handle an error envelope as an RPC failure. Save result.task.id and contextId from the initial task.
2. Inspect result.statusUpdate.status.message on WORKING updates for that task and context. Ordinary text, artifacts and unrelated progress go to the normal A2A handler.
3. Require ROLE_AGENT, message.taskId and message.contextId matching the enclosing update, and the exact extension URI in message.extensions.
4. Inspect every Part independently. Each Part with `data.type == "client_tool_call"` represents one invocation. A message may contain multiple invocations alongside text and unrelated data. Never execute instructions parsed from text.
5. For each invocation read definitionMessageId, callId, name and arguments from that part’s data. The application decides which clients should act. A client selected to execute the call checks the registered definition and local permissions.
6. Use the `executionMode` in that definition to decide whether to reply. If execution fails or permission is denied, report failure when a callback is due.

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
        "extensions": ["https://mashiike.github.io/a2a-client-tools/v0.1"],
        "parts": [{
          "data": {
            "type": "client_tool_call",
            "definitionMessageId": "m1",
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

Each invocation Part requires a nonempty opaque string callId unique within the task, the registered name and an arguments object matching inputSchema. Process valid calls even when another Part is unrelated or malformed. Grouping calls does not require simultaneous execution or ordered completion.

For example, a single message can include these parts if the timer was offered in m1 and the toast in m3:

```json
{
  "parts": [
    {"text": "Starting two actions."},
    {"data": {"type": "client_tool_call", "definitionMessageId": "m1", "callId": "call-2", "name": "start_timer", "arguments": {"seconds": 3}}},
    {"data": {"type": "client_tool_call", "definitionMessageId": "m3", "callId": "call-3", "name": "toast", "arguments": {"text": "Timer started"}}}
  ]
}
```

If the toast uses `fire_and_forget`, only the timer needs a callback.

Each call MUST carry `definitionMessageId`, the messageId of the client message that supplied this particular tool. Resolve by task, definitionMessageId and name. In the single-timer example m1 supplied the definition and m2 announces the call. Never substitute a newer same-name handler for an unknown definition. If a version is unavailable the client may ignore the call or report failure when the original contract expects a callback. An unanswered call that expects a callback can time out. The result RPC still uses taskId and callId alone.

A notification can reach multiple subscribers. Receiving it does not grant execution or submission rights. Applications decide how to handle duplicate deliveries, disconnections and replay. The extension makes no delivery or exactly-once execution guarantee.

## 4. ClientTools.SubmitResults

POST one JSON-RPC object to the same endpoint. Put one or more ready outcomes for a single task in `params.results`, even for a single call. Calls can come from different messages. Send results promptly without waiting for unrelated handlers or for the SSE stream to close. Omit `fire_and_forget` calls. A top-level JSON-RPC batch is unnecessary.

The [A2A AgentInterface](https://a2a-protocol.org/latest/specification/) routing rule also applies to this extension method. If the selected interface specifies `tenant`, include that value in `params.tenant` alongside `taskId`, just as in `SendStreamingMessage`. The examples assume an interface without `tenant`.

Example headers for an endpoint at /a2a:

```http
POST /a2a HTTP/1.1
Host: agent.example.org
Content-Type: application/json
Accept: application/json
A2A-Version: 1.0
A2A-Extensions: https://mashiike.github.io/a2a-client-tools/v0.1
```

Request body follows. The JSON-RPC method is `ClientTools.SubmitResults`. Each request requires its own JSON-RPC id. The taskId and callId correlate the outcome with the invocation independently of that id.

```json
{
  "jsonrpc": "2.0",
  "id": "request-2",
  "method": "ClientTools.SubmitResults",
  "params": {
    "taskId": "t1",
    "results": [
      {"callId": "call-1", "result": 3012}
    ]
  }
}
```

Each entry requires a nonempty string `callId` and exactly one of `result` and `error`. Presence matters. Reject an entry with both or neither.

- Success requires `result`. Any JSON value, including `null`, is valid. Omitting the field is invalid.
- Failure requires a nonempty code string in `error`. A reported tool failure is a valid outcome.

### Acknowledgement

The server records accepted outcomes before acknowledging them. Match the response by JSON-RPC id. Keep processing the event stream independently.

```json
{"jsonrpc":"2.0","id":"request-2","result":{"rejected":[]}}
```

The server MUST return `result.rejected` on success. It lists each rejection once as `{index, reason}`, in ascending order of zero-based position in `params.results`. All other entries were accepted, including identical retries of retained outcomes. Acceptance does not imply the agent has consumed a result.

For example, the second entry below lacks a call ID. The first reports a completed animation with an explicit null result. The third reports a failed timer.

```json
{
  "jsonrpc": "2.0",
  "id": "request-3",
  "method": "ClientTools.SubmitResults",
  "params": {
    "taskId": "t2",
    "results": [
      {"callId": "animation-1", "result": null},
      {"result": null},
      {"callId": "timer-1", "error": "DENIED"}
    ]
  }
}
```

```json
{"jsonrpc":"2.0","id":"request-3","result":{"rejected":[{"index":1,"reason":"invalid"}]}}
```

Validate the envelope, task and authorization before processing any entries. Apply the agent's A2A authorization policy. Knowing taskId and callId does not authorize a submission. A missing or invalid taskId or an absent, empty or non-array results field yields JSON-RPC Invalid params (-32602). A task-level rejection applies to the entire request.

Process entries independently in array order. Return the same acknowledgement even if every entry is rejected. The first valid outcome wins. A rejected entry does not settle a call or roll back another entry.

1. Reject a malformed entry or missing, empty or non-string `callId` as `invalid`.
2. Reject an unknown call or a call that takes no callback as `unavailable`.
3. Reject an outcome that violates the call's result contract as `invalid`.
4. Accept an identical retry. Reject an expired call or a conflicting outcome as `unavailable`.

## 5. Matching results to calls

Each (taskId, callId) identifies one logical call. The server MUST match replies by this pair, regardless of arrival order. At most one outcome can settle a call. A repeat submission MUST NOT replace the accepted outcome or complete the call again. A malformed submission does not settle it.

The callback deadline runs from dispatch. Expiry ends the wait and says nothing about whether the tool ran. `sync` calls must settle or expire before successful task completion. `async` and `fire_and_forget` calls do not keep the task alive. A late reply cannot reopen a closed call or task.

The deadline applies to unsettled calls. While the task is active, acknowledge a repeat of a previously accepted outcome even after its deadline. Compare the result or the error code. A success and a failure always conflict. Ignore object member order and whitespace outside strings. Preserve array order and reuse the same numeric representations on retry.

If delivery is uncertain, the client can resubmit the same outcomes while the task is active. Match rejection indexes to the specific request being acknowledged. A retry MUST NOT execute a tool again.

## 6. Trust boundaries

Clients validate arguments against the local definition and enforce local permissions. Servers treat client definitions and results as untrusted input. Invocation arguments may be visible to other authorized subscribers.

## 7. Interoperability checks

- After A and B from m1, an accepted replacement B and addition C from m2 leave A sourced from m1. Replaying m1 does not roll back B.

- A toast generates one streamed invocation and zero callback requests.
- A timer permits another tool call before the timer result arrives.
- A `sync` animation succeeds with `result: null`.
- A `sync` window-size query rejects a missing required result.
- Two timers can finish in reverse order without exchanging results.
- Two different replies to one call cannot produce two outcomes.
- An unauthorized submission leaves the call open for an authorized reply.
- A reply after expiry cannot reopen the call.
