# Why Client Tools?

This page explains the design choices behind the [v0 protocol](../v0/). It adds no requirements.

Imagine a browser asking a remote agent to prepare a presentation. The browser offers three operations for this task. It can show a notification, measure the current window and start a timer. The agent can request a timer, continue preparing slides and use the elapsed time later. Only the browser knows which operations the user has permitted.

## When should the task wait?

If the agent needs the user to choose a template before proceeding, ordinary [A2A](https://a2a-protocol.org/latest/specification/) input handling fits. A task in `TASK_STATE_INPUT_REQUIRED` tells subscribers that more input is needed.

The timer poses a different question. The task still has useful work to do, even while one invocation awaits a result. A `WORKING` update carries the request and the timer can run alongside other work. Even a blocking call, such as measuring the window before laying out a slide, blocks the caller of that operation. It does not require a task-wide transition. A separate need for user input can still arise.

## Why a result method?

Suppose two timers finish in reverse order while the user sends a new instruction. Treating all three arrivals as conversational turns would leave the application to distinguish outcomes from instructions and reconstruct their ordering.

`ClientTools.SubmitResults` gives outcomes an explicit path on the same JSON-RPC endpoint. The task ID scopes the batch, each call ID identifies a pending invocation, and the acknowledgement identifies rejected entries by index. An accepted result can settle its own call even when a neighboring entry is invalid. The JSON-RPC request ID correlates the acknowledgement with its POST.

## Why keep definitions on the task?

Two browser tabs can offer different tools to the same server. An accepted follow-up can replace a handler while a previous invocation is still running. The call's `definitionMessageId` records which offer supplied the selected definition. This lets the client select the original handler while later calls use the replacement.

A tool offer describes a capability. The client still checks arguments and local permissions at execution time. A host with multiple subscribers needs a policy for who executes each call. Keep secrets out of streamed arguments.

## How does this fit with other protocols?

| If you need to… | Consider | How it relates to Client Tools |
| --- | --- | --- |
| Call a tool exposed by an MCP server | [MCP tools](https://modelcontextprotocol.io/specification/2025-11-25/server/tools) | The A2A caller can offer a local operation for one task without exposing an inbound tool endpoint. Its local handler could itself use an MCP client. |
| Describe a UI for a client to render | [A2UI over A2A](https://a2ui.org/specification/v1.0-a2ui-extension-specification/) | A2UI describes the interface. A Client Tools call can ask the host to perform a registered operation, such as measuring the window, and report the outcome. |
| Provide access to a platform service such as an LLM or MCP service | [Agent Stack](https://agentstack.beeai.dev/stable/agent-integration/overview) | Service injection lets the agent use a supplied service. Here the offering client runs the handler and controls which results leave the device. |

These approaches can coexist. A client that only needs to answer a question can use ordinary A2A messages. Use Client Tools when the agent needs to request a specific client-owned action during the task.
