"""Run the independent client against both locally built servers."""
from pathlib import Path
import socket
import subprocess
import sys
import time

from client import URI, invocations
from probe import inspect_server


def check_parts():
    ids = dict(taskId="task", contextId="context")
    parts = [{"text": "progress"}]
    for key in ("one", "two"):
        parts.append({"data": dict(type="client_tool_call", definitionMessageId="m",
                                   name="timer", callId=key, arguments={})})
    message = dict(**ids, role="ROLE_AGENT", extensions=[URI], parts=parts)
    update = dict(**ids, status=dict(state="TASK_STATE_WORKING", message=message))
    assert [c["callId"] for c in invocations(update, "task", "context")] == ["one", "two"]
    assert not list(invocations(update, "other", "context"))


def exercise(command):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    base = f"http://127.0.0.1:{port}"
    server = subprocess.Popen([*command, str(port)])
    try:
        for _ in range(100):
            if server.poll() is not None:
                raise RuntimeError(f"{command} exited during startup")
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=0.2):
                    break
            except OSError:
                time.sleep(0.1)
        else:
            raise TimeoutError(command)
        inspect_server(base)
        subprocess.run([sys.executable, str(Path(__file__).with_name("check.py")),
                        base + "/a2a", "--all"], check=True, timeout=90)
    finally:
        server.terminate()
        try:
            server.wait(timeout=5)
        except subprocess.TimeoutExpired:
            server.kill()
            server.wait()


if __name__ == "__main__":
    if not __debug__:
        sys.exit("Enable assertions to run conformance checks")
    check_parts()
    exercise([".build/server"])
    exercise(["node", "examples/typescript/server.mjs"])
