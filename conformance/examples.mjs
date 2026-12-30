// Run the CLI examples as independent processes. Observe the actual wire data.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { createServer } from "node:http";
import { createConnection } from "node:net";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";

process.chdir(fileURLToPath(new URL("../", import.meta.url)));
const uri = "https://mashiike.github.io/a2a-client-tools/v0.1";
const host = "127.0.0.1";
const listen = async server => {
  server.listen(0, host);
  await once(server, "listening");
  return server.address().port;
};

function launch(command, arg, update = false) {
  const child = spawn(command[0], [...command.slice(1), String(arg), ...(update ? ["--update"] : [])], {
    stdio: ["ignore", "pipe", "pipe"],
    env: { ...process.env, NO_PROXY: host, no_proxy: host }
  });
  let output = "";
  for (const pipe of [child.stdout, child.stderr]) pipe.on("data", b => output += b);
  return { child, closed: once(child, "close"), log: () => output };
}

async function ready(port, server) {
  for (let i = 0; i < 150 && server.child.exitCode === null; i++) {
    const socket = createConnection(port, host);
    try { await once(socket, "connect"); return; }
    catch { await sleep(40); }
    finally { socket.destroy(); }
  }
  throw Error("Server did not start");
}

const multipart = process.argv.includes("--multipart");
function observe(endpoint, updating) {
  let merged = false;
  let sawToast, checkedReplay, timerReady, timerAck;
  const timerReplayed = new Promise(resolve => { timerAck = resolve; });
  const timerEntry = new Promise(resolve => { timerReady = resolve; });
  const toast = new Promise(resolve => { sawToast = resolve; });
  const replay = new Promise(resolve => { checkedReplay = resolve; });
  const sources = new Map();
  let task, catalog = [], complete = false, failure;
  const calls = new Map(), replies = [], trace = [];
  function event(data) {
    const {result, error} = JSON.parse(data);
    assert.ifError(error);
    if (result.task) task = result.task;
    const update = result.statusUpdate;
    const status = update?.status ?? result.task?.status;
    if (!status) return;
    if (!updating) assert.notEqual(status.state, "TASK_STATE_INPUT_REQUIRED");
    if (status.state === "TASK_STATE_COMPLETED") complete = true;
    const msg = status.message;
    const call = msg?.parts?.[0]?.data;
    if (call?.type !== "client_tool_call") return;
    assert.ok(task?.id);
    assert.equal(call.definitionMessageId, sources.get(call.name));
    assert.equal(update.taskId, task.id);
    assert.equal(update.contextId, task.contextId);
    assert.equal(status.state, "TASK_STATE_WORKING");
    assert.equal(msg.role, "ROLE_AGENT");
    assert.ok(msg.extensions.includes(uri));
    assert.deepEqual(call.arguments, {value: 7});
    assert.ok(call.callId && !calls.has(call.callId));
    calls.set(call.callId, call.name);
    trace.push("→" + call.name);
    if (call.name === "toast") sawToast();
  }
  async function forward(req, res) {
    assert.equal(req.url, "/a2a");
    assert.equal(req.headers["a2a-version"], "1.0");
    assert.ok(req.headers["a2a-extensions"]?.includes(uri));
    let body = "";
    for await (const chunk of req) body += chunk;
    const {id, params, method} = JSON.parse(body);
    const streaming = method === "SendStreamingMessage";
    const item = params.results?.[0];
    if (streaming) {
      assert.ok(params.message.extensions.includes(uri));
      for (const entry of params.message.metadata[uri].tools) {
        catalog = catalog.filter(d => d.name !== entry.name);
        if (!entry.deleted) {
          sources.set(entry.name, params.message.messageId);
          catalog.push(entry);
        }
      }
    } else {
      assert.equal(method, "ClientTools.SubmitResults");
      assert.equal(params.results.length, 1);
      assert.equal(params.taskId, task.id);
      const name = calls.get(item.callId);
      assert.ok(["animation","size","timer"].includes(name));
      assert.ok(!("status" in item));
      if (name === "animation") assert.equal(item.result, null);
      else assert.equal(item.result, 7);
      trace.push("←" + name);
      replies.push(name);
      // Prove the server can dispatch another tool before the timer settles.
      if (name === "timer") {
        timerReady(item);
        await Promise.all([toast, replay]);
      }
    }
    const headers = new Headers();
    for (const key of ["content-type","accept","a2a-version","a2a-extensions"])
      if (req.headers[key]) headers.set(key, req.headers[key]);
    // Inject errors directly upstream so clients still exercise their normal APIs.
    async function probe(id, params) {
      const response = await fetch(endpoint, {
        method: "POST", headers, signal: AbortSignal.timeout(5000),
        body: JSON.stringify({ jsonrpc: "2.0", id, method, params })
      });
      const body = await response.text();
      const reply = response.headers.get("content-type")?.startsWith("text/event-stream")
        ? JSON.parse(body.split(/\r?\n/).find(line => line.startsWith("data:")).slice(5))
        : JSON.parse(body);
      assert.equal(reply.id, id);
      return reply;
    }
    if (streaming && params.message.taskId) {
      assert.ok(updating);
      const invalid = structuredClone(params);
      invalid.message.messageId = crypto.randomUUID();
      invalid.message.metadata[uri].tools = [
        { name: "toast", deleted: true }, { name: "broken" }
      ];
      const reply = await probe("invalid-update", invalid);
      assert.equal(reply.error?.code, -32602);
    }
    if (!streaming && calls.get(item.callId) === "size") {
      if (multipart) await timerReplayed; // Keep the task open until both retries finish.
      const toastId = [...calls].find(([, name]) => name === "toast")?.[0];
      assert.ok(toastId);
      const forbidden = await probe("forbidden", { taskId: task.id, results: [{ callId: toastId, result: null }] });
      assert.deepEqual(forbidden.result, { rejected: [{ index: 0, reason: "unavailable" }] });
      const invalidCodes = ["", null, { code: "DENIED", message: "Denied" }];
      const invalid = await probe("invalid-codes", {
        taskId: task.id, results: invalidCodes.map(error => ({ callId: item.callId, error }))
      });
      assert.deepEqual(invalid.result, { rejected: invalidCodes.map((_, index) => ({ index, reason: "invalid" })) });
      const { result, ...missing } = item;
      assert.deepEqual((await probe("missing", { taskId: task.id, results: [missing] })).result, { rejected: [{ index: 0, reason: "invalid" }] });
    }
    if (!streaming && calls.get(item.callId) === "animation") {
      for (const results of [[], null, {}]) {
        const invalid = await probe("invalid-list", { taskId: task.id, results });
        assert.equal(invalid.error?.code, -32602);
      }
      // Combine two real outcomes with invalid entries. Subsequent individual
      // submissions exercise identical retries after a lost acknowledgement.
      if (multipart) {
        const timer = await timerEntry;
        const results = [timer, {}, item, { ...timer, result: 8 }, null, item];
        const mixed = await probe("mixed", { taskId: task.id, results });
        assert.deepEqual(mixed.result, { rejected: [
          { index: 1, reason: "invalid" },
          { index: 3, reason: "unavailable" },
          { index: 4, reason: "invalid" }
        ] });
      }
    }
    const upstream = await fetch(endpoint, { method: "POST", headers, body, signal: AbortSignal.timeout(12000) });
    assert.equal(upstream.status, 200);
    const type = upstream.headers.get("content-type");
    res.setHeader("content-type", type);
    const active = upstream.headers.get("a2a-extensions");
    if (active) res.setHeader("a2a-extensions", active);
    if (!streaming) {
      const ack = await upstream.text();
      const parsed = JSON.parse(ack);
      assert.equal(parsed.id, id);
      assert.deepEqual(parsed.result, { rejected: [] });
      if (calls.get(item.callId) === "animation") {
        assert.deepEqual((await probe("duplicate", params)).result, { rejected: [] });
        const conflict = await probe("conflict", {
          taskId: params.taskId, results: [{ callId: item.callId,
          error: "DENIED" }]
        });
        assert.deepEqual(conflict.result, { rejected: [{ index: 0, reason: "unavailable" }] });
        checkedReplay();
      }
      if (calls.get(item.callId) === "timer") timerAck();
      res.end(ack);
      return;
    }
    assert.match(type, /^text\/event-stream/);
    res.flushHeaders();
    let pending = "";
    const buffered = [];
    for await (const chunk of upstream.body.pipeThrough(new TextDecoderStream())) {
      pending += chunk;
      const frames = pending.split(/\r?\n\r?\n/);
      pending = frames.pop();
      for (const frame of frames) {
        const data = frame.split(/\r?\n/).filter(l => l.startsWith("data:")).map(l => l.slice(5)).join("\n");
        if (data) event(data);
        if (!multipart) continue;
        // Test fixture: combine real calls into a single mixed message before
        // the first blocking call needs its response. Preserve source IDs.
        const envelope = data && JSON.parse(data);
        const msg = envelope?.result?.statusUpdate?.status?.message;
        const part = msg?.parts?.[0];
        if (part?.data?.type === "client_tool_call" && !merged) {
          buffered.push(part);
          if (part.data.name !== "animation") continue;
          assert.equal(buffered.length, 3);
          msg.parts = [{ text: "progress" }, buffered[0], { data: { type: "other" } }, ...buffered.slice(1)];
          merged = true;
          res.write("data: " + JSON.stringify(envelope) + "\n\n");
        } else res.write(frame + "\n\n");
      }
      if (!multipart) res.write(chunk);
    }
    res.end();
  }
  const proxy = createServer((req,res) => forward(req,res).catch(err => {
    failure ??= err;
    res.destroy();
  }));
  return { proxy, trace, check() {
    if (failure) throw failure;
    const modes = Object.fromEntries(catalog.map(d => [d.name, d.executionMode ?? "sync"]));
    assert.deepEqual(modes, { toast: "fire_and_forget", timer: "async", animation: "sync", size: "sync" });
    assert.deepEqual([...calls.values()], ["timer","toast","animation","size"]);
    assert.deepEqual(replies.sort(), ["animation","size","timer"]);
    assert.ok(complete);
    if (multipart) assert.ok(merged);
  }};
}

