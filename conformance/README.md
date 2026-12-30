# Client Tools v0.1 interoperability checks

The [verification workflow](../.github/workflows/verify.yml) runs SDK tests and exercises real HTTP and SSE traffic. The numbered scenarios below describe the test plan. A green run covers the assertions in the runners, including selected parts of those scenarios.

## Reproduce the checks

From the repository root, follow [Build and test](../examples/README.md#build-and-test) to build both Go binaries under `.build/`, install the TypeScript dependencies and test the SDKs. Then run the following with Python 3.12 in an activated virtual environment and assertions enabled.

```sh
node conformance/examples.mjs
python -m pip install -r conformance/python/requirements.txt
python conformance/python/run.py
```

- [Node runner](examples.mjs) starts separate processes for Go and TypeScript in both roles. Expect eight PASS traces, one initial and one update run for each of four pairings. The proxy checks the requests, SSE stream and callbacks.
- [Python runner](python/run.py) drives both example servers with a separate client. See the [discovery probes](python/probe.py) and [initial, update, failure, null and late cases](python/check.py).
- [Go](../sdk/go/clienttools_test.go), [TypeScript client](../sdk/typescript/test/client.test.ts) and [TypeScript server](../sdk/typescript/test/server.test.ts) tests exercise local SDK behavior, including the S01–S06 topics.

## Coverage guide

Use this map to find evidence for a scenario. A row may span several tests. An SDK assertion alone cannot establish wire behavior across all four pairings.

| Plan | Automated evidence | Limits |
| --- | --- | --- |
| W01–W04 | Node checks toast, timer, animation and size callbacks across all pairs. | Local timing needs separate SDK assertions. |
| W05–W06 | Node probes missing results. Python submits explicit null and a tool failure for size. | These are separate probes. Failure in every mode remains to be verified. |
| W07 | Go tests independent blocking calls. | Two nonblocking calls completing in reverse order remain unverified in the matrix. |
| W08 | Node replays the animation completion and then sends a conflicting error. | Checks retention during the active task. |
| W09 | Both SDK suites check deadline expiry. Python exercises replies after task retirement. | Retirement and expiry are distinct. The full live deadline scenario remains unverified across pairs. |
| W10–W11 | Node checks updated definitions, invalid catalogs, invalid updates and a forbidden toast callback. SDK tests cover snapshot changes. | The complete deletion and replay sequence remains unverified across pairs. |
| W12 | Go tests HTTP retry and tenant routing. | The tenant and progress sequence remains unverified across pairs. |
| W13–W14 | Node combines invocation parts and probes mixed, malformed and empty submissions. SDK tests check rejection indexes. | The proxy constructs the mixed message. Individual probes do not establish every batch permutation. |

## Test plan

The [extension](../docs/v0.1/index.md) defines the wire contract. The [SDK contract](../sdk/specification.md) defines the local assertions. A third-party implementation can meet the wire contract without exposing either reference API.

## Scope of each assertion

Measure wire assertions from HTTP and SSE. Measure SDK assertions from the public behavior available to a local caller. A runner may use any language-specific API. Record each verdict separately. W01–W04 pair wire assertions with local timing checks. W06–W09 and W12 also include local observations. Only the wire assertions determine protocol interoperability. Iterator termination, Promise adoption and middleware placement belong in the individual binding tests.

## Matrix and evidence

Run every W case over actual HTTP JSON-RPC and SSE for each pair. Use separate processes with no shared registry. No LLM, browser UI or external service is needed.

| Pair (client → server) | W01 | W02 | W03 | W04 |
| --- | --- | --- | --- | --- |
| Go → Go | GG01 | GG02 | GG03 | GG04 |
| Go → TypeScript | GT01 | GT02 | GT03 | GT04 |
| TypeScript → Go | TG01 | TG02 | TG03 | TG04 |
| TypeScript → TypeScript | TT01 | TT02 | TT03 | TT04 |

These 16 cases are the baseline. The target matrix also calls for W05–W14 in all four directions. Run S cases once per SDK. Report wire and local failures separately. Record pair, case, dependency versions, ordered redacted HTTP/SSE messages, handler counts, local outcomes and the failed assertion. A skipped case is unverified. Passing requires every applicable assertion. A runner watchdog expiry fails the case, never counts as a tool timeout.

## Shared scenario

Each case starts a fresh task unless specified. Use the extension URI and headers from the protocol example. Register a tool named `probe` with description "Return the supplied value when released." Its input schema is:

```json
{"type":"object","properties":{"value":{}},"required":["value"],"additionalProperties":false}
```

Use arguments `{"value":{"n":7}}` unless overridden. A test driver holds the handler at a barrier after recording its call ID. On release the handler returns the value for W02/W04 and explicit null for W03. W01 has no callback. A failure release produces code DENIED and message "Denied". Barrier controls and observations belong to the runner, never to the extension. Check causal order using recorded events, avoiding assumptions about network latency.

For every success case verify the initial Task precedes the WORKING invocation, the URI and identifiers match, and the data part preserves the tool name and arguments. Verify the callback, when due, uses a POST to the same endpoint with method `ClientTools.SubmitResults`, the task and call IDs, and its own request ID echoed by the acknowledgement. Full acceptance returns `{"rejected":[]}`. No tool invocation requires INPUT_REQUIRED. Keep the task open through the assertions, then finish it and drain the stream.

## Three execution modes, four test cases

The last column is a server SDK observation. Never expect these receipts on the wire.

| ID | executionMode | Successful callback | Caller observation |
| --- | --- | --- | --- |
| W01 | `fire_and_forget` | No POST, including after release | dispatched before release |
| W02 | `async` | `result` | pending before release, then await returns the value |
| W03 | `sync` | `result: null` | waits, then completed with explicit null |
| W04 | omitted (defaults to `sync`) | `result` | waits, then completed with the value |

For W01/W02 release after observing the receipt. For W03/W04 verify the call is waiting at the barrier, then release it independently. Reject a delta containing an unknown mode, an empty string, a boolean or JSON null.

## Further wire cases

| ID | Stimulus | Expected observation |
| --- | --- | --- |
| W05 | Repeat W04 with JSON null. Submit a missing result first through the test driver. | Missing result is rejected as `invalid` and leaves the call open. Explicit null succeeds. |
| W06 | Fail each mode at the barrier. | W01 sends nothing. Others send `error` as a nonempty code string, no result. RPC succeeds. SDK reports failed directly or on await. |
| W07 | Start two W02 calls with values A and B. Release B first. | Distinct call IDs. B resolves while A is pending. Each retains its own value. |
| W08 | Resubmit an accepted outcome, then send a different result for the same call. | No second settlement. Conflict is rejected as `unavailable`. Reference servers acknowledge identical retries while retained. |
| W09 | Hold W04 past a configured server deadline, observe expiry, then send the late callback before task completion. | SDK returns timeout. Late submission is rejected and cannot change the outcome. |
| W10 | Offer A and B from m1. Replace B and add C from m2. Remove B from m3. Replay m2. Try a mixed valid/invalid delta. | A retains m1, C retains m2, B stays absent. Invalid params (-32602) changes nothing. Older selected calls identify their original source. |
| W11 | Submit duplicate names in the initial catalog or an invalid initial schema. Separately submit a callback for W01. | Invalid catalog yields -32602. Ineligible callback is rejected by index. Neither changes state. |
| W12 | Use a selected interface with tenant t. Include ordinary progress before the call. | Both requests carry params.tenant t. Progress triggers no handler. Only the invocation runs. |
| W13 | Combine timer, toast and animation with text and unrelated data in one WORKING message. Include different definition sources on resume. | All three calls run once. Timer and animation have independent outcomes. Toast has none. Other parts trigger no tools. |
| W14 | Submit two valid outcomes mixed with malformed entries, a conflicting repeat and an identical repeat. Try empty results separately. | Malformed entries return `invalid` and conflicts return `unavailable`, each with its original index. Both calls settle once. Empty results yields -32602. |

Run `node conformance/examples.mjs --multipart` after building the examples. The HTTP observer combines three real invocation updates into one message for the client. It also groups two real results and exercises partial acceptance and replay. The example servers themselves send individual events.

For W10 use a follow-up the host supports and compare against the same message without tools. Acceptance by the host is outside the test. A negative test may use a raw HTTP driver to bypass local validation.

## SDK checks

- **S01** Receive an immediate callback before dispatch returns. W02 still returns a pending receipt. Its first read sees the outcome.
- **S02** With A pending and B completed, await [A,B] in any mode, then all with zero budget. Both snapshots retain input order. Release A and repeat all. Also check failure satisfies any, invalid handles fail as a group and repeated reads preserve outcomes.
- **S03** Stop one of two waiters. The other still receives the result. Closing a task releases blocked calls and prevents cross-task lookup.
- **S04** Hold a snapshot across atomic replacement and deletion. Compare the source ID and callback contract on old and new calls. Verify delayed replay, updates to empty catalogs, rejected updates and settlement of outstanding calls.
- **S05** Drop a callback acknowledgement and replay a notification. The default client runs the handler once and retries the same outcome. A read-only subscriber performs no work.
- **S06** Force dispatch failure. Return failed without a usable handle. Verify that progress and callbacks can still flow during a blocking call.

Reference design notes: [Go](../sdk/go/design.md) and [TypeScript](../sdk/typescript/design.md).
