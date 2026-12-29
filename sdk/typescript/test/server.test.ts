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

function request(tools: unknown, followUp = false, taskId = "task", messageId = "m1") {
  return new RequestContext(
    SendMessageRequest.fromJSON({
      tenant: "t",
      message: {
        messageId,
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
  const { sdk, context, bus, events, submit } = await setup([{ ...base, executionMode: "async" as const }]);
  bus.on("event", () => submit(events[0]!.callId, { result: null }));
  const receipt = await sdk.invoke(context, bus, base.name, { value: null });
  assert.deepEqual(receipt, { status: "pending", call_id: events[0]!.callId });
  assert.equal(receipt.status, "pending");
  const args = { call_ids: [receipt.call_id], timeout_ms: 0 };
  const expected = { results: [{ ...receipt, status: "completed", result: null }] };
  assert.deepEqual(await sdk.awaitToolCalls(context, args), expected);
  submit(receipt.call_id, { result: null });
  assert.throws(() => submit(receipt.call_id, { result: 13 }), SubmissionError);
  assert.deepEqual(await sdk.awaitToolCalls(context, args), expected);
});

test("S02 validates groups and returns ordered, repeatable any/all snapshots", async () => {
  const { sdk, context, bus, submit } = await setup([{ ...base, executionMode: "async" as const }]);
  const first = await sdk.invoke(context, bus, base.name, { value: "a" });
  const second = await sdk.invoke(context, bus, base.name, { value: "b" });
  assert.equal(first.status, "pending");
  assert.equal(second.status, "pending");
  const call_ids = [first.call_id, second.call_id];
  submit(second.call_id, { error: "DENIED" });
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
  submit(first.call_id, { result: "a" });
  const all = await waiting;
  assert.ok("results" in all);
  assert.deepEqual(all.results[0], { call_id: first.call_id, status: "completed", result: "a" });
  assert.deepEqual(await sdk.awaitToolCalls(context, { call_ids }), all);
});

test("S03 aborts one waiter, preserves other waiters, and closes outstanding calls", async () => {
  const { sdk, context, bus, events, submit } = await setup([
    { ...base, executionMode: "async" as const },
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
  submit(receipt.call_id, { result: 7 });
  assert.deepEqual(await second, { results: [{ call_id: receipt.call_id, status: "completed", result: 7 }] });

  const blocking = sdk.invoke(context, bus, "blocking", { value: 7 });
  const other = request([], false, "other");
  sdk.admit(other.request, other.context, true);
  await sdk.register(other);
  assert.ok("status" in await sdk.awaitToolCalls(other, args));
  sdk.closeTask(positiveScope, context.taskId);
  assert.equal((await blocking).status, "failed");
  assert.throws(() => submit(events[1]!.callId, { result: 7 }), SubmissionError);
  assert.deepEqual(sdk.definitions(context), []);
  await sdk.register(context);
  assert.deepEqual(sdk.definitions(context), []);
});

test("S04 snapshots survive replacement, deletion and delayed retries", async () => {
  const old = { ...base, executionMode: "async" as const };
  const { sdk, context, bus, events, submit } = await setup([old]);
  const first = sdk.snapshot(context);
  const update = async (id: string, changes: unknown) => {
    const next = request(changes, true, "task", id);
    sdk.admit(next.request, next.context, true);
    await sdk.register(next);
  };
  const receipt = await first.invoke(bus, "probe", { value: 1 });
  assert.ok(receipt.status === "pending");
  const changed = { ...old, executionMode: "fire_and_forget" as const };
  const changes = [changed, { ...base, name: "added" }];
  const rejected = request(changes, true, "task", "rejected");
  sdk.admit(rejected.request, rejected.context, true);
  assert.deepEqual(sdk.definitions(context), first.definitions);
  await update("m2", changes);
  const second = sdk.snapshot(context);
  assert.equal((await second.invoke(bus, "probe", { value: 2 })).status, "dispatched");
  await assert.rejects(update("bad", [{ name: "added", deleted: true }, { name: "invalid" }]));
  await assert.rejects(update("bad", [base, { name: "probe", deleted: true }]));
  await update("m3", [{ name: "probe", deleted: true }]);
  await update("m2", changes);
  await update("m1", [old]);
  await update("m4", []);
  assert.deepEqual(sdk.definitions(context).map(t => [t.name, t.definitionMessageId]), [["added", "m2"]]);
  assert.equal((await first.invoke(bus, "probe", { value: 3 })).status, "pending");
  assert.deepEqual(events.map(e => e.definitionMessageId), ["m1", "m2", "m1"]);
  submit(receipt.call_id, { result: 1 });
  assert.deepEqual(await sdk.awaitToolCalls(context, { call_ids: [receipt.call_id] }),
    { results: [{ call_id: receipt.call_id, status: "completed", result: 1 }] });
  sdk.closeTask(positiveScope, "task");
});

test("an empty task can acquire tools but a missing task cannot", async () => {
  const { sdk, context } = await setup([]);
  for (const id of ["task", "unknown"]) {
    const next = request([base], true, id, "new");
    sdk.admit(next.request, next.context, true);
    await sdk.register(next);
    assert.equal(sdk.definitions(next).length, id === "task" ? 1 : 0);
  }
  assert.equal(sdk.definitions(context)[0]?.definitionMessageId, "new");
});

test("S06 dispatch failures yield no handle and blocking waits accept callbacks", async () => {
  const { sdk, context, bus, events, submit } = await setup([{ ...base, executionMode: "sync" }]);
  const badBus = new DefaultExecutionEventBus();
  badBus.publish = () => { throw new Error("Dispatch error"); };
  assert.deepEqual(await sdk.invoke(context, badBus, base.name, { value: 7 }), {
    status: "failed", error: "Client tool dispatch failed."
  });
  const invocation = sdk.invoke(context, bus, base.name, { value: 7 });
  for (const entry of [{}, {result: null, error: null}, {error: null}]) {
    assert.throws(() => submit(events[0]!.callId, entry), SubmissionError);
  }
  assert.throws(() => submit(events[0]!.callId, { result: null }, { ...positiveScope, owner: "not-owner" }), SubmissionError);
  submit(events[0]!.callId, { result: null });
  assert.deepEqual(await invocation, { status: "completed", result: null });
});

test("invalid initial catalogs and arguments fail before dispatch", async () => {
  const { sdk, context, bus, events } = await setup([base]);
  for (const executionMode of ["", "ASYNC", null, false, 1, {}]) {
    const invalid = request([{ ...base, executionMode }]);
    assert.throws(() => sdk.admit(invalid.request, invalid.context, true), { envelopeCode: -32602 });
  }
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
  assert.throws(() => submit(events[0]!.callId, {}), { code: -32602 });
  await delay(110);
  assert.equal((await invocation).status, "timeout");
  assert.throws(() => submit(events[0]!.callId, { result: 7 }), SubmissionError);
});

test("fire and forget ignores deadlines and rejects any callback", async () => {
  const { sdk, context, bus, events, submit } = await setup([
    { ...base, timeoutMs: 1, executionMode: "fire_and_forget" }
  ]);
  assert.deepEqual(await sdk.invoke(context, bus, base.name, { value: 7 }), { status: "dispatched" });
  assert.throws(() => submit(events[0]!.callId, {}), SubmissionError);
});

test("concurrent registrations preserve independent deltas and isolate inactive sends", async () => {
  const { sdk, context } = await setup([]);
  const messages = ["a", "b"].map(name => request([{ ...base, name }], true, "task", name));
  for (const next of messages) sdk.admit(next.request, next.context, true);
  await Promise.all(messages.map(next => sdk.register(next)));
  const inactive = request([{ name: "a", deleted: true }], true, "task", "inactive");
  await sdk.register(inactive);
  assert.deepEqual(sdk.definitions(inactive), []);
  assert.deepEqual(sdk.definitions(context).map(t => t.name).sort(), ["a", "b"]);
});

test("partial acceptance preserves a valid failure and a replay after deadline", async () => {
  const { sdk, context, bus, events } = await setup([{ ...base, executionMode: "async" as const }], 100);
  await sdk.invoke(context, bus, "probe", { value: 1 });
  await sdk.invoke(context, bus, "probe", { value: 2 });
  const failed = { callId: events[0]!.callId, error: "X" };
  const success = { callId: events[1]!.callId, result: null };
  for (const error of ["", null, { code: "X", message: "Denied" }]) {
    assert.deepEqual(sdk.acceptResults(positiveScope, context.taskId, [{ ...failed, error }]),
      { rejected: [{ index: 0, reason: "invalid" }] });
  }
  assert.deepEqual(sdk.acceptResults(positiveScope, context.taskId, [failed, null]), { rejected: [{ index: 1, reason: "invalid" }] });
  assert.deepEqual(sdk.acceptResults(positiveScope, context.taskId, [{ ...failed, error: "Y" }]),
    { rejected: [{ index: 0, reason: "unavailable" }] });
  await delay(120);
  assert.deepEqual(sdk.acceptResults(positiveScope, context.taskId, [success, failed]), { rejected: [{ index: 0, reason: "unavailable" }] });
  sdk.closeTask(positiveScope, context.taskId);
});
