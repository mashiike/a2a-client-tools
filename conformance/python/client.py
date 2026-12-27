"""Synchronous A2A client. Supply a trusted endpoint and explicitly enabled handlers."""
import json
from concurrent.futures import ThreadPoolExecutor
from copy import deepcopy
from uuid import uuid4

import httpx
from jsonschema import Draft202012Validator
from referencing import Registry
from referencing.jsonschema import DRAFT202012

URI = 'https://mashiike.github.io/experimental-ext-client-tools/v1'
TERMINAL = {'TASK_STATE_' + state for state in ('COMPLETED', 'FAILED', 'CANCELED', 'REJECTED')}


def nonempty(x):
    return isinstance(x, str) and bool(x)


def local_only(resource):
    if isinstance(resource.contents, dict):
        for key in ('$ref', '$dynamicRef', '$recursiveRef'):
            if key in resource.contents and not resource.contents[key].startswith(('#',)) and resource.contents[key]:
                raise ValueError('External references forbidden')
        for child in resource.subresources():
            local_only(child)


def definitions(tools, handlers):
    seen = set()
    versions = {}
    for tool in tools:
        name = tool.get('name')
        if not nonempty(name) or name in seen:
            raise ValueError('Invalid or duplicate name')
        seen.add(name)
        if 'deleted' in tool:
            if tool['deleted'] is not True or len(tool) != 2:
                raise ValueError('Invalid deletion')
            continue
        if not isinstance(tool.get('description'), str):
            raise ValueError('Missing tool description')
        timeout = tool.get('timeoutMs', 1)
        if type(timeout) != int or not 1 <= timeout <= 2147483647:
            raise ValueError('Invalid timeoutMs')
        result, blocking = (tool.get(k, True) for k in ('returnsResult', 'blocking'))
        if type(result) != bool or type(blocking) != bool:
            raise ValueError('Invalid tool flags')
        schema = tool['inputSchema']
        local_only(DRAFT202012.create_resource(schema))
        Draft202012Validator.check_schema(schema)
        validator = Draft202012Validator(schema, registry=Registry())
        versions[name] = validator, handlers.get(name), result, blocking
    return versions


class RPCError(Exception):
    pass


def decode(envelope, request):
    if envelope.get('jsonrpc') != '2.0' or envelope.get('id') != request['id']:
        raise RPCError('Unmatched response')
    if 'error' in envelope:
        raise RPCError(envelope['error'])
    return envelope['result']


def stream_events(response):
    data = []
    for line in response.iter_lines():
        if not line and data:
            yield json.loads('\n'.join(data))
            data.clear()
        elif line == 'data' or line.startswith('data:'):
            data.append(line[5:].removeprefix(' '))


def invocations(update, task, context):
    status = update['status']
    message = status.get('message') or {}
    if status.get('state') != 'TASK_STATE_WORKING' or message.get('role') != 'ROLE_AGENT':
        return
    if any(obj.get('taskId') != task or obj.get('contextId') != context for obj in (message, update)):
        return
    extensions, parts = message.get('extensions'), message.get('parts')
    if not isinstance(extensions, list) or URI not in extensions:
        return
    if not isinstance(parts, list):
        return
    for part in parts:
        data = part.get('data') if isinstance(part, dict) else None
        if isinstance(data, dict) and data.get('type') == 'client_tool_call' and all(
            nonempty(data.get(k)) for k in ('definitionMessageId', 'callId', 'name')
        ):
            yield data


