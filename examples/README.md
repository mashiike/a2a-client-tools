# Run the Client Tools examples

These programs use local HTTP, JSON-RPC and SSE. They demonstrate a task with four client-defined tools. Both servers run a deterministic sequence without an LLM. The CLI clients simulate UI actions so all four pairings can run headlessly.

Use Go 1.26, Node.js 20 or later and npm. Run the commands from the repository root. Both servers are localhost examples without production authentication. Keep them on loopback. Use your host's authentication and authorization policy for both A2A requests and callbacks in a deployment.

## Build and test

```sh
(cd sdk/go && go test -race ./...)
mkdir -p .build
(cd examples/go && go build -o ../../.build/server ./server && go build -o ../../.build/client ./client)
npm --prefix sdk/typescript ci
npm --prefix sdk/typescript test
npm --prefix examples/typescript ci
```

## Run one pair manually

Start one server in the first terminal:

```sh
.build/server 8080
# Or: node examples/typescript/server.mjs 8080
```

Choose either client in another terminal:

```sh
node examples/typescript/client.mjs http://127.0.0.1:8080/a2a
# Or: .build/client http://127.0.0.1:8080/a2a
```

Look for PASS in the client output, then stop the server with Ctrl+C.

## Resume with a delta

Append `--update` to either client command. The server asks for confirmation (INPUT_REQUIRED). The client resumes the same task, replacing timer, adding size and deleting obsolete. Toast and animation still use their first message ID. This extra input simulates a user decision. Tool callbacks themselves never require user input.

## What to look for

| Tool | executionMode | Server sees | Callback |
| --- | --- | --- | --- |
| timer | `async` | A pending receipt, then a value via await_tool_calls | `result: 7` |
| toast | `fire_and_forget` | dispatched | none |
| animation | `sync` | completed with null | `result: null` |
| size | omitted (`sync`) | completed with a value | `result: 7` |

For `sync` and `async`, a tool failure sends a code such as `"error": "DENIED"`. The clients log `invalid` or `unavailable` when the server rejects an entry.

The client receives timer first. The server continues with the other tools before it reads the stored timer outcome. Timer completion and other callbacks may arrive in different orders.

## Interoperability check

```sh
node conformance/examples.mjs
```

The runner starts fresh processes on ephemeral loopback ports and prints two traces for each language pair (initial and update). An arrow pointing right marks an invocation. An arrow pointing left marks a client submission. A local HTTP observer checks the real envelopes and holds back the timer result to exercise asynchronous progress. It also rejects invalid catalogs and probes missing, duplicate and conflicting results without requiring special behavior in the example programs.

This smoke test exercises all three execution modes. The [full test plan](../conformance/README.md) includes further scenarios, including task resumption and multi-tenant routing.
