import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { setTimeout as delay } from "node:timers/promises";
import { SendMessageRequest, TaskState } from "@a2a-js/sdk";
import { ClientFactory, JsonRpcTransportFactory } from "@a2a-js/sdk/client";
import { createClientToolsClient, SubmissionRejected } from "@experimental-ext-client-tools/sdk/client";
import { makeCard } from "./card.mjs";

const endpoint = process.argv[2] ?? "http://127.0.0.1:8080/a2a";
const inputSchema = {
  type: "object",
  properties: { value: { type: "number" } },
  required: ["value"],
  additionalProperties: false
};
const calls = [];

function localTool(name, description, flags, run) {
  return {
    definition: { name, description, inputSchema, ...flags },
    handle: async ({ arguments: args }, signal) => {
      assert.deepEqual(args, { value: 7 });
      calls.push(name);
      return run(args.value, signal);
    }
  };
}

const errors = [];
const tools = createClientToolsClient({
  endpoint,
  onError(error, call) {
    if (error instanceof SubmissionRejected && error.reason) console.error(call.name, error.reason);
    errors.push(error);
  }
});
const client = await new ClientFactory({ transports: [new JsonRpcTransportFactory()] })
  .createFromAgentCard(makeCard(endpoint));
const request = SendMessageRequest.fromJSON({
  message: {
    messageId: randomUUID(),
    role: "ROLE_USER",
    parts: [{ text: "Run the four client tools." }]
  }
});
const localTools = [
  localTool("toast", "Display a notification.", { returnsResult: false, blocking: false }, () => {}),
  localTool("timer", "Return the value after a delay.", { returnsResult: true, blocking: false },
    (value, signal) => delay(200, value, { signal })),
  localTool("animation", "Play an animation.", { returnsResult: false, blocking: true }, () => {}),
  localTool("size", "Return the size.", {}, value => value)
];

async function send(request, delta) {
  let task, state;
  for await (const { payload } of tools.sendMessageStream(client, request, delta, { signal: AbortSignal.timeout(10000) })) {
    if (payload?.$case === "task") task = payload.value;
    if (payload?.$case === "task" || payload?.$case === "statusUpdate") state = payload.value.status?.state;
  }
  return { task, state };
}

let lastState;
if (process.argv.includes("--update")) {
  request.message.metadata = { demoUpdate: true };
  const initial = await send(request, [
    localTools[0], localTools[2],
    localTool("timer", "Previous timer.", {}, () => assert.fail("unexpected old timer")),
    localTool("obsolete", "Remove me.", {}, () => assert.fail("unexpected obsolete call"))
  ]);
  assert.equal(initial.state, TaskState.TASK_STATE_INPUT_REQUIRED);
  const followUp = SendMessageRequest.fromJSON({ message: {
    messageId: randomUUID(), taskId: initial.task.id, contextId: initial.task.contextId,
    role: "ROLE_USER", parts: [{ text: "Confirmed." }]
  } });
  lastState = (await send(followUp, [localTools[1], localTools[3], { name: "obsolete", deleted: true }])).state;
} else {
  lastState = (await send(request, localTools)).state;
}
assert.equal(lastState, TaskState.TASK_STATE_COMPLETED);
assert.deepEqual(calls.sort(), ["animation", "size", "timer", "toast"]);
assert.deepEqual(errors, []);
console.log("PASS");
