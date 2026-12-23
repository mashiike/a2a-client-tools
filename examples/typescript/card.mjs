import { AgentCard } from "@a2a-js/sdk";
import { EXTENSION_URI } from "@experimental-ext-client-tools/sdk";

export function makeCard(endpoint) {
  return AgentCard.fromJSON({
    name: "Client Tools example",
    description: "Exercises the four client tool execution modes.",
    version: "0.1.0",
    supportedInterfaces: [{ url: endpoint, protocolBinding: "JSONRPC", protocolVersion: "1.0" }],
    capabilities: {
      streaming: true,
      extensions: [{ uri: EXTENSION_URI, required: false, description: "Invoke tools offered by the client." }]
    },
    defaultInputModes: ["text/plain"],
    defaultOutputModes: ["text/plain"],
    skills: [{
      id: "client-tools",
      name: "Run client tools",
      description: "Invoke a timer, toast, animation and size query.",
      tags: ["example"]
    }]
  });
}