async function invalidCatalogs(endpoint) {
  const probe = { name: "probe", description: "Test", inputSchema: { type: "object" } };
  for (const tools of [
    [probe, probe], [{ ...probe, inputSchema: { type: "invalid" } }],
    ...["", "ASYNC", false, null].map(executionMode => [{ ...probe, executionMode }])
  ]) {
    const response = await fetch(endpoint, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "A2A-Version": "1.0",
        "A2A-Extensions": uri,
        Accept: "text/event-stream, application/json"
      },
      signal: AbortSignal.timeout(5000),
      body: JSON.stringify({
        jsonrpc: "2.0", id: "invalid", method: "SendStreamingMessage",
        params: { message: {
          messageId: crypto.randomUUID(), role: "ROLE_USER", parts: [{text:"test"}],
          extensions: [uri], metadata: { [uri]: { tools } }
        } }
      })
    });
    const reply = await response.json();
    assert.equal(reply.id, "invalid");
    assert.equal(reply.error?.code, -32602);
  }
}

async function pair(clientName, serverName, commands, updating) {
  const reservation = createServer();
  const port = await listen(reservation);
  await new Promise(resolve => reservation.close(resolve));
  const server = launch(commands[serverName].server, port);
  const monitor = observe(`http://${host}:${port}/a2a`, updating);
  let client, watchdog;
  try {
    await ready(port, server);
    await invalidCatalogs(`http://${host}:${port}/a2a`);
    const external = await listen(monitor.proxy);
    client = launch(commands[clientName].client, `http://${host}:${external}/a2a`, updating);
    watchdog = setTimeout(() => client.child.kill("SIGKILL"), 15000);
    const [code] = await client.closed;
    monitor.check();
    assert.equal(code, 0);
    assert.match(client.log(), /PASS/);
    console.log(`PASS ${updating ? "update" : "initial"} ${clientName} → ${serverName}: ${monitor.trace.join(" ")}`);
  } catch (err) {
    console.error({ clientName, serverName, trace: monitor.trace, server: server.log(), client: client?.log() });
    throw err;
  } finally {
    clearTimeout(watchdog);
    monitor.proxy.close();
    monitor.proxy.closeAllConnections();
    server.child.kill();
    await server.closed;
  }
}

const commands = {
  Go: { server: ["./.build/server"], client: ["./.build/client"] },
  TypeScript: {
    server: [process.execPath, "examples/typescript/server.mjs"],
    client: [process.execPath, "examples/typescript/client.mjs"]
  }
};
for (const server of Object.keys(commands)) {
  for (const client of Object.keys(commands)) {
    for (const updating of [false, true]) await pair(client, server, commands, updating);
  }
}
