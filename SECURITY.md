# Security policy

Client Tools is an experimental extension. The Go and TypeScript examples assume one trusted caller on loopback and keep task state in memory. Do not expose the example servers to untrusted networks.

## Report a vulnerability

Open the [Security tab](https://github.com/mashiike/experimental-ext-client-tools/security). If **Report a vulnerability** is available, use it to send a private report. Otherwise, [open an issue](https://github.com/mashiike/experimental-ext-client-tools/issues/new) asking only for a private security contact. Wait for a private channel before sharing details.

In the private report, include the affected release or commit, SDK and runtime versions, the expected and observed behavior, and a minimal reproduction with synthetic data. Remove credentials, personal information and real task payloads from logs and traces.

## Integration checklist

- Authenticate callers and check their access to the task and tenant on both the message and `ClientTools.SubmitResults` paths. Knowing a task ID or call ID does not grant permission.
- On the client, allow only locally registered tools. Validate arguments against the definition selected for that call and check local permissions before executing it.
- On the server, treat tool definitions and results as untrusted input. Match each result to its pending call within the authorized task.
- Keep secrets out of invocation arguments. Other authorized subscribers may see the same stream.

See the [v0 protocol](docs/v0/index.md) for the trust boundaries and interoperability checks.
