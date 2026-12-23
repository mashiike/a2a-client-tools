package clienttools

import (
	"bytes"
	"context"
	"time"
)

// AwaitToolCalls reads a snapshot of eligible task-local calls without consuming any results.
func (s *Session) AwaitToolCalls(ctx context.Context, request AwaitRequest) (AwaitResult, error) {
	invalid := AwaitResult{Status: "failed", Error: "Invalid client tool await request."}
	if s == nil || s.scope == nil || len(request.CallIDs) == 0 {
		return invalid, nil
	}
	if request.Mode != "" && request.Mode != "all" && request.Mode != "any" {
		return invalid, nil
	}
	budget := 30 * time.Second
	if request.TimeoutMS != nil {
		if *request.TimeoutMS < 0 {
			return invalid, nil
		}
		budget = milliseconds(*request.TimeoutMS)
	}
	t := s.scope
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return AwaitResult{}, ErrTaskClosed
	}
	calls := make([]*callState, 0, len(request.CallIDs))
	seen := make(map[string]bool, len(request.CallIDs))
	for _, id := range request.CallIDs {
		call := t.calls[id]
		if id == "" || seen[id] || call == nil || call.definition.blocking() || !call.definition.returnsResult() {
			t.mu.Unlock()
			return invalid, nil
		}
		seen[id] = true
		calls = append(calls, call)
	}
	t.mu.Unlock()

	timer := time.NewTimer(budget)
	defer timer.Stop()
	for {
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			return AwaitResult{}, ErrTaskClosed
		}
		var terminal int
		snapshot := make([]Result, len(calls))
		for i, call := range calls {
			result := call.result
			if result.Status != "pending" {
				terminal++
			}
			result.CallID = request.CallIDs[i]
			result.Value = bytes.Clone(result.Value)
			snapshot[i] = result
		}
		changed := t.changed
		t.mu.Unlock()
		if budget == 0 || terminal == len(calls) || request.Mode == "any" && terminal > 0 {
			return AwaitResult{Results: snapshot}, nil
		}
		select {
		case <-timer.C:
			budget = 0
		case <-changed:
		case <-s.stopped:
			return AwaitResult{}, ErrStreamStopped
		case <-ctx.Done():
			return AwaitResult{}, ctx.Err()
		}
	}
}
