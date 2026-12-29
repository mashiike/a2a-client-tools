package clienttools

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"iter"
	"math"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

// AuthorizeResult applies the host's task authorization policy to a callback.
// The HTTP router must also be mounted behind the host's authentication.
type AuthorizeResult func(*http.Request, string, a2a.TaskID) error

type ServerOption func(*Server)

// WithResultAuthorization sets the authorization policy for callbacks. The
// default rejects submissions until the host supplies a policy.
func WithResultAuthorization(authorize AuthorizeResult) ServerOption {
	return func(s *Server) { s.authorize = authorize }
}

// WithDeadlines sets the default and maximum callback durations. A nonpositive
// value leaves that setting at its default.
func WithDeadlines(defaultTimeout, maximum time.Duration) ServerOption {
	return func(s *Server) {
		if defaultTimeout > 0 {
			s.defaultTimeout = defaultTimeout
		}
		if maximum > 0 {
			s.maxTimeout = maximum
		}
	}
}

type Server struct {
	mu             sync.Mutex
	tasks          map[taskKey]*taskScope
	authorize      AuthorizeResult
	defaultTimeout time.Duration
	maxTimeout     time.Duration
}

func New(options ...ServerOption) *Server {
	s := &Server{tasks: make(map[taskKey]*taskScope), defaultTimeout: 30 * time.Second, maxTimeout: 5 * time.Minute}
	for _, option := range options {
		option(s)
	}
	return s
}

type taskKey struct {
	tenant string
	id     a2a.TaskID
}

type taskScope struct {
	mu        sync.Mutex
	catalog   catalog
	applied   map[string]bool
	calls     map[string]*callState
	changed   chan struct{}
	started   bool
	finishing bool
	closed    bool
}

type callState struct {
	definition Definition
	done       chan struct{}
	timer      *time.Timer
	deadline   time.Time
	applied    *submission
	result     Result
}

func (t *taskScope) notify() {
	close(t.changed)
	t.changed = make(chan struct{})
}

func (t *taskScope) settle(call *callState, result Result) {
	if call.timer != nil {
		call.timer.Stop()
	}
	call.result = result
	close(call.done)
	t.notify()
}

func (t *taskScope) expire(call *callState) {
	t.settle(call, Result{Status: "timeout", Error: "Tool execution deadline exceeded."})
}

func (s *Server) task(key taskKey) *taskScope {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tasks[key]
}

func (s *Server) closeTask(key taskKey, target *taskScope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if target == nil || s.tasks[key] != target {
		return
	}
	target.mu.Lock()
	defer target.mu.Unlock()
	target.closed = true
	for _, call := range target.calls {
		if call.timer != nil {
			call.timer.Stop()
		}
	}
	target.notify()
	delete(s.tasks, key)
}

// CloseTask retires the client tool catalog and releases outstanding waits.
func (s *Server) CloseTask(tenant string, taskID a2a.TaskID) {
	key := taskKey{tenant, taskID}
	s.closeTask(key, s.task(key))
}

type admittedKey struct{}

// HandlerOption installs admission validation and extension activation on the
// official A2A handler. Place it after the host's authentication interceptors.
func (s *Server) HandlerOption() a2asrv.RequestHandlerOption {
	return a2asrv.WithCallInterceptors(admission{})
}

type admission struct {
	a2asrv.PassthroughCallInterceptor
}

func (admission) Before(ctx context.Context, callCtx *a2asrv.CallContext, req *a2asrv.Request) (context.Context, any, error) {
	send, ok := req.Payload.(*a2a.SendMessageRequest)
	if !ok || send == nil || !callCtx.Extensions().Requested(Extension()) {
		return ctx, nil, nil
	}
	if send.Message != nil {
		definitions, err := parseDelta(send.Message)
		if err != nil {
			return ctx, nil, a2a.NewError(a2a.ErrInvalidParams, "Invalid client tool catalog.")
		}
		ctx = context.WithValue(ctx, admittedKey{}, definitions)
	}
	callCtx.Extensions().Activate(Extension())
	if active, ok := ctx.Value(activationKey{}).(*atomic.Bool); ok {
		active.Store(true)
	}
	return ctx, nil, nil
}

// WrapExecutor attaches a task-scoped Session to Execute's context. Its event
// sink serializes application events and tool invocations on the same iterator.
func (s *Server) WrapExecutor(next a2asrv.AgentExecutor) a2asrv.AgentExecutor {
	return &wrappedExecutor{server: s, next: next}
}

type wrappedExecutor struct {
	server *Server
	next   a2asrv.AgentExecutor
}

type sessionKey struct{}

var ErrStreamStopped = errors.New("client tools: execution iterator stopped")
var ErrTaskClosed = errors.New("client tools: task closed")

