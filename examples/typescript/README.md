# Client Tools TypeScript example

The example uses Node.js 20 or later and the official A2A TypeScript SDK. It starts an asynchronous timer, dispatches a toast without a callback, waits for a synchronous animation to return null, and reads a size. It then waits for the timer result.

From the repository root, install and build the SDK and install the example dependencies.

```sh
npm --prefix sdk/typescript ci
npm --prefix sdk/typescript run build
npm --prefix examples/typescript ci
```

In one terminal, run the local server.

```sh
node examples/typescript/server.mjs 8080
```

In another terminal, run the client.

```sh
node examples/typescript/client.mjs http://127.0.0.1:8080/a2a
```

The client prints `PASS` after all four handlers run and the task reaches `TASK_STATE_COMPLETED`. The server binds to the loopback address and uses a local example identity. The client and server can each be run against the corresponding Go example.
