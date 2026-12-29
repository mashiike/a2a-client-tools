import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { AgentCard, Message, Role, Task, TaskState } from "@a2a-js/sdk";
import { AgentEvent, DefaultRequestHandler, InMemoryTaskStore } from "@a2a-js/sdk/server";
import { jsonRpcHandler, UserBuilder } from "@a2a-js/sdk/server/express";
import { createClientTools } from "@a2a-client-tools/sdk/server";
import express from "express";
import { makeCard } from "./card.mjs";

const port = Number(process.argv[2] ?? 8080);
assert(Number.isInteger(port) && port > 0 && port <= 65535, "Pass a valid port.");
const endpoint = `http://127.0.0.1:${port}/a2a`;
const agentCard = makeCard(endpoint);
const tools = createClientTools({ authorize: () => "local-example" });
const taskStore = new InMemoryTaskStore();
const scopes = new Map();

function status(bus, taskId, contextId, state, text) {
  bus.publish(AgentEvent.statusUpdate({
    taskId,
    contextId,
    status: {
      state,
      message: text === undefined ? undefined : Message.fromJSON({
        messageId: randomUUID(), taskId, contextId, role: Role.ROLE_AGENT, parts: [{ text }]
      }),
      timestamp: undefined
    },
    metadata: undefined
  }));
}

const executor = {
  async execute(context, bus) {
    const { taskId, contextId } = context;
    bus.publish(AgentEvent.task(Task.fromJSON({
      id: taskId, contextId, status: { state: TaskState.TASK_STATE_WORKING }
    })));
    const scope = await tools.register(context);
    if (!scope) throw new Error("Task access denied.");
    const snapshot = tools.snapshot(context);
    if (!context.task && context.userMessage.metadata?.demoUpdate) {
      status(bus, taskId, contextId, TaskState.TASK_STATE_INPUT_REQUIRED, "Please confirm the updated tools.");
      return;
    }
    const run = { scope, contextId };
    scopes.set(taskId, run);
    let terminal = TaskState.TASK_STATE_COMPLETED;
    try {
      status(bus, taskId, contextId, TaskState.TASK_STATE_WORKING, "Calling client tools.");
      assert.ok(!snapshot.definitions.some(t => t.name === "obsolete"));
      const args = { value: 7 };
      const timer = await snapshot.invoke(bus, "timer", args);
      assert.equal(timer.status, "pending");
      assert.deepEqual(await snapshot.invoke(bus, "toast", args), { status: "dispatched" });
      assert.deepEqual(await snapshot.invoke(bus, "animation", args), { status: "completed", result: null });
      assert.deepEqual(await snapshot.invoke(bus, "size", args), { status: "completed", result: 7 });
      assert.deepEqual(await tools.awaitToolCalls(context, { call_ids: [timer.call_id] }), {
        results: [{ call_id: timer.call_id, status: "completed", result: 7 }]
      });
    } catch (error) {
      terminal = TaskState.TASK_STATE_FAILED;
      if (scopes.get(taskId) === run) console.error(error);
    } finally {
      if (scopes.get(taskId) === run) {
        scopes.delete(taskId);
        tools.closeTask(scope, taskId);
        status(bus, taskId, contextId, terminal);
      }
    }
  },
  async cancelTask(taskId, bus) {
    const snapshot = tools.snapshot(context);
    if (!context.task && context.userMessage.metadata?.demoUpdate) {
      status(bus, taskId, contextId, TaskState.TASK_STATE_INPUT_REQUIRED, "Please confirm the updated tools.");
      return;
    }
    const run = scopes.get(taskId);
    if (!run) return;
    scopes.delete(taskId);
    tools.closeTask(run.scope, taskId);
    status(bus, taskId, run.contextId, TaskState.TASK_STATE_CANCELED);
  }
};

class ClientToolsRequestHandler extends DefaultRequestHandler {
  sendMessageStream(params, context) {
    tools.admit(params, context, true);
    return super.sendMessageStream(params, context);
  }
}

const requestHandler = new ClientToolsRequestHandler(agentCard, taskStore, executor);
const userBuilder = UserBuilder.noAuthentication;
const app = express();
app.get("/.well-known/agent-card.json", (_req, res) => res.json(AgentCard.toJSON(agentCard)));
app.use("/a2a", express.json({ limit: "100kb" }), tools.middleware({ userBuilder }), jsonRpcHandler({
  requestHandler,
  userBuilder
}));
app.listen(port, "127.0.0.1", () => console.log(`Listening at ${endpoint}`));
