import assert from "node:assert/strict";
import { test } from "node:test";
import { Message, StreamResponse } from "@a2a-js/sdk";
import { createClientToolsClient, ToolExecutionError } from "../src/client.js";
import { EXTENSION_URI, SUBMIT_METHOD } from "../src/shared.js";

const message = Message.fromJSON({
  messageId: "m1", role: "ROLE_USER", parts: [{ text: "Run probes." }], metadata: { caller: "example" }
});
const initial = StreamResponse.fromJSON({
  task: { id: "t1", contextId: "c1", status: { state: "TASK_STATE_WORKING" } }
});
const invocation = StreamResponse.fromJSON({
  statusUpdate: {
    taskId: "t1",
    contextId: "c1",
    status: {
      state: "TASK_STATE_WORKING",
      message: {
        messageId: "m2",
        taskId: "t1",
        contextId: "c1",
        role: "ROLE_AGENT",
        extensions: [EXTENSION_URI],
        parts: [{ data: { type: "client_tool_call", definitionMessageId: "m1", callId: "call-1", name: "probe", arguments: { value: null } } }]
      }
    }
  }
});
const definition = {
  name: "probe",
  description: "Return the supplied value when released.",
  inputSchema: { type: "object", required: ["value"] },
  executionMode: "async" as const
};

test("S05 replays no handler while retrying an ambiguous acknowledgement", { timeout: 2000 }, async () => {
  const attempts: Array<{ id: string; params: unknown }> = [];
  let resolveAck: () => void = () => {};
  const ack = new Promise<void>(resolve => { resolveAck = resolve; });
  const client = createClientToolsClient({
    endpoint: "https://agent.example/a2a",
    tenant: "t",
    headers: { "A2A-Extensions": "https://example.org/other" },
    fetch: async (_input, init) => {
      const request = JSON.parse(String(init?.body));
      const headers = new Headers(init?.headers);
      assert.equal(headers.get("A2A-Version"), "1.0");
      assert.deepEqual(headers.get("A2A-Extensions")?.split(",").map(value => value.trim()), ["https://example.org/other", EXTENSION_URI]);
      assert.equal(request.method, SUBMIT_METHOD);
      attempts.push(request);
      if (attempts.length === 1) throw new TypeError("Connection lost");
      resolveAck();
      return Response.json({ jsonrpc: "2.0", id: request.id, result: { rejected: [] } });
    }
  });
  let handled = 0;
  const tools = [{ definition, handle: () => { handled++; return null; } }];
  const session = client.prepare(message, tools);
  const readOnly = client.prepare(message, tools, { execute: false });
  assert.equal(session.message.metadata?.caller, "example");
  assert.equal(session.message.metadata?.[EXTENSION_URI].tools[0].executionMode, "async");
  assert.equal(session.handleEvent(invocation), undefined);
  session.handleEvent(initial);
  readOnly.handleEvent(initial);
  session.handleEvent(invocation);
  readOnly.handleEvent(invocation);
  session.handleEvent(invocation);
  const progress = StreamResponse.fromJSON({
    statusUpdate: {
      taskId: "t1", contextId: "c1",
      status: { state: "TASK_STATE_WORKING", message: { messageId: "m3", role: "ROLE_AGENT", parts: [{ text: "Ordinary progress." }] } }
    }
  });
  assert.equal(session.handleEvent(progress), undefined);
  await ack;
  assert.equal(handled, 1);
  assert.deepEqual(attempts.map(request => request.params), Array.from({ length: 2 }, () => ({
    taskId: "t1", tenant: "t", results: [{ callId: "call-1", result: null }]
  })));
  assert.notEqual(attempts[0]?.id, attempts[1]?.id);
  session.stop();
  readOnly.stop();
});

test("sync preserves null, failed execution is sanitized and fire-and-forget reports locally", { timeout: 2000 }, async () => {
  for (const mode of ["completed", "failed", "local-only"]) {
    let finished: () => void = () => {};
    const done = new Promise<void>(resolve => { finished = resolve; });
    const callbacks: unknown[] = [];
    const errors: string[] = [];
    const client = createClientToolsClient({
      endpoint: "https://agent.example/a2a",
      fetch: async (_input, init) => {
        const request = JSON.parse(String(init?.body));
        callbacks.push(request.params);
        finished();
        return Response.json({ jsonrpc: "2.0", id: request.id, result: { rejected: [] } });
      },
      onError: error => {
        errors.push(error.message);
        finished();
      }
    });
    const session = client.prepare(message, [{
      definition: { ...definition, executionMode: mode === "local-only" ? "fire_and_forget" : "sync" },
      handle: () => {
        if (mode !== "completed") throw new ToolExecutionError("DENIED", "Denied\n");
        return null;
      }
    }]);
    session.handleEvent(initial);
    session.handleEvent(invocation);
    await done;
    if (mode === "local-only") {
      assert.deepEqual(callbacks, []);
      assert.deepEqual(errors, ["Denied"]);
    } else if (mode === "failed") {
      assert.deepEqual(callbacks, [{
        taskId: "t1", results: [{ callId: "call-1", error: "DENIED" }]
      }]);
    } else {
      assert.deepEqual(callbacks, [{ taskId: "t1", results: [{ callId: "call-1", result: null }] }]);
    }
    session.stop();
  }
});

