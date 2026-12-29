"""Black-box harness for the two example servers. Only this module knows their tools."""
import sys
import httpx
from unittest.mock import patch
from threading import Event, Condition
from client import Client


def definition(name, **options):
    schema = {"type": "object", "properties": {"value": {"type": "number"}},
              "required": ["value"], "additionalProperties": False}
    return dict(name=name, description="Run " + name, inputSchema=schema, **options)


def run(endpoint, mode):
    client = Client(endpoint, timeout=8)
    toast = definition("toast", executionMode="fire_and_forget")
    animation = definition("animation", executionMode="sync")
    timer = definition("timer", executionMode="async")
    size = definition("size")
    release = Event()
    # In error tests, enforce which POST reaches the example first. Record real ACKs.
    size_first = mode.endswith("-late")
    mode = mode.removesuffix("-late")
    first_ack = Event()
    observed = Condition()
    outcomes = {}
    post = httpx.Client.post

    def observe_post(http, *args, **kwargs):
        params = kwargs["json"]["params"]["results"][0]
        with observed:
            assert observed.wait_for(lambda: params["callId"] in calls, timeout=3)
            name = calls[params["callId"]]
        if mode in ("failure", "null") and name == ("timer" if size_first else "size"):
            if not first_ack.wait(4):
                raise RuntimeError("First callback failed to return")
        response = post(http, *args, **kwargs)
        body = response.json()
        assert body["id"] == kwargs["json"]["id"]
        outcomes[name] = body.get("error", {}).get("code", body.get("result"))
        if name == ("size" if size_first else "timer"):
            first_ack.set()
        return response
    called = []
    calls = {}
    states = []
    origins = {}
    terminal = "TASK_STATE_COMPLETED"

    def observe(event):
        status = event.get("statusUpdate", event.get("task", {})).get("status", {})
        states.append(status.get("state"))
        for part in status.get("message", {}).get("parts", []):
            data = part.get("data", {})
            if data.get("type") == "client_tool_call":
                with observed:
                    calls[data["callId"]] = data["name"]
                    observed.notify_all()
                origins[data["name"]] = data["definitionMessageId"]

    def invoke(name):
        def handler(args):
            called.append(name)
            assert args == {"value": 7}
            if name == "animation":
                return None
            if name == "timer":
                if not release.wait(4):
                    raise RuntimeError("Stream stalled during timer")
            if name == "size":
                release.set()
                if mode == "failure":
                    raise RuntimeError("Handler unavailable")
                if mode == "null":
                    return None
            return 7
        return handler

    def send(defs, **kwargs):
        handlers = {t["name"]: invoke(t["name"]) for t in defs if not t.get("deleted")}
        with patch.object(httpx.Client, "post", observe_post):
            client.send("Run probes", defs, handlers, on_event=observe, **kwargs)

    if mode == "update":
        send([toast, animation, definition("obsolete"), definition("timer")],
             metadata={"demoUpdate": True})
        assert states[-1] == "TASK_STATE_INPUT_REQUIRED", states
        original = client.message_id
        send([timer, size, {"name": "obsolete", "deleted": True}],
             task_id=client.task_id, context_id=client.context_id)
        assert origins == {"timer": client.message_id, "size": client.message_id,
                           "toast": original, "animation": original}, origins
    else:
        if mode in ("failure", "null"):
            terminal = "TASK_STATE_FAILED"  # Example application requires size == 7.
        send([toast, animation, timer, size])
    assert states[-1] == terminal, (states, client.errors)
    assert sorted(called) == ["animation", "size", "timer", "toast"], called
    replies = {calls[p["callId"]]: p for p in client.submissions}
    assert "toast" not in replies and replies["animation"]["result"] is None
    if mode == "failure":
        assert replies["size"]["error"] == "TOOL_ERROR" and "result" not in replies["size"]
    elif mode == "null":
        assert replies["size"]["result"] is None
    else:
        assert not client.errors, client.errors
        assert len(client.submissions) == 3 and replies["timer"]["result"] == replies["size"]["result"] == 7
    assert outcomes["animation"] == {"rejected": []} and outcomes["size"] == {"rejected": []}, outcomes
    if size_first:
        # Both examples retire the task on the unexpected size outcome.
        assert outcomes["timer"] == -32602 and len(client.errors) == 1, outcomes
    else:
        assert outcomes["timer"] == {"rejected": []} and not client.errors, (outcomes, client.errors)
    print("PASS", endpoint, mode, "late" if size_first else "", states[-1], outcomes)


if __name__ == "__main__":
    if len(sys.argv) < 2:
        sys.exit("Usage: python check.py ENDPOINT [--update | --all]")
    modes = ["initial", "update", "failure", "failure-late", "null", "null-late"]
    for case in modes if "--all" in sys.argv else ["update" if "--update" in sys.argv else "initial"]:
        run(sys.argv[1], case)
