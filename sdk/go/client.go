package clienttools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
)

// Call carries a validated invocation to the local permission check and handler.
type Call struct {
	DefinitionMessageID string
	TaskID              a2a.TaskID
	ContextID           string
	CallID              string
	Name                string
	Arguments           json.RawMessage
}

// ToolError supplies a public failure code and a local message.
type ToolError struct{ Code, Message string }

func (e *ToolError) Error() string { return e.Message }

type Tool struct {
	Definition Definition
	Permit     func(context.Context, Call) bool
	Handle     func(context.Context, Call) (json.RawMessage, error)
}

type ClientOptions struct {
	HTTPClient *http.Client
	// Headers applies service parameters to both the stream and callbacks.
	// Applications can also authenticate both through HTTPClient.Transport.
	Headers http.Header
	// OnError reports asynchronous handler errors without a callback and
	// submission failures. Implementations may call it concurrently.
	OnError func(Call, error)
}

type localVersion struct {
	catalog  catalog
	handlers map[string]Tool
}
type localTask struct {
	versions map[string]localVersion
	seen     map[string]bool
}

type Client struct {
	mu       sync.Mutex
	tasks    map[a2a.TaskID]*localTask
	official *a2aclient.Client
	endpoint a2a.AgentInterface
	options  ClientOptions
	initial  localVersion
}

// NewClient binds the local tools to one selected A2A 1.0 JSON-RPC interface.
// Select the interface from an Agent Card that advertises this extension.
func NewClient(ctx context.Context, endpoint *a2a.AgentInterface, tools []Tool, opts ClientOptions) (*Client, error) {
	if endpoint == nil || endpoint.ProtocolBinding != a2a.TransportProtocolJSONRPC || endpoint.ProtocolVersion != a2a.Version {
		return nil, errors.New("client tools requires an A2A 1.0 JSON-RPC interface")
	}
	initial, err := localTools(tools)
	if err != nil {
		return nil, err
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = http.DefaultClient
	}
	opts.Headers = opts.Headers.Clone()
	selected := *endpoint
	official, err := a2aclient.NewFromEndpoints(ctx, []*a2a.AgentInterface{&selected}, a2aclient.WithJSONRPCTransport(opts.HTTPClient))
	if err != nil {
		return nil, err
	}
	return &Client{tasks: make(map[a2a.TaskID]*localTask), official: official, endpoint: selected, options: opts, initial: initial}, nil
}

func (c *Client) Close() error { return c.official.Destroy() }

// SubscribeToTask returns an ordinary read-only A2A stream.
func (c *Client) SubscribeToTask(ctx context.Context, request *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error] {
	return c.official.SubscribeToTask(c.serviceContext(ctx, false), request)
}

func (c *Client) serviceContext(ctx context.Context, offer bool) context.Context {
	params := a2aclient.ServiceParams{}
	for name, values := range c.options.Headers {
		params.Append(name, values...)
	}
	if offer {
		params.Append(a2a.SvcParamExtensions, URI)
	}
	return a2aclient.AttachServiceParams(ctx, params)
}

func localTools(tools []Tool) (localVersion, error) {
	definitions := make([]Definition, 0, len(tools))
	handlers := make(map[string]Tool, len(tools))
	for _, tool := range tools {
		if tool.Handle == nil {
			return localVersion{}, fmt.Errorf("client tool %q requires a handler", tool.Definition.Name)
		}
		definitions = append(definitions, tool.Definition)
		handlers[tool.Definition.Name] = tool
	}
	catalog, err := compileCatalog(definitions)
	if err != nil {
		return localVersion{}, err
	}

	return localVersion{catalog, handlers}, nil
}

// Update is a per-message delta. Names may occur only once.
type Update struct {
	Tools  []Tool
	Delete []string
}

// SendStreamingMessage offers the initial registry or resumes without changes.
func (c *Client) SendStreamingMessage(ctx context.Context, request *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error] {
	return c.send(ctx, request, nil)
}

// SendUpdate sends changes on an existing task and handles calls using their original registrations.
func (c *Client) SendUpdate(ctx context.Context, request *a2a.SendMessageRequest, update Update) iter.Seq2[a2a.Event, error] {
	return c.send(ctx, request, &update)
}

