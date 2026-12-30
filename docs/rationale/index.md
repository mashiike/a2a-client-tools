# Why Client Tools?

Consider an IDE asking a remote agent to review a change. The IDE can share the selected code, run tests in the workspace and show a desktop notification. These three actions differ in what the agent needs to know and when it needs to know it.

This page explains the design choices behind the [v0.1 protocol](../v0.1/). It adds no requirements.

## Why client-defined tools?

The IDE knows which editor is active, which test suite belongs to the workspace and what the user has allowed. It can offer just those operations for the review task. A second workspace connected to the same agent might offer a different set.

An accepted follow-up can replace a tool while a call is in flight. Each call carries a `definitionMessageId` so the client can look up the original handler even after the replacement. The client still checks arguments and local permissions at execution time. If several subscribers receive the stream, the host decides which one executes the call. Other subscribers may see the arguments, so keep secrets out of them.

## Why asynchronous execution?

A test suite can take minutes. While the IDE runs it, the agent can review the diff and prepare comments. It only needs the test report when it is ready to check those comments against the results.

The agent requests the run in a `WORKING` update. The caller gets a handle after dispatch and can collect the outcome later. If the report matters to the review, the agent should collect it before completing the task. An outstanding asynchronous call does not keep the task alive.

## Why a common invocation model?

For a review that cannot begin without the selected code, the agent could ask for it through ordinary A2A input handling. Putting the task in `TASK_STATE_INPUT_REQUIRED` and resuming it with the reply is a valid design.

Once the client can receive a tool request during execution and send back a correlated outcome, that same exchange also works for reading the selection. The caller simply waits for the outcome immediately. The IDE can use the same dispatch, permission checks and result submission for both operations.

The distinction is the scope of the wait. A synchronous call holds up the code that invoked it. The task can still have other work in progress.

## Why three execution modes?

Choose the tool's `executionMode` by asking whether the caller needs an outcome and, if so, when.

| What does the caller need? | Mode | IDE example |
| --- | --- | --- |
| An outcome before the next step | `sync` (default) | Read the selection before reviewing it. |
| An outcome later | `async` | Run tests while reviewing the diff. |
| No outcome | `fire_and_forget` | Show a notification and proceed after dispatch. |

Consider saving a file before reading it from disk. Even if the save produces no data, the caller needs to know whether it succeeded. A successful save can return `result: null`, and a failure can return an error. Both settle the call. This is an ordinary `sync` invocation, so a fourth mode for completion alone would add no new behavior.

With `fire_and_forget`, the agent knows only that the request was dispatched. It cannot infer that the user saw the notification. [Compare the three message sequences](../execution-modes/).

## Why a dedicated result method?

Suppose two test runs finish in reverse order while the user sends a new instruction. The instruction belongs to the conversation. Each report belongs to a particular call, regardless of arrival order.

`ClientTools.SubmitResults` lets the client submit one or more outcomes to the same JSON-RPC endpoint. The task ID scopes the batch and each call ID identifies a pending invocation. The JSON-RPC request ID matches the acknowledgement to the POST. Rejected entries are identified by index, so a valid result can settle its call even when a neighboring entry is invalid.

## How does this fit with existing mechanisms?

Use [A2A input handling](https://a2a-protocol.org/latest/specification/) when the task should pause for more input, such as a user's decision about which files to review. The same task can also use Client Tools for operations the IDE has offered.

| If you need to… | Consider | How it relates to Client Tools |
| --- | --- | --- |
| Call a tool exposed by an MCP server | [MCP tools](https://modelcontextprotocol.io/specification/2025-11-25/server/tools) | The A2A caller can offer a local operation for one task without exposing an inbound tool endpoint. Its local handler could itself use an MCP client. |
| Describe a UI for a client to render | [A2UI over A2A](https://a2ui.org/specification/v1.0-a2ui-extension-specification/) | A2UI describes the interface. A Client Tools call can ask the host to perform a registered operation, such as measuring the window, and report the outcome. |
| Provide access to a platform service such as an LLM or MCP service | [Agent Stack](https://agentstack.beeai.dev/stable/agent-integration/overview) | Service injection lets the agent use a supplied service. Here the offering client runs the handler and controls which results leave the device. |
