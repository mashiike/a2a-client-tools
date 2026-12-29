# Why Client Tools?

This page explains the design choices behind the [v0 protocol](../v0/). It adds no requirements.

An IDE can offer an agent access to the current selection, a local test suite and desktop notifications. The IDE decides which actions are available for this task and enforces permissions on the device.

## Why a common invocation model?

A request for selected code could use ordinary [A2A](https://a2a-protocol.org/latest/specification/) input handling. If the whole task should wait for a reply, `TASK_STATE_INPUT_REQUIRED` is a valid choice.

A test run can take minutes. The agent may have other work to do while it waits, such as reviewing a diff. A `WORKING` update lets it request execution and correlate the report later without pausing the task.

The same request and result messages work when the caller needs an answer immediately. The client handles both kinds of calls through one path. Only the caller's waiting behavior changes. A notification requires no report at all.

The [three execution modes](../execution-modes/) capture those choices. A successful operation with no data can return JSON null. Knowing it finished is itself a result.

## Why a result method?

Suppose two test runs finish in reverse order while the user sends a new instruction. Treating all three arrivals as conversational turns would leave the application to distinguish outcomes from instructions and reconstruct their ordering.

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
