# Client Tools for A2A

An independent draft extension for A2A 1.0 with experimental Go and TypeScript reference implementations. A client offers local tools when creating a task and can update individual tools on accepted follow-ups. The server requests a call through a WORKING event. When the call needs a reply, the client posts it to the same JSON-RPC endpoint.

[Run the four example pairings](examples/README.md) · [Protocol](docs/v1/index.md) · [SDK behavior](sdk/specification.md) · [Test plan](conformance/README.md)

| Language | SDK | Server | Client |
| --- | --- | --- | --- |
| Go | [clienttools](sdk/go/) | [Executor wrapper](examples/go/server/main.go) | [Streaming client](examples/go/client/main.go) |
| TypeScript | [SDK](sdk/typescript/) | [Event bus and middleware](examples/typescript/server.mjs) | [Streaming client](examples/typescript/client.mjs) |

The same four tools run in each pairing. The timer gives the server a handle immediately. The server dispatches a toast without a callback, waits for an animation to finish, reads a value synchronously and retrieves the timer result. No LLM or provider credentials are required.

Invocation Parts carry `definitionMessageId`. Each `ClientTools.SubmitResults` entry carries either `result` (null for completion only) or a nonempty `error` code. Rejections include the entry index and reason. Upgrade clients and servers together. Local SDK statuses are unchanged.

## Scope

The examples use loopback HTTP and in-memory task state. They assume a single trusted local caller. Before integrating with a service, apply the host's authentication and task authorization to both request paths, enforce device permissions and route callbacks to the process holding the task. A dispatched event does not prove execution. The reference implementations provide no durable replay or distributed coordination.

The language-specific design notes record proposals. For current method signatures see the runnable examples. This project is independent of the A2A maintainers.

[Apache License 2.0](LICENSE)