class Client:
    def __init__(self, endpoint, tenant=None, headers=None, timeout=60):
        self.endpoint, self.tenant, self.timeout = endpoint, tenant, timeout
        self.headers = {**(headers or {}), 'A2A-Version': '1.0', 'A2A-Extensions': URI,
                        'Content-Type': 'application/json'}
        self.task_id = self.context_id = self.message_id = None
        self.submissions, self.errors = [], []
        self._tasks = {}

    def _request(self, method, params):
        if self.tenant is not None:
            params['tenant'] = self.tenant
        return dict(jsonrpc='2.0', id=str(uuid4()), method=method, params=params)

    def _run(self, http, task, call, version):
        validator, handler, result, blocking = version
        params = dict(taskId=task, callId=call['callId'])
        try:
            args = call.get('arguments')
            if not isinstance(args, dict) or not validator.is_valid(args):
                params.update(status='failed', error=dict(code='INVALID_ARGUMENTS', message='Invalid arguments'))
            elif handler is None:
                raise PermissionError
            else:
                value = handler(args)
                if result:
                    json.dumps(value, allow_nan=False).encode()
                    params['result'] = value
                params['status'] = 'completed'
        except PermissionError:
            params.update(status='failed', error=dict(code='DENIED', message='Permission denied'))
        except Exception:
            params.update(status='failed', error=dict(code='TOOL_ERROR', message='Tool execution failed'))
        if result or blocking:
            entry = {k: v for k, v in params.items() if k != 'taskId'}
            request = self._request('ClientTools.SubmitResults', dict(taskId=task, results=[entry]))
            self.submissions.append(params)
            response = http.post(self.endpoint, headers={'Accept':'application/json'}, json=request)
            ack = decode(response.json(), request)
            if isinstance(ack, dict) and ack.get('rejected') == [0]:
                raise RPCError('Result rejected')
            if not isinstance(ack, dict) or ack.get('rejected') != []:
                raise RPCError('Invalid acknowledgement')
            response.raise_for_status()

    def send(self, text, tools=None, handlers=None, *, metadata=None, task_id=None,
             context_id=None, message_id=None, on_event=None):
        """Use sequential sends. A new task requires an initial Task event."""
        tools = deepcopy(tools or [])
        delta = definitions(tools, handlers or {})
        metadata = deepcopy(metadata or {})
        metadata.setdefault(URI, {})['tools'] = tools
        self.message_id = message_id or str(uuid4())
        message = dict(messageId=self.message_id, role='ROLE_USER', parts=[dict(text=text)],
                       extensions=[URI], metadata=metadata)
        if task_id:
            message['taskId'] = task_id
            if not context_id and task_id in self._tasks:
                context_id = self._tasks[task_id][0]
        if context_id:
            message['contextId'] = context_id
        request = self._request('SendStreamingMessage', dict(message=message))
        events, futures = [], []
        with httpx.Client(headers=self.headers, timeout=self.timeout, trust_env=False) as http, ThreadPoolExecutor() as pool:
            try:
                with http.stream('POST', self.endpoint, headers={'Accept':'text/event-stream'}, json=request) as r:
                    if 'application/json' in r.headers.get('content-type',''):
                        decode(json.loads(r.read()), request)
                        raise RPCError('Expected event stream')
                    r.raise_for_status()
                    for envelope in stream_events(r):
                        event = decode(envelope, request)
                        if not events:
                            task = event.get('task', {})
                            tid, cid = task.get('id', task_id), task.get('contextId', context_id)
                            if (not nonempty(tid) or not nonempty(cid) or
                                (task_id and task_id != tid) or (context_id and context_id != cid)):
                                raise RPCError('Missing or mismatched task')
                            self.task_id, self.context_id = tid, cid
                            context, versions, seen = self._tasks.setdefault(tid, (cid, {}, set()))
                            if cid != context:
                                raise RPCError('Context changed')
                            versions.setdefault(message['messageId'], delta)
                        update = event.get('statusUpdate')
                        if update and tid in self._tasks:
                            for call in invocations(update, tid, cid):
                                if call['callId'] in seen:
                                    continue
                                version = versions.get(call['definitionMessageId'], {}).get(call['name'])
                                if version:
                                    seen.add(call['callId'])
                                    futures.append(pool.submit(self._run, http, tid, deepcopy(call), version))
                        obj = update or event.get('task', {})
                        if (obj.get('taskId' if update else 'id') == tid and obj.get('contextId') == cid
                                and obj.get('status', {}).get('state') in TERMINAL):
                            self._tasks.pop(tid, None)
                        events.append(event)
                        if on_event:
                            on_event(event)
                    if not events:
                        raise RPCError('Empty stream')
            finally:
                for future in futures:
                    if future.exception():
                        self.errors.append(future.exception())
        return events
