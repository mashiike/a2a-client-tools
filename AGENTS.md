# Editing and reviewing Client Tools

Keep the extension small. Before adding a requirement, identify who needs to agree on it and what would fail without it.

Use `TASK_STATE_INPUT_REQUIRED` as a comparison. If the same question arises for ordinary A2A input, explain what changes for a nonblocking invocation before adding a rule. For example, concurrent calls need a correlation ID. Choosing which subscriber acts is application policy. Document SDK defaults as defaults.

## Where a rule belongs

- **A2A core** owns existing protocol behavior. Inherit those rules. Link to the relevant upstream section when useful. Preserve the original requirement level (for example, SHOULD versus MUST).
- **Public extension specification** (`docs/`, intended for GitHub Pages) defines what independently written clients and servers need to agree on beyond A2A core. Cover wire fields, defaults, observable behavior, failure semantics and minimal examples. Readers should be able to implement the extension without reading the SDK design.
- **Language-independent SDK contract** (`sdk/specification.md`) defines capabilities and observable behavior for callers, including tool results and local waits. Express requirements as outcomes. Avoid prescribing object lifetimes beyond observable task scope, storage algorithms, types or method names.
- **Language-specific SDK designs** (`sdk/go/design.md` and `sdk/typescript/design.md`) start from the corresponding official SDK. Put concrete signatures, transport adapters, event delivery, errors and cancellation here. Different APIs are expected. Introduce a shared abstraction only when demonstrated use cases require it.
- **Harness** owns scheduling, threading, parallelism, inference loops, model tool registration and delivery of results to the model. Keep these decisions out of the SDK contract. Check that a caller can use the SDK without an LLM.

## Examples

- Reference A2A activation rules. SDK header handling and fallback policy belong in the SDK design.
- Explain where the existing A2A tenant value goes in a new callback method. How the SDK obtains and propagates it is an implementation detail.
- Document the callback payload and when a result is due in the extension. The SDK provides promise handles and the definition and implementation of `await_tool_calls`. The harness chooses whether to expose it to a model.
- `blocking` controls when one server SDK invocation returns to its caller. The harness may run multiple blocking calls concurrently.

## Review checklist

- Identify the layer for each finding. Distinguish a core violation, an extension ambiguity, a common SDK behavior, a binding issue and a harness policy decision. Missing repetition of a core rule alone is not a protocol defect.
- For a proposed wire change, give a concrete interoperability case. Avoid speculative fields and new mechanisms without a current use case.
- Keep public examples consistent with the wire contract. Keep shared checks independent of API names. Check language-specific examples in the corresponding binding.

## Resuming work on Client Tools

Compare the current branch with main in mashiike/experimental-ext-client-tools. Check which files are tracked before relying on local probes, old chat summaries or prebuilt binaries. Start with README.md and docs/v1/index.md, then read sdk/specification.md and the relevant binding tests. Follow examples/README.md for reproducible commands.

Client Tools lets a client offer local actions while an A2A task continues working. Check these v1 distinctions when reviewing changes:

- Activation is per request. Definitions persist on the task. An accepted, activated follow-up can apply an atomic delta, including during WORKING if the host accepts it. Resuming without a delta preserves the catalog.
- Keep the selected definitionMessageId for an in-flight call across replacement or deletion. Correlate its outcome by taskId and callId.
- Use ClientTools.SubmitResults even for one outcome. Check rejected indices individually. Exercise all four combinations of blocking and returnsResult.

Before publication, check Git history for secrets and private material, review which SDK notes will become visible, and verify the Pages build and extension URI. From a clean checkout run the Go race tests, rebuild both examples, run TypeScript tests and run node conformance/examples.mjs for all four pairs with initial and updated catalogs. Record the tested revision and any skipped checks. Keep visibility changes and releases separate from review.
