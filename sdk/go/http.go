package clienttools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

// Submission is one independent outcome. A nil Result omits the field.
// Use json.RawMessage("null") for an explicit JSON null.
type Submission struct {
	CallID string          `json:"callId"`
	Status string          `json:"status"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

type submission = Submission

type resultParams[T any] struct {
	Tenant  string     `json:"tenant,omitempty"`
	TaskID  a2a.TaskID `json:"taskId"`
	Results []T        `json:"results"`
}

type resultAck struct {
	Rejected []int `json:"rejected"`
}

type failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

const maxRPCBody = 1 << 20

type activationKey struct{}

// Admission can run in the SDK's event goroutine. Only the HTTP writer
// goroutine may touch response headers, including on an early keep-alive.
type activationWriter struct {
	http.ResponseWriter
	active atomic.Bool
	sent   bool
}

func (w *activationWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *activationWriter) prepare() {
	if w.sent {
		return
	}
	w.sent = true
	if w.active.Load() && !hasExtension(w.Header().Values(a2a.SvcParamExtensions)) {
		w.Header().Add(a2a.SvcParamExtensions, URI)
	}
}

func (w *activationWriter) WriteHeader(code int) {
	w.prepare()
	w.ResponseWriter.WriteHeader(code)
}

func (w *activationWriter) Write(data []byte) (int, error) {
	w.prepare()
	return w.ResponseWriter.Write(data)
}

func (w *activationWriter) Flush() {
	w.prepare()
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// WrapHandler routes ClientTools.SubmitResults on the same JSON-RPC endpoint.
// Install it inside the host's HTTP authentication middleware. The router
// buffers the envelope. Apply the host's body limit with http.MaxBytesHandler.
func (s *Server) WrapHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			_ = r.Body.Close()
			writeRPC(w, nil, &rpcError{-32600, "Invalid request body."})
			return
		}
		_ = r.Body.Close()
		var request rpcRequest
		if json.Unmarshal(body, &request) != nil || request.Method != SubmitMethod {
			ctx := r.Context()
			if hasExtension(r.Header.Values(a2a.SvcParamExtensions)) {
				writer := &activationWriter{ResponseWriter: w}
				ctx = context.WithValue(ctx, activationKey{}, &writer.active)
				w = writer
			}
			forward := r.Clone(ctx)
			forward.Body = io.NopCloser(bytes.NewReader(body))
			next.ServeHTTP(w, forward)
			return
		}
		s.submitHTTP(w, r, request)
	})
}

func validID(id json.RawMessage) bool {
	switch {
	case len(id) == 0:
		return false
	case id[0] == '"':
		return true
	default:
		var number json.Number
		return !bytes.Equal(id, []byte("null")) && json.Unmarshal(id, &number) == nil
	}
}

func writeRPC(w http.ResponseWriter, id json.RawMessage, problem *rpcError) {
	w.Header().Set("Content-Type", "application/json")
	response := rpcResponse{JSONRPC: "2.0", ID: id, Error: problem}
	_ = json.NewEncoder(w).Encode(response)
}

func hasExtension(values []string) bool {
	for _, value := range values {
		if slices.ContainsFunc(strings.Split(value, ","), func(uri string) bool { return strings.TrimSpace(uri) == URI }) {
			return true
		}
	}
	return false
}

var errInvalidSubmission = &rpcError{-32602, "Invalid client tool result."}

func (s *Server) submitHTTP(w http.ResponseWriter, r *http.Request, request rpcRequest) {
	if request.JSONRPC != "2.0" || !validID(request.ID) {
		writeRPC(w, nil, &rpcError{-32600, "Invalid JSON-RPC request."})
		return
	}
	if versions := r.Header.Values(a2a.SvcParamVersion); len(versions) != 1 || versions[0] != string(a2a.Version) {
		writeRPC(w, request.ID, &rpcError{-32009, "A2A protocol version is unsupported."})
		return
	}
	if !hasExtension(r.Header.Values(a2a.SvcParamExtensions)) {
		writeRPC(w, request.ID, &rpcError{-32008, "Client Tools activation is required."})
		return
	}
	var params resultParams[json.RawMessage]
	if err := json.Unmarshal(request.Params, &params); err != nil || params.TaskID == "" || len(params.Results) == 0 {
		writeRPC(w, request.ID, errInvalidSubmission)
		return
	}
	var authErr = a2a.ErrUnauthorized
	if s.authorize != nil {
		authErr = s.authorize(r, params.Tenant, params.TaskID)
	}
	if authErr != nil {
		problem := &rpcError{-31403, "Client tool result is unauthorized."}
		if errors.Is(authErr, a2a.ErrUnauthenticated) {
			problem = &rpcError{-31401, "Client tool result requires authentication."}
		}
		writeRPC(w, request.ID, problem)
		return
	}
	t := s.task(taskKey{params.Tenant, params.TaskID})
	if t == nil {
		writeRPC(w, request.ID, errInvalidSubmission)
		return
	}
	w.Header().Set(a2a.SvcParamExtensions, URI)
	ack := t.submitResults(params.Results)
	raw, _ := json.Marshal(ack)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rpcResponse{JSONRPC: "2.0", ID: request.ID, Result: raw})
}

func (t *taskScope) submitResults(items []json.RawMessage) resultAck {
	t.mu.Lock()
	defer t.mu.Unlock()
	ack := resultAck{Rejected: []int{}}
	for i, raw := range items {
		var item submission
		if json.Unmarshal(raw, &item) != nil || item.CallID == "" || t.submitLocked(item) != nil {
			ack.Rejected = append(ack.Rejected, i)
		}
	}
	return ack
}

func (t *taskScope) submit(params submission) *rpcError {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.submitLocked(params)
}

func (t *taskScope) submitLocked(params submission) *rpcError {
	call := t.calls[params.CallID]
	if call == nil || t.closed {
		return errInvalidSubmission
	}
	if call.result.Status == "pending" && !time.Now().Before(call.deadline) {
		t.expire(call)
	}
	result, err := params.outcome(call.definition)
	if err != nil {
		return errInvalidSubmission
	}
	if call.applied != nil {
		if call.applied.sameOutcome(params) {
			return nil
		}
		return errInvalidSubmission
	}
	if call.result.Status != "pending" {
		return errInvalidSubmission
	}
	call.applied = &params
	t.settle(call, result)
	return nil
}

func (p submission) outcome(def Definition) (Result, error) {
	switch p.Status {
	case "completed":
		if len(p.Error) == 0 && def.returnsResult() == (len(p.Result) != 0) {
			return Result{Status: "completed", Value: p.Result}, nil
		}
	case "failed":
		var failure failure
		if len(p.Result) == 0 && json.Unmarshal(p.Error, &failure) == nil && failure.Code != "" && failure.Message != "" {
			return failed("Client tool execution failed."), nil
		}
	}
	return Result{}, errors.New("invalid result fields")
}

func (p Submission) sameOutcome(other Submission) bool {
	if p.Status != other.Status {
		return false
	}
	if p.Status == "failed" {
		var a, b failure
		return json.Unmarshal(p.Error, &a) == nil && json.Unmarshal(other.Error, &b) == nil && a == b
	}
	if bytes.Equal(p.Result, other.Result) {
		return true
	}
	// Preserve numeric precision and ignore object member order on retry.
	decode := func(raw json.RawMessage) any {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var v any
		_ = dec.Decode(&v) // already validated by the transport
		return v
	}
	return len(p.Result) > 0 && len(other.Result) > 0 && reflect.DeepEqual(decode(p.Result), decode(other.Result))
}
