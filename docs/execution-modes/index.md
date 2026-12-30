# Three ways to call a client tool

An IDE offers three tools for a code review. Each diagram starts after the task is created. The IDE checks local permissions before running any tool. These are illustrative success paths. The [wire contract](../v0.1/) defines the messages and failure behavior.

## sync · Read the selection

The agent needs the selected code before it can review it. The caller waits for the outcome. Other work on the task can continue. This is the default when `executionMode` is omitted.

![The caller waits while the IDE reads the selected code and submits it.](sync.svg)

A tool that only confirms an action can return `null`. That is still a successful result.

## async · Run local tests

The agent asks the IDE to run a predefined test suite. The caller gets a handle immediately after dispatch and can review the diff while tests run. The server can use the handle to await the report later, even if the callback arrived early.

![The IDE runs tests while the agent reviews code, then sends the report.](async.svg)

## fire_and_forget · Show a notification

The IDE can show a local notification that review has started. The caller proceeds after dispatch. The IDE sends no callback, even if display fails. Use this mode only when the agent does not need confirmation.

![The agent requests a notification and continues without a callback.](fire_and_forget.svg)

For both result-bearing modes the acknowledgement reports acceptance of the submission. It does not determine when the caller reads the result. [Why use a common invocation model?](../rationale/)
