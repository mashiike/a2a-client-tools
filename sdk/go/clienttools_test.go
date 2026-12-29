package clienttools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

func probe() Definition {
	return Definition{
		Name: "probe", Description: "Return a value.", ExecutionMode: ModeAsync,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"value":{}},"required":["value"]}`),
	}
}

var args = json.RawMessage(`{"value":{"n":7}}`)

func withSession(t *testing.T, definitions []Definition, verify func(*Session)) {
	t.Helper()
	compiled, err := compileCatalog(definitions)
	if err != nil {
		t.Fatal(err)
	}
	server := New()
	scope := &taskScope{catalog: compiled, calls: make(map[string]*callState), changed: make(chan struct{}), started: true}
	session := &Session{server: server, scope: scope, info: a2a.TaskInfo{TaskID: "task", ContextID: "context"}, stopped: make(chan struct{})}
	server.tasks[taskKey{id: "task"}] = scope
	defer server.CloseTask("", "task")
	verify(session)
}

func TestEarlyCallbackAndAwaitSnapshots(t *testing.T) {
	withSession(t, []Definition{probe()}, func(s *Session) {
		var calls []invocation
		s.emit = func(event a2a.Event, _ error) bool {
			wire := event.(*a2a.TaskStatusUpdateEvent).Status.Message.Parts[0].Data().(invocation)
			calls = append(calls, wire)
			if len(calls) == 2 {
				if err := s.scope.submit(submission{CallID: wire.CallID, Result: json.RawMessage("null")}); err != nil {
					t.Fatal(err)
				}
			}
			return true
		}
		ctx := context.Background()
		a, err := s.Invoke(ctx, "probe", args)
		if err != nil || a.Status != "pending" || a.CallID == "" {
			t.Fatalf("first dispatch: %+v, %v", a, err)
		}
		b, err := s.Invoke(ctx, "probe", args)
		if err != nil || b.Status != "pending" || b.CallID == "" || a.CallID == b.CallID {
			t.Fatalf("second dispatch: %+v, %v", b, err)
		}
		snapshot, err := s.AwaitToolCalls(ctx, AwaitRequest{CallIDs: []string{a.CallID, b.CallID}, Mode: "any"})
		if err != nil || len(snapshot.Results) != 2 || snapshot.Results[0].CallID != a.CallID ||
			snapshot.Results[0].Status != "pending" || snapshot.Results[1].CallID != b.CallID ||
			snapshot.Results[1].Status != "completed" || string(snapshot.Results[1].Value) != "null" {
			t.Fatalf("snapshot: %+v, %v", snapshot, err)
		}
		var zero int64
		snapshot, err = s.AwaitToolCalls(ctx, AwaitRequest{CallIDs: []string{a.CallID, b.CallID}, TimeoutMS: &zero})
		if err != nil || snapshot.Results[0].Status != "pending" {
			t.Fatalf("zero wait: %+v, %v", snapshot, err)
		}

		submitted := submission{CallID: a.CallID, Error: json.RawMessage(`"DENIED"`)}
		if err := s.scope.submit(submitted); err != nil {
			t.Fatal(err)
		}
		if err := s.scope.submit(submitted); err != nil {
			t.Fatalf("identical retry: %v", err)
		}
		submitted.Error = json.RawMessage(`"OTHER"`)
		if err := s.scope.submit(submitted); err == nil {
			t.Fatal("conflicting outcome accepted")
		}
		for range 2 {
			snapshot, err := s.AwaitToolCalls(ctx, AwaitRequest{CallIDs: []string{a.CallID, b.CallID}})
			if err != nil || snapshot.Results[0].Status != "failed" || snapshot.Results[1].Status != "completed" {
				t.Fatalf("repeated snapshot: %+v, %v", snapshot, err)
			}
		}
		invalid, err := s.AwaitToolCalls(ctx, AwaitRequest{CallIDs: []string{a.CallID, "unknown"}})
		if err != nil || invalid.Status != "failed" || len(invalid.Results) != 0 {
			t.Fatalf("invalid group: %+v, %v", invalid, err)
		}
	})
}

func TestWaitCancellationAndTaskClose(t *testing.T) {
	withSession(t, []Definition{probe()}, func(s *Session) {
		s.emit = func(a2a.Event, error) bool { return true }
		process := func(ctx context.Context, id string) <-chan error {
			done := make(chan error, 1)
			go func() {
				_, err := s.AwaitToolCalls(ctx, AwaitRequest{CallIDs: []string{id}})
				done <- err
			}()
			return done
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		call, err := s.Invoke(ctx, "probe", args)
		if err != nil {
			t.Fatal(err)
		}
		firstCtx, stopFirst := context.WithCancel(ctx)
		first, second := process(firstCtx, call.CallID), process(ctx, call.CallID)
		stopFirst()
		if err := <-first; !errors.Is(err, context.Canceled) {
			t.Fatalf("first waiter: %v", err)
		}
		if err := s.scope.submit(submission{CallID: call.CallID, Result: json.RawMessage("7")}); err != nil {
			t.Fatal(err)
		}
		if err := <-second; err != nil {
			t.Fatalf("second waiter: %v", err)
		}
		other, err := s.Invoke(ctx, "probe", args)
		if err != nil {
			t.Fatal(err)
		}
		waiter := process(ctx, other.CallID)
		s.server.CloseTask("", s.info.TaskID)
		if err := <-waiter; !errors.Is(err, ErrTaskClosed) {
			t.Fatalf("closed waiter: %v", err)
		}
		if len(s.Definitions()) != 0 {
			t.Fatal("closed task exposed its catalog")
		}
	})
}

func TestTaskCatalogSurvivesInactiveFollowUp(t *testing.T) {
	for _, defs := range [][]Definition{nil, {probe()}} {
		server := New()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		compiled, err := compileCatalog(defs)
		if err != nil {
			t.Fatal(err)
		}
		ctx = context.WithValue(ctx, admittedKey{}, compiled)
		var names []string
		executor := server.WrapExecutor(a2asrv.AgentExecutorFunc(func(ctx context.Context, exec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
			return func(yield func(a2a.Event, error) bool) {
				names = nil
				for _, tool := range FromContext(ctx).Definitions() {
					names = append(names, tool.Name)
				}
				if exec.StoredTask == nil {
					yield(a2a.NewSubmittedTask(exec, exec.Message), nil)
				}
				yield(a2a.NewStatusUpdateEvent(exec, a2a.TaskStateInputRequired, nil), nil)
			}
		}))
		exec := &a2asrv.ExecutorContext{TaskID: "task", ContextID: "context", Message: a2a.NewMessage(a2a.MessageRoleUser)}
		var task *a2a.Task
		for event, err := range executor.Execute(ctx, exec) {
			if err != nil {
				t.Fatal(err)
			}
			if initial, ok := event.(*a2a.Task); ok {
				task = initial
			}
		}
		if len(names) != len(defs) || task == nil {
			t.Fatalf("initial catalog: %v", names)
		}
		followUp := *exec
		followUp.StoredTask = task
		followUp.Message = a2a.NewMessageForTask(a2a.MessageRoleUser, exec)
		followUp.Message.Extensions = []string{URI}
		followUp.Message.Metadata = map[string]any{URI: map[string]any{"tools": "invalid"}}
		for _, err := range executor.Execute(context.Background(), &followUp) {
			if err != nil {
				t.Fatal(err)
			}
		}
		if len(names) != 0 || len(server.task(taskKey{id: exec.TaskID}).catalog.names) != len(defs) {
			t.Fatalf("changed catalog: %v", names)
		}
		cancel()
		server.CloseTask("", exec.TaskID)
	}
}

func TestDispatchFailureAndIteratorStop(t *testing.T) {
	withSession(t, []Definition{probe()}, func(s *Session) {
		ctx := context.Background()
		s.emit = func(a2a.Event, error) bool {
			t.Fatal("invalid arguments dispatched")
			return false
		}
		result, err := s.Invoke(ctx, "probe", json.RawMessage(`{}`))
		if err != nil || result.Status != "failed" || result.CallID != "" {
			t.Fatalf("invalid dispatch: %+v, %v", result, err)
		}
		s.emit = func(a2a.Event, error) bool { return false }
		for range 2 {
			out, err := s.Invoke(ctx, "probe", args)
			if !errors.Is(err, ErrStreamStopped) || out.CallID != "" {
				t.Fatalf("stopped iterator: %+v, %v", out, err)
			}
		}
	})
}

func TestHTTPRetryReplayAndTenant(t *testing.T) {
	var handlers, attempts atomic.Int32
	var mu sync.Mutex
	var bodies [][]byte
	server := New(
		WithResultAuthorization(func(r *http.Request, tenant string, taskID a2a.TaskID) error {
			if tenant != "tenant" || r.Header.Get("Authorization") != "test-credential" || taskID == "" {
				return errors.New("unauthorized")
			}
			return nil
		}),
	)
	keepOpen := make(chan struct{})
	executor := server.WrapExecutor(a2asrv.AgentExecutorFunc(func(ctx context.Context, exec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
		return func(yield func(a2a.Event, error) bool) {
			if !yield(a2a.NewSubmittedTask(exec, exec.Message), nil) {
				return
			}
			if exec.Tenant != "tenant" {
				yield(nil, fmt.Errorf("unexpected tenant %q", exec.Tenant))
				return
			}
			session := FromContext(ctx)
			yield(a2a.NewStatusUpdateEvent(exec, a2a.TaskStateWorking,
				a2a.NewMessageForTask(a2a.MessageRoleAgent, exec, a2a.NewTextPart("working"))), nil)
			dispatched, err := session.Invoke(ctx, "probe", args)
			if err != nil {
				yield(nil, err)
				return
			}
			session.scope.mu.Lock()
			call := session.scope.calls[dispatched.CallID]
			session.scope.mu.Unlock()
			replay := a2a.NewMessageForTask(a2a.MessageRoleAgent, exec, a2a.NewDataPart(invocation{
				Type: "client_tool_call", DefinitionMessageID: exec.Message.ID, CallID: dispatched.CallID, Name: "probe", Arguments: args,
			}))
			replay.Extensions = []string{URI}
			yield(a2a.NewStatusUpdateEvent(exec, a2a.TaskStateWorking, replay), nil)
			select {
			case <-keepOpen:
			case <-ctx.Done():
				return
			}
			result, err := session.wait(ctx, call)
			if err != nil || result.Status != "completed" || string(result.Value) != "7" {
				yield(nil, fmt.Errorf("unexpected tool result %+v, %v", result, err))
				return
			}
			yield(a2a.NewStatusUpdateEvent(exec, a2a.TaskStateCompleted, nil), nil)
		}
	}))
	official := a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(executor, server.HandlerOption()))
	router := server.WrapHandler(official)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/json" {
			router.ServeHTTP(w, r)
			return
		}
		var buf bytes.Buffer
		if _, err := buf.ReadFrom(r.Body); err != nil {
			t.Error(err)
		}
		mu.Lock()
		bodies = append(bodies, bytes.Clone(buf.Bytes()))
		mu.Unlock()
		r.Body = io.NopCloser(&buf)
		if attempts.Add(1) == 1 {
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, r)
			if recorder.Code != 200 {
				t.Errorf("first submission HTTP %d", recorder.Code)
			}
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		router.ServeHTTP(w, r)
		close(keepOpen)
	}))
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	endpoint := a2a.NewAgentInterface(httpServer.URL, a2a.TransportProtocolJSONRPC)
	endpoint.Tenant = "tenant"
	c, err := NewClient(ctx, endpoint, []Tool{{
		Definition: probe(),
		Handle: func(context.Context, Call) (json.RawMessage, error) {
			handlers.Add(1)
			return json.RawMessage("7"), nil
		},
	}}, ClientOptions{Headers: http.Header{"Authorization": {"test-credential"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var states []a2a.TaskState
	for event, err := range c.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("test"))}) {
		if err != nil {
			t.Fatal(err)
		}
		states = append(states, eventState(event))
	}
	if !slices.Equal(states, []a2a.TaskState{a2a.TaskStateSubmitted, a2a.TaskStateWorking, a2a.TaskStateCompleted}) || handlers.Load() != 1 || attempts.Load() != 2 {
		t.Fatalf("states %v, handlers %d, requests %d", states, handlers.Load(), attempts.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if !bytes.Equal(bodies[0], bodies[1]) {
		t.Fatalf("retry changed JSON-RPC submission: %q and %q", bodies[0], bodies[1])
	}
}

func TestCatalogRejectsInvalidSchemaAndModes(t *testing.T) {
	for _, tools := range []string{
		`[{"name":"x","description":"","inputSchema":{},"executionMode":null}]`,
		`[{"name":"x","description":"","inputSchema":{},"executionMode":""}]`,
		`[{"name":"x","description":"","inputSchema":{},"executionMode":"ASYNC"}]`,
		`[{"name":"x","description":"","inputSchema":{},"executionMode":false}]`,
		`[{"name":"x","description":"","inputSchema":{"type":7}}]`,
		`[{"name":"x","description":"","inputSchema":{"$defs":{"unused":{"$ref":"https://example.invalid/schema"}}}}]`,
		`[{"name":"x","description":"","inputSchema":{}},{"name":"x","description":"","inputSchema":{}}]`,
	} {
		message := &a2a.Message{ID: "valid-id", Extensions: []string{URI}, Metadata: map[string]any{URI: map[string]any{"tools": json.RawMessage(tools)}}}
		if _, err := parseDelta(message); err == nil {
			t.Fatalf("accepted invalid catalog: %s", tools)
		}
	}
	_, err := compileDefinition(Definition{Name: "valid", InputSchema: json.RawMessage(`{"type":"object","properties":{"$ref":{"$ref":"#/$defs/x"}},"$defs":{"x":{"type":"number"}}}`)})
	if err != nil {
		t.Fatalf("local reference was rejected: %v", err)
	}
}

func TestBlockingInvocationsSettleIndependently(t *testing.T) {
	d := probe()
	d.ExecutionMode = ""
	withSession(t, []Definition{d}, func(s *Session) {
		events := make(chan invocation, 2)
		s.emit = func(event a2a.Event, _ error) bool {
			events <- event.(*a2a.TaskStatusUpdateEvent).Status.Message.Parts[0].Data().(invocation)
			return true
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		wait := func(args json.RawMessage) <-chan Result {
			done := make(chan Result, 1)
			go func() {
				result, err := s.Invoke(ctx, d.Name, args)
				if err != nil {
					t.Error(err)
				}
				done <- result
			}()
			return done
		}
		a := wait(json.RawMessage(`{"value":"a"}`))
		first := <-events
		b := wait(json.RawMessage(`{"value":"b"}`))
		second := <-events
		if err := s.scope.submit(submission{CallID: second.CallID}); err == nil {
			t.Fatal("submission with absent required result settled call")
		}
		if err := s.scope.submit(submission{CallID: second.CallID, Result: json.RawMessage("null")}); err != nil {
			t.Fatal(err)
		}
		if result := <-b; result.Status != "completed" || string(result.Value) != "null" {
			t.Fatalf("second outcome: %+v", result)
		}
		select {
		case result := <-a:
			t.Fatalf("first call finished early: %+v", result)
		default:
		}
		if err := s.scope.submit(submission{CallID: first.CallID, Result: json.RawMessage(`"a"`)}); err != nil {
			t.Fatal(err)
		}
		if result := <-a; result.Status != "completed" || string(result.Value) != `"a"` {
			t.Fatalf("first outcome: %+v", result)
		}
	})
}

func TestDeadlineRejectsLateCallback(t *testing.T) {
	d := probe()
	d.ExecutionMode = ""
	withSession(t, []Definition{d}, func(s *Session) {
		s.server.defaultTimeout = 5 * time.Millisecond
		var id string
		s.emit = func(event a2a.Event, _ error) bool {
			id = event.(*a2a.TaskStatusUpdateEvent).Status.Message.Parts[0].Data().(invocation).CallID
			return true
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		result, err := s.Invoke(ctx, d.Name, args)
		if err != nil || result.Status != "timeout" || result.Error == "" {
			t.Fatalf("deadline outcome: %+v, %v", result, err)
		}
		if err := s.scope.submit(submission{CallID: id, Result: json.RawMessage("7")}); err == nil {
			t.Fatal("late callback succeeded")
		}
	})
}

func TestSnapshotsAndRetries(t *testing.T) {
	withSession(t, nil, func(s *Session) {
		apply := func(id string, entries ...any) error {
			delta, err := parseDelta(&a2a.Message{ID: id, Extensions: []string{URI}, Metadata: map[string]any{URI: map[string]any{"tools": entries}}})
			if err == nil {
				s.scope.apply(id, delta)
			}
			return err
		}
		var ids []string
		s.emit = func(event a2a.Event, _ error) bool {
			wire := event.(*a2a.TaskStatusUpdateEvent).Status.Message.Parts[0].Data().(invocation)
			ids = append(ids, wire.DefinitionMessageID)
			return true
		}
		run := func(view Snapshot, status string) Result {
			result, err := view.Invoke(t.Context(), "probe", args)
			if err != nil || result.Status != status {
				t.Fatalf("%v, %v", result, err)
			}
			return result
		}
		if err := apply("m1", probe()); err != nil {
			t.Fatal(err)
		}
		first := s.Tools()
		pending := run(first, "pending")
		changed, added := probe(), probe()
		changed.ExecutionMode = ModeFireAndForget
		added.Name = "added"
		if err := apply("m2", changed, added); err != nil {
			t.Fatal(err)
		}
		run(s.Tools(), "dispatched")
		remove := map[string]any{"name": "probe", "deleted": true}
		if apply("bad", remove, probe()) == nil || apply("bad", remove, map[string]string{"name": "invalid"}) == nil || len(s.Definitions()) != 2 {
			t.Fatal("non-atomic validation")
		}
		if err := apply("m3", remove); err != nil {
			t.Fatal(err)
		}
		if err := apply("m2", changed, added); err != nil {
			t.Fatal(err)
		}
		if err := apply("m1", probe()); err != nil {
			t.Fatal(err)
		}
		if defs := s.Definitions(); len(defs) != 1 || defs[0].Name != "added" || defs[0].DefinitionMessageID != "m2" {
			t.Fatal(defs)
		}
		run(first, "pending")
		if !slices.Equal(ids, []string{"m1", "m2", "m1"}) {
			t.Fatal(ids)
		}
		if err := s.scope.submit(submission{CallID: pending.CallID, Result: json.RawMessage("7")}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestConcurrentDeltasPublishWholeSnapshots(t *testing.T) {
	withSession(t, nil, func(s *Session) {
		var workers sync.WaitGroup
		for i := range 16 {
			a, b := probe(), probe()
			a.Name = fmt.Sprintf("a%d", i)
			b.Name = fmt.Sprintf("b%d", i)
			delta, err := compileCatalog([]Definition{a, b})
			if err != nil {
				t.Fatal(err)
			}
			workers.Go(func() {
				s.scope.apply(a.Name, delta)
				if len(s.Tools().Definitions())%2 != 0 {
					t.Error("partial publication")
				}
			})
		}
		workers.Wait()
		if len(s.Definitions()) != 32 {
			t.Fatal("lost update")
		}
	})
}

func TestRecognizeMixedParts(t *testing.T) {
	info := a2a.TaskInfo{TaskID: "t", ContextID: "c"}
	task := taskInfo{info}
	part := func(id string) *a2a.Part {
		return a2a.NewDataPart(invocation{Type: "client_tool_call", CallID: id, DefinitionMessageID: "m" + id, Name: "probe", Arguments: args})
	}
	msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, task, part("1"), a2a.NewTextPart("progress"), a2a.NewDataPart(map[string]any{"type": "client_tool_call"}), part("2"))
	msg.Extensions = []string{URI}
	event := a2a.NewStatusUpdateEvent(task, a2a.TaskStateWorking, msg)
	got, only := recognize(event, info)
	if only || len(got) != 2 || got[0].CallID != "1" || got[1].DefinitionMessageID != "m2" {
		t.Fatal(got, only)
	}
	msg.Parts = a2a.ContentParts{part("1"), part("2")}
	if got, only = recognize(event, info); !only || len(got) != 2 {
		t.Fatal(got, only)
	}
	msg.Extensions = nil
	if got, _ = recognize(event, info); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestSubmitResultsPartial(t *testing.T) {
	withSession(t, []Definition{probe()}, func(s *Session) {
		s.emit = func(a2a.Event, error) bool { return true }
		a, _ := s.Invoke(t.Context(), "probe", args)
		b, _ := s.Invoke(t.Context(), "probe", args)
		s.server.authorize = func(*http.Request, string, a2a.TaskID) error { return nil }
		httpServer := httptest.NewServer(s.server.WrapHandler(http.NotFoundHandler()))
		defer httpServer.Close()
		client, err := NewClient(t.Context(), a2a.NewAgentInterface(httpServer.URL, a2a.TransportProtocolJSONRPC), nil, ClientOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		items := []Submission{
			{CallID: a.CallID, Result: json.RawMessage("null")},
			{CallID: b.CallID},
			{CallID: b.CallID, Error: json.RawMessage(`"DENIED"`)},
			{CallID: a.CallID, Result: json.RawMessage("7")},
		}
		for attempt := range 2 {
			if attempt == 1 {
				s.scope.mu.Lock()
				s.scope.calls[b.CallID].deadline = time.Now().Add(-time.Second)
				s.scope.mu.Unlock()
				items[2].Error = json.RawMessage(`"DENI\u0045D"`)
			}
			rejected, err := client.SubmitResults(t.Context(), "task", items)
			if err != nil || !slices.Equal(rejected, []Rejection{{1, "invalid"}, {3, "unavailable"}}) {
				t.Fatalf("rejected=%v err=%v", rejected, err)
			}
		}
		for _, tc := range []struct {
			item   Submission
			reason string
		}{{items[1], "invalid"}, {items[3], "unavailable"}} {
			err := client.submit(t.Context(), nil, "task", tc.item, time.Now(), nil)
			var rejection Rejection
			if !errors.As(err, &rejection) || rejection.Index != 0 || rejection.Reason != tc.reason {
				t.Fatalf("single submission: %v", err)
			}
		}
	})
}

func TestOutcomePreservesJSON(t *testing.T) {
	for _, raw := range []string{"", "0", "false", "{}", "null"} {
		p := Submission{CallID: "c", Result: json.RawMessage(raw)}
		r, err := p.outcome()
		if (err == nil) != (raw != "") || string(r.Value) != raw {
			t.Fatalf("completion %q: %v %v", raw, r, err)
		}
	}
	p := Submission{CallID: "c", Result: json.RawMessage("null"), Error: json.RawMessage("null")}
	if _, err := p.outcome(); err == nil {
		t.Fatal("accepted both fields")
	}
}

func TestRejectionValidation(t *testing.T) {
	for _, raw := range []string{`[0]`, `[{"reason":"invalid"}]`, `[{"index":null,"reason":"invalid"}]`, `[{"index":0,"reason":"other"}]`, `[{"index":1,"reason":"invalid"}]`, `[{"index":0,"reason":"invalid"},{"index":0,"reason":"unavailable"}]`} {
		t.Run(raw, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct{ ID json.RawMessage }
				json.NewDecoder(r.Body).Decode(&request)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"rejected":%s}}`, request.ID, raw)
			}))
			defer server.Close()
			c, err := NewClient(t.Context(), a2a.NewAgentInterface(server.URL, a2a.TransportProtocolJSONRPC), nil, ClientOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if _, err := c.SubmitResults(t.Context(), "t", []Submission{{CallID: "a", Result: json.RawMessage("null")}}); err == nil {
				t.Fatal("accepted invalid rejection")
			}
		})
	}
}
