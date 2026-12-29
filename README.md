# Client Tools for A2A

[![Verify Client Tools](https://github.com/mashiike/a2a-client-tools/actions/workflows/verify.yml/badge.svg?branch=main)](https://github.com/mashiike/a2a-client-tools/actions/workflows/verify.yml)
[![Latest release](https://img.shields.io/github/v/release/mashiike/a2a-client-tools)](https://github.com/mashiike/a2a-client-tools/releases/latest)
[![License: Apache 2.0](https://img.shields.io/badge/license-Apache%202.0-blue)](LICENSE)

An independent draft extension for A2A 1.0 with experimental Go and TypeScript reference implementations. A client offers local tools when creating a task and can update individual tools on accepted follow-ups. The server requests a call through a WORKING event. When the call needs a reply, the client posts it to the same JSON-RPC endpoint.

[Run the four example pairings](examples/README.md) · [v0 protocol](https://mashiike.github.io/a2a-client-tools/v0/) · [Protocol source on main](docs/v0/index.md) · [SDK behavior](sdk/specification.md) · [Interoperability checks](conformance/README.md)

## How a call works

A browser offers a timer for one task. The agent starts it and keeps working. When the timer fires, the browser sends the result with the task and call IDs. The acknowledgement tells the browser whether the server accepted the result.

![The client offers a timer, runs it on a WORKING request and submits elapsed time while the agent continues processing.](docs/timer-sequence.svg)

The [execution matrix](docs/v0/index.md#1-execution-contract) covers all four combinations of waiting and returning a value.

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

Invocation Parts carry `definitionMessageId`. Each `ClientTools.SubmitResults` entry carries either `result` (null for completion only) or a nonempty `error` code. Rejections include the entry index and reason. Upgrade clients and servers together. Local SDK statuses are unchanged.

## Scope

Review the [integration checklist](SECURITY.md#integration-checklist) before connecting a client to a remote agent.

The examples use loopback HTTP and in-memory task state. They assume a single trusted local caller. Before integrating with a service, apply the host's authentication and task authorization to both request paths, enforce device permissions and route callbacks to the process holding the task. A dispatched event does not prove execution. The reference implementations provide no durable replay or distributed coordination.

The language-specific design notes record proposals. For current method signatures see the runnable examples. This project is independent of the A2A maintainers.

[Apache License 2.0](LICENSE)

## Migrating from v0.0.2 and earlier

The repository rename changes the extension identifier from
`https://mashiike.github.io/experimental-ext-client-tools/v0` to
`https://mashiike.github.io/a2a-client-tools/v0`. These are distinct identifiers.
Upgrade client and server together for new tasks and refresh cached Agent Cards.
Complete existing tasks with the original peers. A repository redirect cannot
translate extension headers or metadata keys.

Use `github.com/mashiike/a2a-client-tools/sdk/go` for Go imports and
`@a2a-client-tools/sdk` for the local TypeScript package. Reinstall the
[examples](examples/README.md) after switching branches. For an existing clone:

```sh
git remote set-url origin https://github.com/mashiike/a2a-client-tools.git
```

## Releases and GitHub Pages

Client Tools starts at `/v0` on A2A 1.0. [Release tags](https://github.com/mashiike/a2a-client-tools/releases) such as `v0.1.0` identify
repository snapshots. Compatible releases keep the same extension URI.
Breaking changes require a new URI under [A2A §4.6.3](https://a2a-protocol.org/latest/specification/#463-extension-versioning-and-compatibility).

Before merging a release PR, enable **Allow GitHub Actions to create and approve
pull requests** in Actions settings and select **GitHub Actions** as the Pages
source. Review the publication checklist in [AGENTS.md](AGENTS.md).

After checks pass on main, [tagpr](https://github.com/Songmu/tagpr) maintains
a release PR. The default first patch is `v0.0.1`. Apply `tagpr:minor` to
the release PR for `v0.1.0`. Merging the release PR creates a tag and GitHub
Release. Only a run that creates a tag deploys the checked Pages build from
`docs/`. If deployment fails, rerun the failed Pages job in that run.
