# A2A Client Tools Extension

**Independent draft · Client Tools v0.1 · A2A 1.0**

An A2A client can offer local actions for one task. The agent requests them in WORKING updates, and the client controls execution on its own device.

[Read the v0.1 protocol](v0.1/) · [Run the examples](https://github.com/mashiike/a2a-client-tools/blob/main/examples/README.md) · [Latest release](https://github.com/mashiike/a2a-client-tools/releases/latest)

## Choose an execution mode

An IDE can offer local tools to a remote reviewer. Each tool definition selects one `executionMode`. The default is `sync`.

| Mode | Example | What the caller gets |
| --- | --- | --- |
| `sync` | Read selected code | The outcome, including a possible JSON null |
| `async` | Run local tests | A handle to await the outcome later |
| `fire_and_forget` | Show a notification | Dispatch status only |

![The IDE runs tests and submits a report while the agent continues reviewing code.](execution-modes/async.svg)

[Compare all three sequences](execution-modes/) · [Design rationale](rationale/)

## Try it locally

[Build the examples](https://github.com/mashiike/a2a-client-tools/blob/main/examples/README.md#build-and-test), then run `node conformance/examples.mjs` from the repository root. The runner exercises Go and TypeScript in both roles on loopback, without an LLM or provider credentials.

- [Go SDK](https://github.com/mashiike/a2a-client-tools/tree/main/sdk/go) and [TypeScript SDK](https://github.com/mashiike/a2a-client-tools/tree/main/sdk/typescript)
- [Interoperability checks](https://github.com/mashiike/a2a-client-tools/tree/main/conformance) and [Python client](https://github.com/mashiike/a2a-client-tools/tree/main/conformance/python)
- [Local permissions and task authorization](https://github.com/mashiike/a2a-client-tools/blob/main/SECURITY.md#integration-checklist)

## Versions and status

A2A 1.0 is the core protocol. [Client Tools v0.1](v0.1/#versioning-policy) identifies the extension. [Repository releases](https://github.com/mashiike/a2a-client-tools/releases) version the reference implementations independently. The source links above follow the main branch.

This independent project is maintained outside the A2A project and published under [Apache 2.0](https://github.com/mashiike/a2a-client-tools/blob/main/LICENSE).
