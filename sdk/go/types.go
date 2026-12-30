// Package clienttools adds the v0.1 Client Tools extension to A2A JSON-RPC.
package clienttools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const URI = "https://mashiike.github.io/a2a-client-tools/v0.1"
const SubmitMethod = "ClientTools.SubmitResults"

func Extension() *a2a.AgentExtension {
	return &a2a.AgentExtension{URI: URI, Description: "Invoke tools provided by the initiating client."}
}

// ExecutionMode controls when Invoke returns and whether the client replies.
type ExecutionMode string

const (
	ModeSync          ExecutionMode = "sync"
	ModeAsync         ExecutionMode = "async"
	ModeFireAndForget ExecutionMode = "fire_and_forget"
)

// Definition is the tool offered on the wire. The zero mode defaults to sync.
type Definition struct {
	DefinitionMessageID string          `json:"-"`
	Name                string          `json:"name"`
	Description         string          `json:"description"`
	InputSchema         json.RawMessage `json:"inputSchema"`
	TimeoutMS           *int64          `json:"timeoutMs,omitempty"`
	ExecutionMode       ExecutionMode   `json:"executionMode,omitempty"`
}

func (d Definition) blocking() bool {
	return d.ExecutionMode == "" || d.ExecutionMode == ModeSync
}

func (d Definition) callback() bool { return d.ExecutionMode != ModeFireAndForget }

