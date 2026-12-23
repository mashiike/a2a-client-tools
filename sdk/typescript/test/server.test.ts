import assert from "node:assert/strict";
import { setTimeout as delay } from "node:timers/promises";
import { test } from "node:test";
import { SendMessageRequest, Task } from "@a2a-js/sdk";
import { DefaultExecutionEventBus, RequestContext, ServerCallContext } from "@a2a-js/sdk/server";
import { createClientTools, SubmissionError, type AuthorizedScope } from "../src/server.js";
import { EXTENSION_URI, type ToolCall, type ToolDefinition } from "../src/shared.js";

const schema = {
  type: "object",
  properties: { value: {} },
  required: ["value"],
  additionalProperties: false
};
const base = { name: "probe", description: "Return the supplied value when released.", inputSchema: schema };
const positiveScope: AuthorizedScope = { owner: "owner", tenant: "t" };

function request(tools: unknown, followUp = false, taskId = "task") {
  return new RequestContext(
    SendMessageRequest.fromJSON({
      tenant: "t",
      message: {
        messageId: "m1",
        role: "ROLE_USER",
        taskId: followUp ? taskId : undefined,
        parts: [{ text: "Run tools." }],
        extensions: [EXTENSION_URI],
        metadata: { [EXTENSION_URI]: { tools } }
      }
    }),
    taskId,
    "context",
    new ServerCallContext({ requestedExtensions: [EXTENSION_URI], tenant: "t", requestedVersion: "1.0" }),
    followUp ? Task.fromJSON({ id: taskId, contextId: "context" }) : undefined
  );
}

async function setup(catalog: ToolDefinition[], maxMs = 1000) {
  const sdk = createClientTools({ authorize: () => "owner", deadlinePolicy: { maximumMs: maxMs } });
  const context = request(catalog);
  sdk.admit(context.request, context.context, true);
  assert.deepEqual(await sdk.register(context), positiveScope);
  const bus = new DefaultExecutionEventBus();
  const events: ToolCall[] = [];
  bus.on("event", event => {
    if (event.kind !== "statusUpdate") return;
    const content = event.data.status?.message?.parts[0]?.content;
    if (content?.$case === "data") events.push(content.value);
  });
  function submit(callId: string, fields: Record<string, unknown>, scope = positiveScope) {
    sdk.acceptResult(scope, { tenant: "t", taskId: context.taskId, callId, ...fields });
  }
  return { sdk, context, bus, events, submit };
}

test("S01 exposes an outcome accepted during dispatch and still returns pending", async () => {
  const { sdk, context, bus, events, submit } = await setup([{ ...base, blocking: false }]);
  bus.on("event", () => submit(events[0]!.callId, { status: "completed", result: null }));
  const receipt = await sdk.invoke(context, bus, base.name, { value: null });
  assert.deepEqual(receipt, { status: "pending", call_id: events[0]!.callId });
  assert.equal(receipt.status, "pending");
  const args = { call_ids: [receipt.call_id], timeout_ms: 0 };
  const expected = { results: [{ ...receipt, status: "completed", result: null }] };
  assert.deepEqual(await sdk.awaitToolCalls(context, args), expected);
  submit(receipt.call_id, { status: "completed", result: null });
  assert.throws(() => submit(receipt.call_id, { status: "completed", result: 13 }), SubmissionError);
  assert.deepEqual(await sdk.awaitToolCalls(context, args), expected);
});

test("S02 validates groups and returns ordered, repeatable any/all snapshots", async () => {
  const { sdk, context, bus, submit } = await setup([{ ...base, blocking: false }]);
  const first = await sdk.invoke(context, bus, base.name, { value: "a" });
  const second = await sdk.invoke(context, bus, base.name, { value: "b" });
  assert.equal(first.status, "pending");
  assert.equal(second.status, "pending");
  const call_ids = [first.call_id, second.call_id];
  submit(second.call_id, { status: "failed", error: { code: "DENIED", message: "Denied" } });
  const any = await sdk.awaitToolCalls(context, { call_ids, mode: "any" });
  assert.ok("results" in any);
  assert.deepEqual(any.results.map(({ call_id, status }) => [call_id, status]), [
    [first.call_id, "pending"], [second.call_id, "failed"]
  ]);
  assert.deepEqual(await sdk.awaitToolCalls(context, { call_ids, timeout_ms: 0 }), any);
  assert.deepEqual(await sdk.awaitToolCalls(context, { call_ids: [first.call_id, "other"] }), {
    status: "failed", error: "Unknown or ineligible tool call handle."
  });
  const waiting = sdk.awaitToolCalls(context, { call_ids });
  submit(first.call_id, { status: "completed", result: "a" });
  const all = await waiting;
  assert.ok("results" in all);
  assert.deepEqual(all.results[0], { call_id: first.call_id, status: "completed", result: "a" });
  assert.deepEqual(await sdk.awaitToolCalls(context, { call_ids }), all);
});