test("a resumed stream resolves both old and new handlers and ignores unknown origins", async () => {
  const seen: string[] = [], errors: Error[] = [];
  const client = createClientToolsClient({ endpoint: "https://example.invalid", onError: e => errors.push(e) });
  const tool = (tag: string) => ({
    definition: { ...definition, executionMode: "fire_and_forget" as const }, handle: () => { seen.push(tag); }
  });
  const first = client.prepare(message, [tool("old")]);
  first.handleEvent(initial);
  first.stop();
  const next = client.prepare({ ...message, taskId: "t1", messageId: "m3" }, [tool("new")]);
  next.handleEvent(initial);
  for (const id of ["m1", "m3", "m1", "unknown"]) {
    const event = structuredClone(invocation);
    const payload = event.payload;
    assert.ok(payload?.$case === "statusUpdate");
    const part = payload.value.status!.message!.parts[0]!.content;
    assert.ok(part?.$case === "data");
    Object.assign(part.value, { definitionMessageId: id, callId: "call-" + id });
    next.handleEvent(event);
  }
  assert.deepEqual(seen, ["old", "new"]);
  assert.equal(errors.length, 1);
  next.stop();
});

test("mixed parts dispatch independently and replay is deduplicated per call", () => {
  const seen: string[] = [];
  const client = createClientToolsClient({ endpoint: "https://example.invalid" });
  const session = client.prepare(message, [{
    definition: { ...definition, executionMode: "fire_and_forget" as const },
    handle: call => seen.push(call.callId)
  }]);
  session.handleEvent(initial);
  const event = structuredClone(invocation);
  const payload = event.payload;
  assert.ok(payload?.$case === "statusUpdate");
  const parts = payload.value.status!.message!.parts;
  const second = structuredClone(parts[0]!);
  assert.ok(second.content?.$case === "data");
  second.content.value.callId = "call-2";
  parts.push(...Message.fromJSON({ parts: [
    { text: "progress" }, { data: { type: "client_tool_call" } }, { data: { type: "other" } }
  ] }).parts, second);
  assert.deepEqual(session.handleParts(event).map(call => call.callId), ["call-1", "call-2"]);
  session.handleEvent(event);
  assert.deepEqual(seen, ["call-1", "call-2"]);
  session.stop();
});

test("submitResults preserves zero-based rejection indexes and checks the ACK", async () => {
  const params = { taskId: "t", results: [
    { callId: "a", result: null },
    { callId: "b", result: null }
  ] } as const;
  const valid = [{ index: 1, reason: "invalid" }];
  let rejected: unknown = valid;
  const client = createClientToolsClient({
    endpoint: "https://example.invalid",
    fetch: async (_, init) => {
      const request = JSON.parse(String(init?.body));
      assert.equal(request.method, "ClientTools.SubmitResults");
      assert.deepEqual(request.params, params);
      return Response.json({ jsonrpc: "2.0", id: request.id, result: { rejected } });
    }
  });
  assert.deepEqual(await client.submitResults(params), valid);
  const at = (index: number) => ({ index, reason: "unavailable" });
  for (const invalid of [[1], [at(2)], [at(0), at(0)], [at(1), at(0)], [at(-1)], [{ reason: "invalid" }], [{ index: 0, reason: "other" }]]) {
    rejected = invalid;
    await assert.rejects(client.submitResults(params));
  }
});

test("single submission exposes the rejection reason", async () => {
  for (const reason of ["invalid", "unavailable"]) {
    const client = createClientToolsClient({
      endpoint: "https://example.invalid",
      fetch: async (_, init) => {
        const { id } = JSON.parse(String(init?.body));
        return Response.json({ jsonrpc: "2.0", id, result: { rejected: [{ index: 0, reason }] } });
      }
    });
    await assert.rejects(client.submitResult({ taskId: "t", callId: "c", error: "DENIED" }),
      { name: "SubmissionRejected", reason });
  }
});
