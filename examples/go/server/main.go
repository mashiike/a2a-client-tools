package main

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/mashiike/experimental-ext-client-tools/sdk/go"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: server PORT")
	}
	addr := "127.0.0.1:" + os.Args[1]
	// The example's local A2A endpoint is public. A protected host supplies its
	// task authorization policy here and mounts the router behind authentication.
	ext := clienttools.New(clienttools.WithResultAuthorization(func(*http.Request, string, a2a.TaskID) error { return nil }))
	handler := a2asrv.NewHandler(ext.WrapExecutor(a2asrv.AgentExecutorFunc(execute)), ext.HandlerOption())
	card := &a2a.AgentCard{
		Name: "Client Tools Go example", Description: "Run four local tools.", Version: "1.0",
		SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface("http://"+addr+"/a2a", a2a.TransportProtocolJSONRPC)},
		Capabilities:        a2a.AgentCapabilities{Streaming: true, Extensions: []a2a.AgentExtension{*clienttools.Extension()}},
		Skills: []a2a.AgentSkill{{
			ID: "client-tools", Name: "Run client tools",
			Description: "Invoke a timer, toast, animation and size query.",
			Tags:        []string{"example"},
		}},
		DefaultInputModes:   []string{"text/plain"}, DefaultOutputModes: []string{"text/plain"},
	}
	mux := http.NewServeMux()
	mux.Handle("/a2a", ext.WrapHandler(a2asrv.NewJSONRPCHandler(handler)))
	mux.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	log.Printf("Listening on http://%s/a2a", addr)
	log.Fatal((&http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}).ListenAndServe())
}

func execute(ctx context.Context, exec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		task := exec.StoredTask
		if task == nil {
			task = a2a.NewSubmittedTask(exec, exec.Message)
		} else {
			resumed := *task
			resumed.Status = a2a.TaskStatus{State: a2a.TaskStateWorking}
			task = &resumed
		}
		if !yield(task, nil) {
			return
		}
		session := clienttools.FromContext(ctx)
		tools := session.Tools()
		if exec.StoredTask == nil && exec.Message.Metadata["demoUpdate"] == true {
			yield(a2a.NewStatusUpdateEvent(exec, a2a.TaskStateInputRequired, a2a.NewMessageForTask(a2a.MessageRoleAgent, exec, a2a.NewTextPart("Please confirm the updated tools."))), nil)
			return
		}
		args := json.RawMessage(`{"value":7}`)
		fail := func(name string) {
			msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, exec, a2a.NewTextPart(fmt.Sprintf("%s failed", name)))
			yield(a2a.NewStatusUpdateEvent(exec, a2a.TaskStateFailed, msg), nil)
		}
		if !yield(a2a.NewStatusUpdateEvent(exec, a2a.TaskStateWorking,
			a2a.NewMessageForTask(a2a.MessageRoleAgent, exec, a2a.NewTextPart("Running local tools."))), nil) {
			return
		}
		for _, d := range tools.Definitions() {
			if d.Name == "obsolete" {
				fail("deletion")
				return
			}
		}
		timer, err := tools.Invoke(ctx, "timer", args)
		if err != nil {
			return
		}
		if timer.Status != "pending" || timer.CallID == "" {
			fail("timer")
			return
		}
		for _, test := range []struct{ name, status, value string }{
			{"toast", "dispatched", ""},
			{"animation", "completed", ""},
			{"size", "completed", "7"},
		} {
			result, err := tools.Invoke(ctx, test.name, args)
			if err != nil {
				return
			}
			if result.Status != test.status || string(result.Value) != test.value {
				fail(test.name)
				return
			}
		}
		settled, err := session.AwaitToolCalls(ctx, clienttools.AwaitRequest{CallIDs: []string{timer.CallID}})
		if err != nil {
			return
		}
		if len(settled.Results) != 1 || settled.Results[0].Status != "completed" || string(settled.Results[0].Value) != "7" {
			fail("timer result")
			return
		}
		yield(a2a.NewStatusUpdateEvent(exec, a2a.TaskStateCompleted, nil), nil)
	}
}