func (c *Client) send(ctx context.Context, request *a2a.SendMessageRequest, update *Update) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if request == nil || request.Message == nil || request.Message.ID == "" || (update != nil && request.Message.TaskID == "") {
			yield(nil, a2a.ErrInvalidParams)
			return
		}
		copied := *request
		message := *request.Message
		copied.Message = &message
		copied.Tenant = c.endpoint.Tenant
		message.Metadata = maps.Clone(message.Metadata)
		delete(message.Metadata, URI)
		var version localVersion
		var changes []any
		if message.TaskID == "" {
			version = c.initial
		} else if update != nil {
			var err error
			version, err = localTools(update.Tools)
			if err != nil {
				yield(nil, err)
				return
			}
			deleted := map[string]bool{}
			for _, name := range update.Delete {
				if _, ok := version.handlers[name]; ok || name == "" || deleted[name] {
					yield(nil, a2a.ErrInvalidParams)
					return
				}
				deleted[name] = true
				changes = append(changes, map[string]any{"name": name, "deleted": true})
			}
		}
		for _, d := range version.catalog.definitions() {
			changes = append(changes, d)
		}
		if len(changes) > 0 {
			if message.Metadata == nil {
				message.Metadata = make(map[string]any)
			}
			message.Metadata[URI] = map[string]any{"tools": changes}
			if !slices.Contains(message.Extensions, URI) {
				message.Extensions = append(slices.Clone(message.Extensions), URI)
			}
		}
		inactive := make(chan struct{})
		stopSubmissions := func() {
			select {
			case <-inactive:
			default:
				close(inactive)
			}
		}
		var task a2a.TaskInfo
		var local *localTask
		for event, err := range c.official.SendStreamingMessage(c.serviceContext(ctx, true), &copied) {
			if err != nil {
				stopSubmissions()
				yield(nil, err)
				return
			}
			if initial, ok := event.(*a2a.Task); ok && task.TaskID == "" {
				task = initial.TaskInfo()
				if message.TaskID != "" && message.TaskID != task.TaskID {
					yield(nil, a2a.ErrInvalidParams)
					return
				}
				c.mu.Lock()
				local = c.tasks[task.TaskID]
				if local == nil {
					local = &localTask{map[string]localVersion{}, map[string]bool{}}
					c.tasks[task.TaskID] = local
				}
				if _, exists := local.versions[message.ID]; !exists && len(changes) > 0 {
					local.versions[message.ID] = version
				}
				c.mu.Unlock()
			}
			if eventState(event).Terminal() {
				c.mu.Lock()
				if c.tasks[task.TaskID] == local {
					delete(c.tasks, task.TaskID)
				}
				c.mu.Unlock()
				stopSubmissions()
			}
			calls, callsOnly := recognize(event, task)
			for _, call := range calls {
				c.mu.Lock()
				v, known := local.versions[call.DefinitionMessageID]
				seen := local.seen[call.CallID]
				if known {
					local.seen[call.CallID] = true
				}
				c.mu.Unlock()
				if !known {
					c.report(call, errors.New("unknown definition message"))
				} else if !seen {
					go c.handle(ctx, inactive, v, call, time.Now())
				}
			}
			if callsOnly {
				continue
			}
			if !yield(event, nil) {
				stopSubmissions()
				return
			}
		}
	}
}