// Session exposes the catalog and event sink only during the current execution.
type Session struct {
	inactive bool
	mu       sync.Mutex
	server   *Server
	scope    *taskScope
	info     a2a.TaskInfo
	emit     func(a2a.Event, error) bool
	stopped  chan struct{}
}

// FromContext returns the Session installed by WrapExecutor.
func FromContext(ctx context.Context) *Session {
	session, _ := ctx.Value(sessionKey{}).(*Session)
	return session
}

func (e *wrappedExecutor) Execute(ctx context.Context, exec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		key := taskKey{exec.Tenant, exec.TaskID}
		scope := e.server.task(key)
		active := false
		if exec.Message != nil {
			delta, admitted := ctx.Value(admittedKey{}).(catalog)
			active = admitted || requestedInExecution(exec)
			if !admitted && active {
				var err error
				delta, err = parseDelta(exec.Message)
				if err != nil {
					yield(nil, a2a.ErrInvalidParams)
					return
				}
			}
			if scope == nil && exec.StoredTask == nil && exec.Message.TaskID == "" {
				e.server.mu.Lock()
				scope = e.server.tasks[key]
				if scope == nil {
					scope = &taskScope{calls: make(map[string]*callState), changed: make(chan struct{})}
					e.server.tasks[key] = scope
				}
				e.server.mu.Unlock()
			}
			if scope != nil {
				scope.apply(exec.Message.ID, delta)
			}
		}
		session := &Session{inactive: !active, server: e.server, scope: scope, info: exec.TaskInfo(), emit: yield, stopped: make(chan struct{})}
		defer func() {
			session.mu.Lock()
			session.stop()
			session.mu.Unlock()
			if scope != nil {
				scope.mu.Lock()
				started := scope.started
				scope.mu.Unlock()
				if !started {
					e.server.closeTask(key, scope)
				}
			}
		}()
		run := e.next.Execute(context.WithValue(ctx, sessionKey{}, session), exec)
		run(func(event a2a.Event, err error) bool {
			session.mu.Lock()
			defer session.mu.Unlock()
			if session.emit == nil {
				return false
			}
			state := eventState(event)
			if scope != nil && state.Terminal() {
				if state == a2a.TaskStateCompleted && !scope.waitBlocking(ctx) {
					session.stop()
					return false
				}
				e.server.closeTask(key, scope)
			}
			continued := session.emit(event, err)
			if task, ok := event.(*a2a.Task); ok && scope != nil && task.TaskInfo() == session.info {
				scope.mu.Lock()
				scope.started = true
				scope.mu.Unlock()
			}
			if !continued || state.Terminal() || err != nil {
				session.stop()
			}
			return continued
		})
	}
}

func requestedInExecution(exec *a2asrv.ExecutorContext) bool {
	if exec.ServiceParams == nil {
		return false
	}
	values, _ := exec.ServiceParams.Get(a2a.SvcParamExtensions)
	return hasExtension(values)
}

func (e *wrappedExecutor) Cancel(ctx context.Context, exec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		for event, err := range e.next.Cancel(ctx, exec) {
			if err == nil && eventState(event).Terminal() {
				e.server.CloseTask(exec.Tenant, exec.TaskID)
			}
			if !yield(event, err) {
				return
			}
		}
	}
}

func (e *wrappedExecutor) Cleanup(ctx context.Context, exec *a2asrv.ExecutorContext, result a2a.SendMessageResult, err error) {
	if task, ok := result.(*a2a.Task); ok && task.Status.State.Terminal() {
		e.server.CloseTask(exec.Tenant, exec.TaskID)
	}
	if cleaner, ok := e.next.(a2asrv.AgentExecutionCleaner); ok {
		cleaner.Cleanup(ctx, exec, result, err)
	}
}

func eventState(event a2a.Event) a2a.TaskState {
	switch event := event.(type) {
	case *a2a.Task:
		return event.Status.State
	case *a2a.TaskStatusUpdateEvent:
		return event.Status.State
	default:
		return ""
	}
}

func (s *Session) stop() {
	if s.emit != nil {
		s.emit = nil
		close(s.stopped)
	}
}

func (t *taskScope) waitBlocking(ctx context.Context) bool {
	for {
		t.mu.Lock()
		t.finishing = true
		var pending bool
		for _, call := range t.calls {
			if call.definition.blocking() && call.result.Status == "pending" {
				pending = true
				break
			}
		}
		changed, closed := t.changed, t.closed
		t.mu.Unlock()
		if !pending || closed {
			return !closed
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.mu.Lock()
			t.finishing = false
			t.mu.Unlock()
			return false
		}
	}
}

