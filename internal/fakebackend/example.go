package fakebackend

import (
	"encoding/json"
	"fmt"
	"sort"
)

// CheckRequestBody checks a JSON request body against the operation's
// request body schema, as strictly as responses.
func (s *Spec) CheckRequestBody(op Operation, body []byte) []string {
	rb, ok := s.resolve(op.op["requestBody"]).(map[string]any)
	if !ok {
		if len(body) > 0 {
			return []string{op.String() + ": sends a body the spec doesn't declare"}
		}
		return nil
	}
	media, ok := mapOf(rb["content"])["application/json"].(map[string]any)
	if !ok {
		return []string{op.String() + ": request body isn't JSON in the spec"}
	}
	if len(body) == 0 {
		if req, _ := rb["required"].(bool); req {
			return []string{op.String() + ": the required body is missing"}
		}
		return nil
	}
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		return []string{fmt.Sprintf("%s: body isn't JSON: %v", op, err)}
	}
	return prefix(op.String()+" request: ", s.check(value, media["schema"], "$", true))
}

// Success is the operation's first success response the spec declares:
// its status, media type and a generated example body.
func (s *Spec) Success(op Operation) (status int, mediaType string, body []byte) {
	responses := mapOf(op.op["responses"])
	for _, code := range []int{201, 200, 202, 204} {
		r, ok := responses[fmt.Sprint(code)]
		if !ok {
			continue
		}
		content := mapOf(mapOf(s.resolve(r))["content"])
		if media, ok := content["application/json"].(map[string]any); ok {
			body, _ = json.Marshal(s.example(media["schema"], 0))
			return code, "application/json", body
		}
		for mt := range content {
			return code, mt, []byte("fake file\n")
		}
		return code, "", nil
	}
	return 204, "", nil
}

// example is a value that follows schema: every declared property, the
// first enum value, the first oneOf/anyOf option.
func (s *Spec) example(schemaV any, depth int) any {
	schema, _ := s.resolve(schemaV).(map[string]any)
	if schema == nil || depth > 12 {
		return nil
	}
	if e := listOf(schema["enum"]); len(e) > 0 {
		for _, v := range e {
			if v != nil {
				return v
			}
		}
	}
	for _, k := range []string{"oneOf", "anyOf"} {
		for _, opt := range listOf(schema[k]) {
			if v := s.example(opt, depth+1); v != nil {
				return v
			}
		}
	}
	t := typeOf(schema)
	if t == "" && (schema["properties"] != nil || schema["allOf"] != nil) {
		t = "object"
	}
	switch t {
	case "object":
		props, _, _ := s.objectShape(schema)
		out := map[string]any{}
		keys := make([]string, 0, len(props))
		for k := range props {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out[k] = s.example(props[k], depth+1)
		}
		if len(props) == 0 {
			if ap, ok := schema["additionalProperties"].(map[string]any); ok {
				out["key"] = s.example(ap, depth+1)
			}
		}
		return out
	case "array":
		return []any{s.example(schema["items"], depth+1)}
	case "integer":
		return 1
	case "number":
		return 1.5
	case "boolean":
		return true
	case "string":
		switch schema["format"] {
		case "date":
			return "2026-12-01"
		case "date-time":
			return "2026-12-01T10:00:00Z"
		case "email":
			return "admin@example.com"
		}
		return "x"
	}
	return nil
}
