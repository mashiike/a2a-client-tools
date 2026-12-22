# Editing and reviewing Client Tools

Keep the extension small. Before adding a requirement, identify who needs to agree on it and what would fail without it.

Use `TASK_STATE_INPUT_REQUIRED` as a comparison. If the same question arises for ordinary A2A input, explain what changes for a nonblocking invocation before adding a rule. For example, concurrent calls need a correlation ID. Choosing which subscriber acts is application policy. Document SDK defaults as defaults.

## Where a rule belongs

- **A2A core** owns existing protocol behavior. Inherit those rules. Link to the relevant upstream section when useful. Preserve the original requirement level (for example, SHOULD versus MUST).
- **Public extension specification** (`docs/`, intended for GitHub Pages) defines what independently written clients and servers need to agree on beyond A2A core. Cover wire fields, defaults, observable behavior, failure semantics and minimal examples. Readers should be able to implement the extension without reading the SDK design.
- **SDK specification** (`sdk/specification.md`) describes the developer API and runtime choices, including promises, waiters, retries, model-facing results and system tools. Refer to the public specification for the wire contract.

## Examples

- Reference A2A activation rules. SDK header handling and fallback policy belong in the SDK design.
- Explain where the existing A2A tenant value goes in a new callback method. How the SDK obtains and propagates it is an implementation detail.
- Document the callback payload and when a result is due in the extension. Keep promise handles and `await_tool_calls` in the SDK.

## Review checklist

- Identify the layer for each finding. Distinguish a core violation, an extension ambiguity and an SDK implementation concern. Missing repetition of a core rule alone is not a protocol defect.
- For a proposed wire change, give a concrete interoperability case. Avoid speculative fields and new mechanisms without a current use case.
- Keep public examples consistent with the wire contract. Check SDK examples separately when affected.
