# Independent Python interoperability check

Tested against d54b9b1. An independent implementer received only a copy of [the public draft](../../docs/v1/index.md), without repository sources, SDK designs, fixtures or conversation history. The generic client is unchanged from that exercise. The separate harness supplies the application-specific tool names, arguments, expected outcomes and demoUpdate switch. This is a test client with sequential sends and concurrent tool handlers. It assumes a trusted endpoint and explicit local handlers. It does not implement automatic discovery, retries, parallel sends or reconnect.

## Reproduce

Build and start either [example server](../../examples/README.md) on port 8080. From the repository root use Python 3.12 in a virtual environment. Run with assertions enabled.

```sh
python -m pip install -r conformance/python/requirements.txt
python conformance/python/check.py http://127.0.0.1:8080/a2a --all
python conformance/python/probe.py http://127.0.0.1:8080
```

Repeat with the other server. The probe reports observations for the local examples. It sends no credentials.

## Results

Each example passed six checks. A gate keeps timer pending until size starts, so a client that blocks the event loop cannot pass. The harness observes real callback responses and controls their order.

| Scenario | Go and TypeScript |
| --- | --- |
| Initial four modes | Completed. No toast POST, animation omits result, size and timer return 7. |
| Resume after INPUT_REQUIRED | Completed. Timer and size use the second message. Animation and toast still use the first. |
| Handler failure or JSON null, timer first | Both callbacks acknowledged. The sample task fails because it demands size equal to 7. |
| Handler failure or JSON null, timer after size ACK | Size acknowledged. Both examples close the task and reject the late timer with -32602. The exact rejection code is an observation of these examples. |

We also ran the initial and resumed client against each example through the repository's wire observer, including malformed updates and duplicate and conflicting callback probes. All four passed. The public JSON and SSE examples parse. The examples use their own application scenario and do not implement the literal start_timer demo from the draft.

## Draft review

- Section 2 defines acceptance on the server. The client staged a version and bound it on the first successful task event. A broadcast event on an older stream could arrive first. Explain that clients can prepare handlers before sending, and that seeing a task event does not confirm which concurrent delta won. No separate ACK is needed for these examples.
- Sections 2 and 3 would benefit from a complete follow-up showing taskId, contextId, a new messageId and an invocation referencing an unchanged tool's earlier messageId. Explicitly distinguish end of a stream from end of a task.
- Section 3 says both a single part and exactly one data part. Specify whether a text sibling is allowed. The test client required exactly one part overall. Specify which inner IDs must be present, as well as matching the outer update.
- An invalid registration lacking inputSchema produced -32602 over SSE in Go and a JSON document in TypeScript with the same Accept header. Document both before the first Task. The client handles both.
- Section 2 accepts positive integers for timeoutMs. At 2**63, Go rejected the request and TypeScript accepted it. Agree a portable bound or a common overflow policy before promising numeric interoperability.
- An authorized client unable to resolve a historical definition may ignore it. Delivery policy, old handler retention, reconnection and local scheduling remain application choices. The tests did not exercise concurrent senders, different owners, tenant routing, real authentication or replay after process restart.

## Example issues outside the wire extension

The Go example advertises skills as null instead of an array in its Agent Card. It did not echo A2A-Extensions on an activated streaming response. The TypeScript example provided both. The client took an endpoint directly, so a strict discovery failure would not be detected by the successful calls. See the [A2A data model](https://a2a-protocol.org/latest/specification/) and [activation guidance](https://a2a-protocol.org/latest/topics/extensions/).