// Only consume events consisting entirely of client calls. In mixed messages
// the application receives the original event, including other extensions.
func recognize(event a2a.Event, task a2a.TaskInfo) ([]Call, bool) {
	status, ok := event.(*a2a.TaskStatusUpdateEvent)
	if !ok || task.TaskID == "" || task.ContextID == "" || status.Status.State != a2a.TaskStateWorking ||
		status.TaskID != task.TaskID || status.ContextID != task.ContextID {
		return nil, false
	}
	msg := status.Status.Message
	if msg == nil || msg.Role != a2a.MessageRoleAgent || msg.TaskID != task.TaskID || msg.ContextID != task.ContextID ||
		!slices.Contains(msg.Extensions, URI) {
		return nil, false
	}
	var calls []Call
	for _, part := range msg.Parts {
		if part == nil || part.Data() == nil {
			continue
		}
		raw, err := json.Marshal(part.Data())
		if err != nil {
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil {
			continue
		}
		var call Call
		var kind string
		if json.Unmarshal(fields["type"], &kind) != nil || kind != "client_tool_call" ||
			json.Unmarshal(fields["definitionMessageId"], &call.DefinitionMessageID) != nil || call.DefinitionMessageID == "" ||
			json.Unmarshal(fields["callId"], &call.CallID) != nil || call.CallID == "" ||
			json.Unmarshal(fields["name"], &call.Name) != nil || call.Name == "" {
			continue
		}
		call.Arguments = fields["arguments"]
		if len(call.Arguments) == 0 || call.Arguments[0] != '{' {
			continue
		}
		call.TaskID, call.ContextID = task.TaskID, task.ContextID
		calls = append(calls, call)
	}
	return calls, len(calls) > 0 && len(calls) == len(msg.Parts)
}

func (c *Client) report(call Call, err error) {
	if c.options.OnError != nil {
		c.options.OnError(call, err)
	}
}

func (c *Client) handle(ctx context.Context, inactive <-chan struct{}, version localVersion, call Call, received time.Time) {
	registration, known := version.catalog.tools[call.Name]
	if !known {
		c.report(call, errors.New("unknown client tool"))
		return
	}
	tool := version.handlers[call.Name]
	var value json.RawMessage
	var err error
	switch {
	case !registration.validArguments(call.Arguments):
		err = &ToolError{"INVALID_ARGUMENTS", "Invalid client tool arguments."}
	case tool.Permit != nil && !tool.Permit(ctx, call):
		err = &ToolError{"DENIED", "Permission denied."}
	default:
		value, err = tool.Handle(ctx, call)
	}
	d := registration.definition
	if !d.callback() {
		if err != nil {
			c.report(call, safeFailure(err))
		}
		return
	}
	if err == nil && d.returnsResult() && !json.Valid(value) {
		err = &ToolError{"INVALID_RESULT", "Client tool did not return a JSON value."}
	}
	params := submission{CallID: call.CallID}
	if err != nil {
		f := safeFailure(err)
		params.Error, _ = json.Marshal(f.Code)
	} else if d.returnsResult() {
		params.Result = value
	} else {
		params.Result = json.RawMessage("null")
	}
	if err := c.submit(ctx, inactive, call.TaskID, params, received, d.TimeoutMS); err != nil {
		c.report(call, err)
	}
}

func safeFailure(err error) *ToolError {
	var public *ToolError
	if errors.As(err, &public) && public != nil && public.Code != "" {
		return public
	}
	return &ToolError{"EXECUTION_FAILED", "Client tool execution failed."}
}

func (c *Client) submit(ctx context.Context, inactive <-chan struct{}, taskID a2a.TaskID, params submission, received time.Time, timeout *int64) error {
	// Use a local bound for retries. The server may have a shorter deadline.
	deadline := time.Now().Add(30 * time.Second)
	if timeout != nil {
		deadline = minTime(deadline, received.Add(milliseconds(*timeout)))
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	body, id, err := c.resultRequest(taskID, []Submission{params})
	if err != nil {
		return err
	}
	var last error
	for attempt := range 3 {
		select {
		case <-inactive:
			return last
		default:
		}
		if attempt > 0 {
			timer := time.NewTimer(time.Duration(attempt) * 50 * time.Millisecond)
			select {
			case <-inactive:
				timer.Stop()
				return last
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		rejected, err := c.submitOnce(ctx, body, id, 1)
		if len(rejected) > 0 {
			return rejected[0]
		}
		last = err
		var rpcFailure *rpcError
		if last == nil || errors.As(last, &rpcFailure) || ctx.Err() != nil {
			return last
		}
	}
	return last
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func (c *Client) resultRequest(taskID a2a.TaskID, items []Submission) ([]byte, []byte, error) {
	if taskID == "" || len(items) == 0 {
		return nil, nil, a2a.ErrInvalidParams
	}
	id, _ := json.Marshal(a2a.NewMessageID())
	raw, err := json.Marshal(resultParams[Submission]{Tenant: c.endpoint.Tenant, TaskID: taskID, Results: items})
	if err != nil {
		return nil, nil, err
	}
	body, err := json.Marshal(rpcRequest{"2.0", id, SubmitMethod, raw})
	return body, id, err
}

// SubmitResults posts outcomes for one task once and returns zero-based rejection indexes and reasons.
func (c *Client) SubmitResults(ctx context.Context, taskID a2a.TaskID, items []Submission) ([]Rejection, error) {
	body, id, err := c.resultRequest(taskID, items)
	if err != nil {
		return nil, err
	}
	return c.submitOnce(ctx, body, id, len(items))
}

func (c *Client) submitOnce(ctx context.Context, body, id []byte, count int) ([]Rejection, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header = c.options.Headers.Clone()
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set(a2a.SvcParamVersion, string(a2a.Version))
	req.Header.Add(a2a.SvcParamExtensions, URI)
	r, err := c.options.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRPCBody+1))
	if err != nil {
		return nil, err
	}
	var reply rpcResponse
	if len(data) <= maxRPCBody && json.Unmarshal(data, &reply) == nil && reply.JSONRPC == "2.0" && bytes.Equal(reply.ID, id) {
		if reply.Error != nil {
			return nil, reply.Error
		}
		var ack struct {
			Rejected []struct {
				Index  *int
				Reason string
			}
		}
		if r.StatusCode >= 200 && r.StatusCode < 300 && json.Unmarshal(reply.Result, &ack) == nil && ack.Rejected != nil {
			rejected := make([]Rejection, 0, len(ack.Rejected))
			prev := -1
			for _, item := range ack.Rejected {
				if item.Index == nil {
					return nil, errors.New("missing rejection index")
				}
				i := *item.Index
				if item.Reason != "invalid" && item.Reason != "unavailable" {
					return nil, errors.New("invalid rejection reason")
				}
				if i <= prev || i >= count {
					return nil, errors.New("invalid rejection index")
				}
				rejected = append(rejected, Rejection{i, item.Reason})
				prev = i
			}
			return rejected, nil
		}
	}
	if r.StatusCode >= 400 && r.StatusCode < 500 && r.StatusCode != http.StatusRequestTimeout && r.StatusCode != http.StatusTooManyRequests {
		return nil, &rpcError{r.StatusCode, "Client tool submission rejected."}
	}
	return nil, errors.New("invalid client tool acknowledgement")
}
