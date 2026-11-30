package tools

import "encoding/json"

// Schema is one JSON Schema node. Local tools fill the typed fields. Raw, when
// set, is sent unchanged so MCP schemas keep keywords this struct does not model.
type Schema struct {
	Type        string            `json:"type,omitempty"`
	Description string            `json:"description,omitempty"`
	Properties  map[string]Schema `json:"properties,omitempty"`
	Required    []string          `json:"required,omitempty"`
	Items       *Schema           `json:"items,omitempty"`
	Enum        []string          `json:"enum,omitempty"`
	Raw         json.RawMessage   `json:"-"`
}

func (s Schema) MarshalJSON() ([]byte, error) {
	if json.Valid(s.Raw) && len(s.Raw) > 0 && string(s.Raw) != "null" {
		return append([]byte(nil), s.Raw...), nil
	}
	type plain Schema
	return json.Marshal(plain(s))
}

func (s Schema) Empty() bool {
	return s.Type == "" && s.Description == "" && len(s.Properties) == 0 && len(s.Required) == 0 && s.Items == nil && len(s.Enum) == 0 && len(s.Raw) == 0
}

func StringSchema(description string) Schema {
	return Schema{Type: "string", Description: description}
}

func IntegerSchema(description string) Schema {
	return Schema{Type: "integer", Description: description}
}

func EnumSchema(description string, values ...string) Schema {
	return Schema{Type: "string", Description: description, Enum: values}
}

func ObjectSchema(required []string, properties map[string]Schema) Schema {
	if len(required) == 0 {
		required = nil
	}
	if properties == nil {
		properties = map[string]Schema{}
	}
	return Schema{Type: "object", Properties: properties, Required: required}
}

// Tool is a function the model may call. Parameters is a JSON Schema object.
type Tool struct {
	Name        string
	Description string
	Parameters  Schema
}

// ToolCall is one model request to run a tool.
type ToolCall struct {
	ID             string
	Name           string
	Arguments      json.RawMessage
	ArgumentsError string
}

// ToolResult is the local result of one tool call.
type ToolResult struct {
	ToolCallID string
	Output     string
	IsError    bool
}
