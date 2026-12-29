# A2A Client Tools Extension

**Independent draft · Client Tools v0 · A2A 1.0**

A browser can offer local actions to a remote agent for one task. For example, it can start a timer while the agent prepares a presentation. The agent can keep working until it needs the elapsed time.

[Read the v0 protocol](v0/) · [Run the examples](https://github.com/mashiike/a2a-client-tools/blob/main/examples/README.md) · [Latest release](https://github.com/mashiike/a2a-client-tools/releases/latest)

## How a call works

The client offers a timer on a streaming request. The agent requests it in a WORKING update. When the timer fires, the client posts the outcome to the same JSON-RPC endpoint and checks the acknowledgement.

![The client offers a timer, runs it on a WORKING request and submits elapsed time while the agent continues processing.](timer-sequence.svg)

[Open the full-size diagram](timer-sequence.svg)

## Choose an execution mode

The two flags answer separate questions. Does the caller wait for completion? Does a successful call return a value?

| Action | Caller waits | Successful callback |
| --- | --- | --- |
| Show a toast | No | None |
| Start a timer | No | Elapsed time |
| Play an animation | Yes | Completion with `result: null` |
| Measure the window | Yes | Window size |

See the [execution contract](v0/#1-execution-contract) for defaults and failure behavior.

## Try it locally

[Build the examples](https://github.com/mashiike/a2a-client-tools/blob/main/examples/README.md#build-and-test), then run `node conformance/examples.mjs` from the repository root. The runner exercises Go and TypeScript in both roles on loopback, without an LLM or provider credentials.

- [Go SDK](https://github.com/mashiike/a2a-client-tools/tree/main/sdk/go) and [TypeScript SDK](https://github.com/mashiike/a2a-client-tools/tree/main/sdk/typescript)
- [Interoperability checks](https://github.com/mashiike/a2a-client-tools/tree/main/conformance) and [Python client](https://github.com/mashiike/a2a-client-tools/tree/main/conformance/python)
- [Local permissions and task authorization](https://github.com/mashiike/a2a-client-tools/blob/main/SECURITY.md#integration-checklist)

## Versions and status

A2A 1.0 is the core protocol. Client Tools v0 identifies the extension draft. Repository tags such as [v0.1.0](https://github.com/mashiike/a2a-client-tools/releases/tag/v0.1.0) identify releases of the reference implementations. The links to source code above follow the main branch.

This independent project is maintained outside the A2A project and published under [Apache 2.0](https://github.com/mashiike/a2a-client-tools/blob/main/LICENSE).