func clonePointer[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func (d Definition) clone() Definition {
	d.InputSchema = bytes.Clone(d.InputSchema)
	d.TimeoutMS = clonePointer(d.TimeoutMS)
	return d
}

type registered struct {
	definition Definition
	schema     *jsonschema.Schema
}

func schemaReferencesLocal(v any) bool {
	schema, ok := v.(map[string]any)
	if !ok {
		return true
	}
	if draft, present := schema["$schema"]; present && draft != "https://json-schema.org/draft/2020-12/schema" && draft != "https://json-schema.org/draft/2020-12/schema#" {
		return false
	}
	for _, key := range []string{"$ref", "$dynamicRef"} {
		if ref, ok := schema[key].(string); ok && ref != "" && !strings.HasPrefix(ref, "#") {
			return false
		}
	}
	for _, key := range []string{"$defs", "definitions", "properties", "patternProperties", "dependentSchemas"} {
		children, _ := schema[key].(map[string]any)
		for _, child := range children {
			if !schemaReferencesLocal(child) {
				return false
			}
		}
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf", "prefixItems"} {
		children, _ := schema[key].([]any)
		for _, child := range children {
			if !schemaReferencesLocal(child) {
				return false
			}
		}
	}
	for _, key := range []string{"additionalProperties", "contains", "contentSchema", "else", "if", "items", "not", "propertyNames", "then", "unevaluatedItems", "unevaluatedProperties"} {
		if !schemaReferencesLocal(schema[key]) {
			return false
		}
	}
	return true
}

type offlineSchemaLoader struct{}

func (offlineSchemaLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("external schema reference %q", url)
}

func compileDefinition(d Definition) (registered, error) {
	switch d.ExecutionMode {
	case "", ModeSync, ModeAsync, ModeFireAndForget:
	default:
		return registered{}, errors.New("invalid executionMode")
	}
	if d.Name == "" || (d.TimeoutMS != nil && (*d.TimeoutMS <= 0 || *d.TimeoutMS > 2147483647)) {
		return registered{}, errors.New("invalid tool name or timeout")
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(d.InputSchema))
	if err != nil || !schemaReferencesLocal(value) {
		return registered{}, errors.New("invalid input schema or external reference")
	}
	const location = "https://clienttools.invalid/input-schema"
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.UseLoader(offlineSchemaLoader{})
	if err := compiler.AddResource(location, value); err != nil {
		return registered{}, err
	}
	schema, err := compiler.Compile(location)
	if err != nil {
		return registered{}, err
	}
	return registered{d.clone(), schema}, nil
}

func (r registered) validArguments(raw json.RawMessage) bool {
	if !json.Valid(raw) {
		return false
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if _, ok := value.(map[string]any); err != nil || !ok {
		return false
	}
	return r.schema.Validate(value) == nil
}

type catalog struct {
	deleted map[string]bool
	names   []string
	tools   map[string]registered
}

func compileCatalog(definitions []Definition) (catalog, error) {
	c := catalog{tools: make(map[string]registered, len(definitions))}
	for _, definition := range definitions {
		if _, duplicate := c.tools[definition.Name]; duplicate {
			return catalog{}, errors.New("duplicate tool name")
		}
		tool, err := compileDefinition(definition)
		if err != nil {
			return catalog{}, fmt.Errorf("invalid tool %q: %w", definition.Name, err)
		}
		c.names = append(c.names, definition.Name)
		c.tools[definition.Name] = tool
	}
	return c, nil
}

func (c catalog) definitions() []Definition {
	definitions := make([]Definition, 0, len(c.names))
	for _, name := range c.names {
		definitions = append(definitions, c.tools[name].definition.clone())
	}
	return definitions
}

func parseDelta(message *a2a.Message) (catalog, error) {
	if message == nil || !slices.Contains(message.Extensions, URI) {
		return catalog{}, nil
	}
	value, exists := message.Metadata[URI]
	if !exists {
		return catalog{}, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return catalog{}, err
	}
	var metadata map[string]json.RawMessage
	if err := json.Unmarshal(raw, &metadata); err != nil || metadata == nil {
		return catalog{}, errors.New("invalid Client Tools metadata")
	}
	tools, exists := metadata["tools"]
	if !exists {
		return catalog{}, nil
	}
	var members []json.RawMessage
	if err := json.Unmarshal(tools, &members); err != nil || members == nil {
		return catalog{}, errors.New("tools must be an array")
	}
	definitions := make([]Definition, 0, len(members))
	removed := make(map[string]bool)
	seen := map[string]bool{}
	if len(members) > 0 && message.ID == "" {
		return catalog{}, errors.New("missing message ID")
	}
	for _, member := range members {
		var fields map[string]json.RawMessage
		var d Definition
		if err := json.Unmarshal(member, &fields); err != nil {
			return catalog{}, err
		}
		var key string
		if json.Unmarshal(fields["name"], &key) != nil || key == "" || seen[key] {
			return catalog{}, errors.New("invalid or duplicate name")
		}
		seen[key] = true
		if marker, ok := fields["deleted"]; ok {
			if string(marker) != "true" || len(fields) != 2 {
				return catalog{}, errors.New("invalid deletion")
			}
			removed[key] = true
			continue
		}
		for _, name := range []string{"name", "description", "inputSchema"} {
			if len(fields[name]) == 0 || bytes.Equal(fields[name], []byte("null")) {
				return catalog{}, fmt.Errorf("tool requires %s", name)
			}
		}
		if err := json.Unmarshal(member, &d); err != nil {
			return catalog{}, err
		}
		if fields["executionMode"] != nil && d.ExecutionMode == "" {
			return catalog{}, errors.New("invalid executionMode")
		}
		if bytes.Equal(fields["timeoutMs"], []byte("null")) {
			return catalog{}, errors.New("tool timeoutMs cannot be null")
		}
		d.DefinitionMessageID = message.ID
		definitions = append(definitions, d)
	}
	c, err := compileCatalog(definitions)
	c.deleted = removed
	return c, err
}

// Result reports the state of one invocation. A nil Value is absent and a
// Value containing JSON null is present. Copying a Result never consumes it.
type Result struct {
	Status string          `json:"status"`
	CallID string          `json:"call_id,omitempty"`
	Value  json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

func failed(message string) Result { return Result{Status: "failed", Error: message} }

type AwaitRequest struct {
	CallIDs   []string `json:"call_ids"`
	Mode      string   `json:"mode,omitempty"`
	TimeoutMS *int64   `json:"timeout_ms,omitempty"`
}

type AwaitResult struct {
	Results []Result `json:"results,omitempty"`
	Status  string   `json:"status,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// AwaitToolDefinition describes the task-local operation supplied by Session.AwaitToolCalls.
func AwaitToolDefinition() Definition {
	return Definition{
		Name: "await_tool_calls", Description: "Read the outcomes of pending client tool calls in this task.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"call_ids":{"type":"array","items":{"type":"string","minLength":1},"minItems":1,"uniqueItems":true},"mode":{"enum":["all","any"],"default":"all"},"timeout_ms":{"type":"integer","minimum":0,"default":30000}},"required":["call_ids"],"additionalProperties":false}`),
	}
}
