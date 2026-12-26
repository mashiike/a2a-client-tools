"""Show observable differences, including replies that precede a Task."""
import json
import sys
from uuid import uuid4

import httpx
from client import URI, stream_events


def inspect_server(base):
    with httpx.Client(trust_env=False, timeout=8) as http:
        card = http.get(base + "/.well-known/agent-card.json").json()
        print(base, "skills is array:", isinstance(card.get("skills"), list))
        endpoint = card["supportedInterfaces"][0]["url"]
        assert endpoint == base + "/a2a"  # local examples only
        headers = {"A2A-Version": "1.0", "A2A-Extensions": URI, "Accept": "text/event-stream"}
        for label, extra in [("valid", {}), ("missing schema", {"inputSchema": None}),
                             ("large timeout", {"timeoutMs": 2**63})]:
            tool = {"name": "probe", "description": "Test registration", "inputSchema": {}, **extra}
            if tool["inputSchema"] is None:
                del tool["inputSchema"]
            msg = {"messageId": str(uuid4()), "role": "ROLE_USER", "extensions": [URI],
                   "metadata": {URI: {"tools": [tool]}, "demoUpdate": True},
                   "parts": [{"text": "Probe"}]}
            rpc = {"jsonrpc": "2.0", "method": "SendStreamingMessage", "id": "test", "params": {"message": msg}}
            with http.stream("POST", endpoint, headers=headers, json=rpc) as response:
                mime = response.headers["content-type"].split(";")[0]
                replies = list(stream_events(response)) if mime == "text/event-stream" else [json.loads(response.read())]
                first = replies[0]
                print(label, mime, "activation echo:", response.headers.get("a2a-extensions") == URI,
                      "first reply:", first.get("error", {}).get("code", list(first.get("result", {}))))


if __name__ == "__main__":
    inspect_server(sys.argv[1].rstrip("/"))
