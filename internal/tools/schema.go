package tools

import "fmt"

// Schema helpers keep tool definitions terse and consistent.

// ObjectSchema builds an object JSON Schema.
type ObjectSchema struct {
	schema map[string]any
}

// NewSchema starts an object schema builder.
func NewSchema() *ObjectSchema {
	return &ObjectSchema{schema: map[string]any{
		"type":       "object",
		"properties": map[string]any{},
	}}
}

// Prop adds a property.
func (s *ObjectSchema) Prop(name, typ, description string) *ObjectSchema {
	s.schema["properties"].(map[string]any)[name] = map[string]any{
		"type":        typ,
		"description": description,
	}
	return s
}

// PropEnum adds an enumerated string property.
func (s *ObjectSchema) PropEnum(name, description string, values ...string) *ObjectSchema {
	s.schema["properties"].(map[string]any)[name] = map[string]any{
		"type":        "string",
		"description": description,
		"enum":        values,
	}
	return s
}

// PropArray adds an array property.
func (s *ObjectSchema) PropArray(name, itemType, description string) *ObjectSchema {
	s.schema["properties"].(map[string]any)[name] = map[string]any{
		"type":        "array",
		"description": description,
		"items":       map[string]any{"type": itemType},
	}
	return s
}

// PropObject adds a nested free-form object property.
func (s *ObjectSchema) PropObject(name, description string) *ObjectSchema {
	s.schema["properties"].(map[string]any)[name] = map[string]any{
		"type":        "object",
		"description": description,
	}
	return s
}

// PropWith adds a property with a fully custom schema.
func (s *ObjectSchema) PropWith(name, description string, extra map[string]any) *ObjectSchema {
	prop := map[string]any{"description": description}
	for k, v := range extra {
		prop[k] = v
	}
	s.schema["properties"].(map[string]any)[name] = prop
	return s
}

// Require marks properties as required.
func (s *ObjectSchema) Require(names ...string) *ObjectSchema {
	req, _ := s.schema["required"].([]string)
	s.schema["required"] = append(req, names...)
	return s
}

// Build returns the schema map.
func (s *ObjectSchema) Build() map[string]any { return s.schema }

// DecodeArgs unmarshals tool arguments, tolerating nil input.
func DecodeArgs(args []byte, v any) error {
	if len(args) == 0 {
		return nil
	}
	return jsonUnmarshal(args, v)
}

// RequireString returns an error when a required argument is blank.
func RequireString(field, value string) error {
	if value == "" {
		return fmt.Errorf("missing required argument %q", field)
	}
	return nil
}