// apply publishes one validated message as a single copy-on-write change.
func (t *taskScope) apply(id string, delta catalog) {
	if len(delta.tools)+len(delta.deleted) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.finishing || t.applied[id] {
		return
	}
	if t.applied == nil {
		t.applied = make(map[string]bool)
	}
	t.applied[id] = true
	next := catalog{tools: make(map[string]registered)}
	for _, name := range t.catalog.names {
		if !delta.deleted[name] {
			next.names = append(next.names, name)
			next.tools[name] = t.catalog.tools[name]
		}
	}
	for _, name := range delta.names {
		if _, exists := next.tools[name]; !exists {
			next.names = append(next.names, name)
		}
		tool := delta.tools[name]
		tool.definition.DefinitionMessageID = id
		next.tools[name] = tool
	}
	t.catalog = next
}

// Snapshot pins definitions while using the session's live event sink.
type Snapshot struct {
	session *Session
	catalog catalog
}

func (s *Session) Tools() Snapshot {
	if s == nil || s.scope == nil || s.inactive {
		return Snapshot{}
	}
	s.scope.mu.Lock()
	defer s.scope.mu.Unlock()
	if s.scope.closed {
		return Snapshot{}
	}
	return Snapshot{s, s.scope.catalog}
}

func (s *Session) Definitions() []Definition    { return s.Tools().Definitions() }
func (snap Snapshot) Definitions() []Definition { return snap.catalog.definitions() }
func (s *Session) Invoke(ctx context.Context, name string, args json.RawMessage) (Result, error) {
	return s.Tools().Invoke(ctx, name, args)
}
func (snap Snapshot) Invoke(ctx context.Context, name string, args json.RawMessage) (Result, error) {
	s := snap.session
	if s == nil || s.scope == nil {
		return failed("Client tool is not registered."), nil
	}
	t := s.scope
	tool, exists := snap.catalog.tools[name]
	if !exists {
		return failed("Client tool is not registered."), nil
	}
	if !tool.validArguments(args) {
		return failed("Invalid client tool arguments."), nil
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	s.mu.Lock()
	if s.emit == nil {
		s.mu.Unlock()
		return Result{}, ErrStreamStopped
	}
	t.mu.Lock()
	if !t.started || t.closed || t.finishing {
		t.mu.Unlock()
		s.mu.Unlock()
		return failed("Client tool dispatch failed."), nil
	}
	id := a2a.NewMessageID()
	d := tool.definition
	var call *callState
	if d.callback() {
		call = &callState{definition: d, done: make(chan struct{}), result: Result{Status: "pending"}}
		deadline := s.server.defaultTimeout
		if d.TimeoutMS != nil {
			deadline = milliseconds(*d.TimeoutMS)
		}
		deadline = min(deadline, s.server.maxTimeout)
		call.deadline = time.Now().Add(deadline)
		t.calls[id] = call
		call.timer = time.AfterFunc(deadline, func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if !t.closed && call.result.Status == "pending" {
				t.expire(call)
			}
		})
	}
	t.mu.Unlock()
	message := a2a.NewMessageForTask(a2a.MessageRoleAgent, taskInfo{s.info}, a2a.NewDataPart(invocation{
		Type: "client_tool_call", DefinitionMessageID: d.DefinitionMessageID, Name: name, CallID: id, Arguments: bytes.Clone(args),
	}))
	message.Extensions = []string{URI}
	continued := s.emit(a2a.NewStatusUpdateEvent(taskInfo{s.info}, a2a.TaskStateWorking, message), nil)
	if !continued {
		s.stop()
	}
	s.mu.Unlock()
	if !continued {
		return Result{}, ErrStreamStopped
	}
	switch {
	case call == nil:
		return Result{Status: "dispatched"}, nil
	case d.ExecutionMode == ModeAsync:
		return Result{Status: "pending", CallID: id}, nil
	default:
		return s.wait(ctx, call)
	}
}

func (s *Session) wait(ctx context.Context, call *callState) (Result, error) {
	for {
		s.scope.mu.Lock()
		result, changed, closed := call.result, s.scope.changed, s.scope.closed
		s.scope.mu.Unlock()
		if result.Status != "pending" {
			result.Value = bytes.Clone(result.Value)
			return result, nil
		}
		if closed {
			return Result{}, ErrTaskClosed
		}
		select {
		case <-call.done:
		case <-changed:
		case <-s.stopped:
			return Result{}, ErrStreamStopped
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
}

func milliseconds(ms int64) time.Duration {
	return time.Duration(min(ms, math.MaxInt64/int64(time.Millisecond))) * time.Millisecond
}

type taskInfo struct{ info a2a.TaskInfo }

func (t taskInfo) TaskInfo() a2a.TaskInfo { return t.info }

// The default A2A task store encodes data parts through gob.
func init() { gob.Register(invocation{}) }

type invocation struct {
	DefinitionMessageID string          `json:"definitionMessageId"`
	Type                string          `json:"type"`
	Name                string          `json:"name"`
	CallID              string          `json:"callId"`
	Arguments           json.RawMessage `json:"arguments"`
}
