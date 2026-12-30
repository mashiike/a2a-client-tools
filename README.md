# Client Tools for A2A

[![Verify Client Tools](https://github.com/mashiike/a2a-client-tools/actions/workflows/verify.yml/badge.svg?branch=main)](https://github.com/mashiike/a2a-client-tools/actions/workflows/verify.yml)
[![Latest release](https://img.shields.io/github/v/release/mashiike/a2a-client-tools)](https://github.com/mashiike/a2a-client-tools/releases/latest)
[![License: Apache 2.0](https://img.shields.io/badge/license-Apache%202.0-blue)](LICENSE)

An independent draft extension for A2A 1.0 with experimental Go and TypeScript reference implementations. A client offers local tools when creating a task and can update individual tools on accepted follow-ups. The server requests a call through a WORKING event. When the call needs a reply, the client posts it to the same JSON-RPC endpoint.

[Run the four example pairings](examples/README.md) · [v0.1 protocol](https://mashiike.github.io/a2a-client-tools/v0.1/) · [Protocol source on main](docs/v0.1/index.md) · [SDK behavior](sdk/specification.md) · [Interoperability checks](conformance/README.md)

## Choose an execution mode

An IDE can offer local tools to a remote reviewer. Each tool definition selects one `executionMode`. The default is `sync`.

| Mode | Example | What the caller gets |
| --- | --- | --- |
| `sync` | Read selected code | The outcome, including a possible JSON null |
| `async` | Run local tests | A handle to await the outcome later |
| `fire_and_forget` | Show a notification | Dispatch status only |

![The IDE runs tests and submits a report while the agent continues reviewing code.](docs/execution-modes/async.svg)

[Compare all three sequences](docs/execution-modes/index.md) · [Design rationale](docs/rationale/index.md)

## Quick start

With Go 1.26, Node.js 20+ and npm, follow the [build steps](examples/README.md#build-and-test). From the repository root, start `.build/server 8080` in one terminal. In another, run:

```sh
node examples/typescript/client.mjs http://127.0.0.1:8080/a2a
```

Look for `PASS`, then stop the server with Ctrl+C. To exercise all four pairings after the build, run `node conformance/examples.mjs`.

| Language | SDK | Server | Client |
| --- | --- | --- | --- |
| Go | [clienttools](sdk/go/) | [Executor wrapper](examples/go/server/main.go) | [Streaming client](examples/go/client/main.go) |
| TypeScript | [SDK](sdk/typescript/) | [Event bus and middleware](examples/typescript/server.mjs) | [Streaming client](examples/typescript/client.mjs) |

The same four tools run in each pairing. The timer gives the server a handle immediately. The server dispatches a toast without a callback, waits for an animation to finish, reads a value synchronously and retrieves the timer result. No LLM or provider credentials are required.

Invocation Parts carry `definitionMessageId`. Each `ClientTools.SubmitResults` entry carries either `result` (any JSON value including null) or a nonempty `error` code. Rejections include the entry index and reason. Upgrade clients and servers together.

## Scope

Review the [integration checklist](SECURITY.md#integration-checklist) before connecting a client to a remote agent.

The examples use loopback HTTP and in-memory task state. They assume a single trusted local caller. Before integrating with a service, apply the host's authentication and task authorization to both request paths, enforce device permissions and route callbacks to the process holding the task. A dispatched event does not prove execution. The reference implementations provide no durable replay or distributed coordination.

The language-specific design notes record proposals. For current method signatures see the runnable examples. This project is independent of the A2A maintainers.

[Apache License 2.0](LICENSE)

## Releases and GitHub Pages

Client Tools v0.1 targets A2A 1.0. Its extension identifier is
`https://mashiike.github.io/a2a-client-tools/v0.1`.

### Versioning policy

Extension URIs follow `https://mashiike.github.io/a2a-client-tools/v{version}`.
Compatible changes retain the URI. Breaking changes require a new URI
under [A2A §4.6.3](https://a2a-protocol.org/latest/specification/#463-extension-versioning-and-compatibility).
[Repository releases](https://github.com/mashiike/a2a-client-tools/releases) version
the reference implementations independently. Use the exact extension URI
advertised in the Agent Card to determine compatibility.

### Publishing

Before merging a release PR, enable **Allow GitHub Actions to create and approve
pull requests** in Actions settings and select **GitHub Actions** as the Pages
source. Review the publication checklist in [AGENTS.md](AGENTS.md).

After checks pass on main, [tagpr](https://github.com/Songmu/tagpr) maintains
a release PR. Use `tagpr:minor` on the release PR for a minor release. Merging the release PR creates a tag and GitHub
Release. Only a run that creates a tag deploys the checked Pages build from
`docs/`. If deployment fails, rerun the failed Pages job in that run.
