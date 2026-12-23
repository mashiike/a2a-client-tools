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
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
)

// Call carries a validated invocation to the local permission check and handler.
type Call struct {
	TaskID    a2a.TaskID
	ContextID string
	CallID    string
	Name      string
	Arguments json.RawMessage
}

// ToolError supplies an intentionally public failure code and message.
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

type Client struct {
	official *a2aclient.Client
	endpoint a2a.AgentInterface
	options  ClientOptions
	catalog  catalog
	tools    map[string]Tool
}

// NewClient binds the local tools to one selected A2A 1.0 JSON-RPC interface.
// Select the interface from an Agent Card that advertises this extension.
func NewClient(ctx context.Context, endpoint *a2a.AgentInterface, tools []Tool, opts ClientOptions) (*Client, error) {
	if endpoint == nil || endpoint.ProtocolBinding != a2a.TransportProtocolJSONRPC || endpoint.ProtocolVersion != a2a.Version {
		return nil, errors.New("client tools requires an A2A 1.0 JSON-RPC interface")
	}
	definitions := make([]Definition, 0, len(tools))
	handlers := make(map[string]Tool, len(tools))
	for _, tool := range tools {
		if tool.Handle == nil {
			return nil, fmt.Errorf("client tool %q requires a handler", tool.Definition.Name)
		}
		definitions = append(definitions, tool.Definition)
		handlers[tool.Definition.Name] = tool
	}
	catalog, err := compileCatalog(definitions)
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
	return &Client{official: official, endpoint: selected, options: opts, catalog: catalog, tools: handlers}, nil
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

// SendStreamingMessage offers the registry on a task-creating message. It
// handles recognizable invocations asynchronously and yields ordinary events.
func (c *Client) SendStreamingMessage(ctx context.Context, request *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if request == nil || request.Message == nil {
			yield(nil, a2a.ErrInvalidParams)
			return
		}
		offer := request.Message.TaskID == ""
		copied := *request
		message := *request.Message
		copied.Message = &message
		copied.Tenant = c.endpoint.Tenant
		message.Metadata = maps.Clone(message.Metadata)
		if offer {
			if message.Metadata == nil {
				message.Metadata = make(map[string]any)
			}
			message.Metadata[URI] = map[string]any{"tools": c.catalog.definitions()}
			message.Extensions = slices.Clone(message.Extensions)
			if !slices.Contains(message.Extensions, URI) {
				message.Extensions = append(message.Extensions, URI)
			}
		} else {
			delete(message.Metadata, URI)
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
		seen := make(map[string]bool)
		for event, err := range c.official.SendStreamingMessage(c.serviceContext(ctx, offer), &copied) {
			if err != nil {
				stopSubmissions()
				yield(nil, err)
				return
			}
			if initial, ok := event.(*a2a.Task); ok && task.TaskID == "" {
				task = initial.TaskInfo()
			}
			if eventState(event).Terminal() {
				stopSubmissions()
			}
			if call, ok := recognize(event, task); offer && ok {
				if !seen[call.CallID] {
					seen[call.CallID] = true
					go c.handle(ctx, inactive, call, time.Now())
				}
				continue
			}
			if !yield(event, nil) {
				stopSubmissions()
				return
			}
		}
	}
}

func recognize(event a2a.Event, task a2a.TaskInfo) (Call, bool) {
	status, ok := event.(*a2a.TaskStatusUpdateEvent)
	if !ok || task.TaskID == "" || task.ContextID == "" || status.Status.State != a2a.TaskStateWorking ||
		status.TaskID != task.TaskID || status.ContextID != task.ContextID {
		return Call{}, false
	}
	msg := status.Status.Message
	if msg == nil || msg.Role != a2a.MessageRoleAgent || msg.TaskID != task.TaskID || msg.ContextID != task.ContextID ||
		!slices.Contains(msg.Extensions, URI) || len(msg.Parts) != 1 || msg.Parts[0] == nil {
		return Call{}, false
	}
	raw, err := json.Marshal(msg.Parts[0].Data())
	if err != nil {
		return Call{}, false
	}
	var wire invocation
	if json.Unmarshal(raw, &wire) != nil || wire.Type != "client_tool_call" || wire.CallID == "" || wire.Name == "" {
		return Call{}, false
	}
	return Call{task.TaskID, task.ContextID, wire.CallID, wire.Name, wire.Arguments}, true
}

func (c *Client) report(call Call, err error) {
	if c.options.OnError != nil {
		c.options.OnError(call, err)
	}
}

func (c *Client) handle(ctx context.Context, inactive <-chan struct{}, call Call, received time.Time) {
	registration, known := c.catalog.tools[call.Name]
	if !known {
		c.report(call, errors.New("unknown client tool"))
		return
	}
	tool := c.tools[call.Name]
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
	params := submission{Tenant: c.endpoint.Tenant, TaskID: call.TaskID, CallID: call.CallID, Status: "completed"}
	if err != nil {
		f := safeFailure(err)
		params.Status = "failed"
		params.Error, _ = json.Marshal(failure{f.Code, f.Message})
	} else if d.returnsResult() {
		params.Result = value
	}
	if err := c.submit(ctx, inactive, params, received, d.TimeoutMS); err != nil {
		c.report(call, err)
	}
}

func safeFailure(err error) *ToolError {
	var public *ToolError
	if errors.As(err, &public) && public != nil && public.Code != "" && public.Message != "" {
		return public
	}
	return &ToolError{"EXECUTION_FAILED", "Client tool execution failed."}
}

func (c *Client) submit(ctx context.Context, inactive <-chan struct{}, params submission, received time.Time, timeout *int64) error {
	// Use a local bound for retries. The server may have a shorter deadline.
	deadline := time.Now().Add(30 * time.Second)
	if timeout != nil {
		deadline = minTime(deadline, received.Add(milliseconds(*timeout)))
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	id, _ := json.Marshal(a2a.NewMessageID())
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	body, err := json.Marshal(rpcRequest{"2.0", id, SubmitMethod, raw})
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
		last = c.submitOnce(ctx, body, id)
		var rejected *rpcError
		if last == nil || errors.As(last, &rejected) || ctx.Err() != nil {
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

func (c *Client) submitOnce(ctx context.Context, body, id []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint.URL, bytes.NewReader(body))
	if err != nil {
		return err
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
		return err
	}
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRPCBody+1))
	if err != nil {
		return err
	}
	var reply rpcResponse
	if len(data) <= maxRPCBody && json.Unmarshal(data, &reply) == nil && reply.JSONRPC == "2.0" && bytes.Equal(reply.ID, id) {
		if reply.Error != nil {
			return reply.Error
		}
		var result map[string]json.RawMessage
		if json.Unmarshal(reply.Result, &result) == nil && result != nil && len(result) == 0 {
			return nil
		}
	}
	if r.StatusCode >= 400 && r.StatusCode < 500 && r.StatusCode != http.StatusRequestTimeout && r.StatusCode != http.StatusTooManyRequests {
		return &rpcError{r.StatusCode, "Client tool submission rejected."}
	}
	return errors.New("invalid client tool acknowledgement")
}
