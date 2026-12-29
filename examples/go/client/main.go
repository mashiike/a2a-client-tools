package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/mashiike/a2a-client-tools/sdk/go"
)

func main() {
	update := len(os.Args) == 3 && os.Args[2] == "--update"
	if !update && len(os.Args) != 2 {
		log.Fatal("usage: client ENDPOINT [--update]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	schema := json.RawMessage(`{"type":"object","properties":{"value":{"type":"number"}},"required":["value"],"additionalProperties":false}`)
	var mu sync.Mutex
	counts := make(map[string]int)
	var tools []clienttools.Tool
	for _, mode := range []struct {
		name      string
		execution clienttools.ExecutionMode
	}{
		{"toast", clienttools.ModeFireAndForget}, {"timer", clienttools.ModeAsync},
		{"animation", clienttools.ModeSync}, {"size", ""},
	} {
		tools = append(tools, clienttools.Tool{
			Definition: clienttools.Definition{Name: mode.name, Description: "Run " + mode.name + ".", InputSchema: schema, ExecutionMode: mode.execution},
			Handle: func(ctx context.Context, call clienttools.Call) (json.RawMessage, error) {
				mu.Lock()
				counts[call.Name]++
				mu.Unlock()
				if call.Name == "timer" {
					select {
					case <-time.After(200 * time.Millisecond):
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
				if call.Name == "animation" {
					return json.RawMessage("null"), nil
				}
				if call.Name == "toast" {
					return nil, nil
				}
				var args struct {
					Value json.RawMessage `json:"value"`
				}
				err := json.Unmarshal(call.Arguments, &args)
				return args.Value, err
			},
		})
	}
	initial := tools
	if update {
		initial = append([]clienttools.Tool(nil), tools[:3]...)
		initial[1].Definition.ExecutionMode = clienttools.ModeSync
		initial[1].Handle = func(context.Context, clienttools.Call) (json.RawMessage, error) {
			return nil, fmt.Errorf("unexpected old timer")
		}
		initial = append(initial, clienttools.Tool{Definition: clienttools.Definition{Name: "obsolete", InputSchema: schema}, Handle: initial[1].Handle})
	}
	client, err := clienttools.NewClient(ctx, a2a.NewAgentInterface(os.Args[1], a2a.TransportProtocolJSONRPC), initial, clienttools.ClientOptions{
		OnError: func(call clienttools.Call, err error) {
			if rejection, ok := err.(clienttools.Rejection); ok {
				log.Printf("%s: %s", call.Name, rejection.Reason)
				return
			}
			log.Printf("%s: %v", call.Name, err)
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()
	message := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("Run the four client tools."))
	var state a2a.TaskState
	if update {
		message.Metadata = map[string]any{"demoUpdate": true}
	}
	stream := client.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: message})
	var task *a2a.Task
	for {
		for event, err := range stream {
			if err != nil {
				log.Fatal(err)
			}
			switch event := event.(type) {
			case *a2a.Task:
				task = event
				state = event.Status.State
			case *a2a.TaskStatusUpdateEvent:
				state = event.Status.State
			}
		}
		if !update || message.TaskID != "" {
			break
		}
		if state != a2a.TaskStateInputRequired || task == nil {
			log.Fatal("missing input request")
		}
		message = a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart("Confirmed."))
		stream = client.SendUpdate(ctx, &a2a.SendMessageRequest{Message: message}, clienttools.Update{Tools: []clienttools.Tool{tools[1], tools[3]}, Delete: []string{"obsolete"}})
	}
	if state != a2a.TaskStateCompleted {
		log.Fatalf("task did not complete: %s", state)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, tool := range tools {
		if counts[tool.Definition.Name] != 1 {
			log.Fatalf("expected one execution of %s, got %d", tool.Definition.Name, counts[tool.Definition.Name])
		}
	}
	fmt.Println("PASS")
}
