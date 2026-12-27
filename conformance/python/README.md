# Python interoperability checks

The original independent client was written against the public draft at d54b9b1.
This version follows the current draft, including multiple invocation Parts and
single-entry ClientTools.SubmitResults requests. It uses sequential messages
and concurrent tool handlers. It assumes trusted local servers and explicit handlers.

Build both [example servers](../../examples/README.md). From the repository root
in a Python 3.12 virtual environment, run the following commands with assertions enabled.

```sh
python -m pip install -r conformance/python/requirements.txt
python conformance/python/run.py
```

The runner checks discovery, activation, timeout bounds and multipart recognition.
For each server it exercises initial calls, catalog changes on resume, failed and
null outcomes, and late callbacks after task retirement. A gate holds the timer
until the size query starts. The example application requires size to return 7,
so failure and null cases should end in TASK_STATE_FAILED.

Use check.py ENDPOINT --all for an existing example endpoint ending in /a2a.
Use probe.py BASE_URL for discovery and wire checks. The client does not handle
reconnect, parallel sends, replay across restarts or production authorization.