test("S03 aborts one waiter, preserves other waiters, and closes outstanding calls", async () => {
  const { sdk, context, bus, events, submit } = await setup([
    { ...base, blocking: false },
    { ...base, name: "blocking" }
  ]);
  const receipt = await sdk.invoke(context, bus, base.name, { value: 7 });
  assert.equal(receipt.status, "pending");
  const args = { call_ids: [receipt.call_id] };
  const aborter = new AbortController();
  const first = sdk.awaitToolCalls(context, args, aborter.signal);
  const second = sdk.awaitToolCalls(context, args);
  aborter.abort();
  await assert.rejects(first, { name: "AbortError" });
  submit(receipt.call_id, { status: "completed", result: 7 });
  assert.deepEqual(await second, { results: [{ call_id: receipt.call_id, status: "completed", result: 7 }] });

  const blocking = sdk.invoke(context, bus, "blocking", { value: 7 });
  const other = request([], false, "other");
  sdk.admit(other.request, other.context, true);
  await sdk.register(other);
  assert.ok("status" in await sdk.awaitToolCalls(other, args));
  sdk.closeTask(positiveScope, context.taskId);
  assert.equal((await blocking).status, "failed");
  assert.throws(() => submit(events[1]!.callId, { status: "completed", result: 7 }), SubmissionError);
  assert.deepEqual(sdk.definitions(context), []);
  await sdk.register(context);
  assert.deepEqual(sdk.definitions(context), []);
});

test("S04 keeps original and empty catalogs on follow-ups", async () => {
  for (const initial of [[{ ...base, blocking: false }], []]) {
    const { sdk, context } = await setup(initial);
    for (const change of [[{ ...base, name: "new" }], "malformed"]) {
      const followUp = request(change, true);
      sdk.admit(followUp.request, followUp.context, true);
      await sdk.register(followUp);
      assert.deepEqual(sdk.definitions(followUp), sdk.definitions(context));
    }
    const unknown = request([{ ...base, name: "new" }], true, "unknown");
    sdk.admit(unknown.request, unknown.context, true);
    await sdk.register(unknown);
    assert.deepEqual(sdk.definitions(unknown), []);
  }
});

test("S06 dispatch failures yield no handle and blocking waits accept callbacks", async () => {
  const { sdk, context, bus, events, submit } = await setup([{ ...base, returnsResult: false }]);
  const badBus = new DefaultExecutionEventBus();
  badBus.publish = () => { throw new Error("Dispatch error"); };
  assert.deepEqual(await sdk.invoke(context, badBus, base.name, { value: 7 }), {
    status: "failed", error: "Client tool dispatch failed."
  });
  const invocation = sdk.invoke(context, bus, base.name, { value: 7 });
  assert.throws(() => submit(events[0]!.callId, { status: "completed", result: null }), SubmissionError);
  assert.throws(() => submit(events[0]!.callId, { status: "completed" }, { ...positiveScope, owner: "not-owner" }), SubmissionError);
  submit(events[0]!.callId, { status: "completed" });
  assert.deepEqual(await invocation, { status: "completed" });
});

test("invalid initial catalogs and arguments fail before dispatch", async () => {
  const { sdk, context, bus, events } = await setup([base]);
  for (const catalog of [[base, base], [{ ...base, inputSchema: { $ref: "https://example.org/schema" } }], [{ ...base, inputSchema: { type: "bogus" } }]]) {
    const invalid = request(catalog);
    assert.throws(() => sdk.admit(invalid.request, invalid.context, true), { envelopeCode: -32602 });
  }
  assert.equal((await sdk.invoke(context, bus, base.name, {})).status, "failed");
  assert.deepEqual(events, []);
});

test("a missing result leaves the call open and expiry rejects late replies", async () => {
  const { sdk, context, bus, events, submit } = await setup([base], 100);
  const invocation = sdk.invoke(context, bus, base.name, { value: 7 });
  assert.throws(() => submit(events[0]!.callId, { status: "completed" }), { code: -32602 });
  await delay(110);
  assert.equal((await invocation).status, "timeout");
  assert.throws(() => submit(events[0]!.callId, { status: "completed", result: 7 }), SubmissionError);
});

test("fire and forget ignores deadlines and rejects any callback", async () => {
  const { sdk, context, bus, events, submit } = await setup([
    { ...base, timeoutMs: 1, returnsResult: false, blocking: false }
  ]);
  assert.deepEqual(await sdk.invoke(context, bus, base.name, { value: 7 }), { status: "dispatched" });
  assert.throws(() => submit(events[0]!.callId, { status: "completed" }), SubmissionError);
});
