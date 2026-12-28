package fakebackend

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Spec is an OpenAPI document (3.0 or 3.1), read only as far as checking
// the fakes needs: operations, their parameters and their JSON responses.
type Spec struct {
	Name string
	doc  map[string]any
}

func LoadSpec(name string, data []byte) (*Spec, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse %s spec: %w", name, err)
	}
	return &Spec{Name: name, doc: doc}, nil
}

// Operation is one method and path template, e.g. "GET /api/v1/drugs".
type Operation struct {
	Method string
	Path   string
	op     map[string]any
	params []map[string]any
}

func (o Operation) String() string { return o.Method + " " + o.Path }

// Operations lists every operation in the spec, sorted.
func (s *Spec) Operations() []Operation {
	var ops []Operation
	paths, _ := s.doc["paths"].(map[string]any)
	for p, v := range paths {
		item, _ := v.(map[string]any)
		common, _ := item["parameters"].([]any)
		for m, ov := range item {
			method := strings.ToUpper(m)
			if !slices.Contains([]string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"}, method) {
				continue
			}
			op, _ := ov.(map[string]any)
			own, _ := op["parameters"].([]any)
			var params []map[string]any
			for _, pv := range append(append([]any{}, common...), own...) {
				if pm, ok := s.resolve(pv).(map[string]any); ok {
					params = append(params, pm)
				}
			}
			ops = append(ops, Operation{Method: method, Path: p, op: op, params: params})
		}
	}
	sort.Slice(ops, func(i, j int) bool { return ops[i].String() < ops[j].String() })
	return ops
}

// Match finds the operation of a request. Literal path segments win over
// templated ones, so /salary/snapshots/1 isn't /salary/{month}/{employeeID}.
func (s *Spec) Match(method, path string) (Operation, map[string]string, bool) {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	var best Operation
	var bestVars map[string]string
	bestLiterals, found := -1, false
	for _, op := range s.Operations() {
		if op.Method != method {
			continue
		}
		tsegs := strings.Split(strings.Trim(op.Path, "/"), "/")
		if len(tsegs) != len(segs) {
			continue
		}
		vars, literals, ok := map[string]string{}, 0, true
		for i, t := range tsegs {
			if strings.HasPrefix(t, "{") && strings.HasSuffix(t, "}") {
				v, _ := url.PathUnescape(segs[i])
				vars[strings.Trim(t, "{}")] = v
			} else if t == segs[i] {
				literals++
			} else {
				ok = false
				break
			}
		}
		if ok && literals > bestLiterals {
			best, bestVars, bestLiterals, found = op, vars, literals, true
		}
	}
	return best, bestVars, found
}

// CheckRequest checks a request against its operation: every query
// parameter is declared, required ones are present, and values fit their
// schemas.
func (s *Spec) CheckRequest(op Operation, pathVars map[string]string, query url.Values, header http.Header) []string {
	var errs []string
	declared := map[string]bool{}
	for _, p := range op.params {
		name, _ := p["name"].(string)
		in, _ := p["in"].(string)
		required, _ := p["required"].(bool)
		schema, _ := s.resolve(p["schema"]).(map[string]any)
		var values []string
		switch in {
		case "query":
			declared[name] = true
			values = query[name]
		case "path":
			if v, ok := pathVars[name]; ok {
				values = []string{v}
			}
		case "header":
			if v := header.Get(name); v != "" {
				values = []string{v}
			}
		default:
			continue
		}
		if required && len(values) == 0 {
			errs = append(errs, fmt.Sprintf("%s: required %s parameter %q missing", op, in, name))
		}
		for _, v := range values {
			if err := s.checkParam(schema, v); err != "" {
				errs = append(errs, fmt.Sprintf("%s: %s parameter %q=%q: %s", op, in, name, v, err))
			}
		}
	}
	for name := range query {
		if !declared[name] {
			errs = append(errs, fmt.Sprintf("%s: query parameter %q isn't in the spec", op, name))
		}
	}
	return errs
}

func (s *Spec) checkParam(schema map[string]any, v string) string {
	if schema == nil {
		return ""
	}
	if t := typeOf(schema); t == "array" {
		items, _ := s.resolve(schema["items"]).(map[string]any)
		return s.checkParam(items, v)
	}
	var value any = v
	switch typeOf(schema) {
	case "integer", "number":
		var f float64
		if err := json.Unmarshal([]byte(v), &f); err != nil {
			return "not a number"
		}
		value = f
	case "boolean":
		if v != "true" && v != "false" {
			return "not a boolean"
		}
		value = v == "true"
	}
	if errs := s.check(value, schema, "", true); len(errs) > 0 {
		return errs[0]
	}
	return ""
}

// CheckResponse checks a JSON body against the operation's response for
// status: types, required fields, enums, formats, and no field the spec
// doesn't declare.
func (s *Spec) CheckResponse(op Operation, status int, body []byte) []string {
	responses, _ := op.op["responses"].(map[string]any)
	r, ok := responses[fmt.Sprint(status)]
	if !ok {
		return []string{fmt.Sprintf("%s: no %d response in the spec", op, status)}
	}
	resp, _ := s.resolve(r).(map[string]any)
	content, _ := resp["content"].(map[string]any)
	media, ok := content["application/json"].(map[string]any)
	if !ok {
		return []string{fmt.Sprintf("%s: %d response isn't JSON in the spec", op, status)}
	}
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		return []string{fmt.Sprintf("%s: body isn't JSON: %v", op, err)}
	}
	return prefix(op.String()+": ", s.check(value, media["schema"], "$", true))
}

// ResponseHeaders are the headers the operation's response declares.
func (s *Spec) ResponseHeaders(op Operation, status int) []string {
	responses, _ := op.op["responses"].(map[string]any)
	resp, _ := s.resolve(responses[fmt.Sprint(status)]).(map[string]any)
	h, _ := resp["headers"].(map[string]any)
	var out []string
	for k := range h {
		out = append(out, k)
	}
	return out
}

func prefix(p string, errs []string) []string {
	for i := range errs {
		errs[i] = p + errs[i]
	}
	return errs
}

func (s *Spec) resolve(v any) any {
	for i := 0; i < 20; i++ {
		m, ok := v.(map[string]any)
		if !ok {
			return v
		}
		ref, ok := m["$ref"].(string)
		if !ok {
			return v
		}
		var cur any = s.doc
		for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			cm, _ := cur.(map[string]any)
			cur = cm[strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")]
		}
		v = cur
	}
	return v
}

// types is the schema's types; "null" included when it is nullable.
func (s *Spec) types(schema map[string]any) []string {
	var ts []string
	switch t := schema["type"].(type) {
	case string:
		ts = []string{t}
	case []any:
		for _, x := range t {
			if xs, ok := x.(string); ok {
				ts = append(ts, xs)
			}
		}
	}
	if n, _ := schema["nullable"].(bool); n {
		ts = append(ts, "null")
	}
	return ts
}

func typeOf(schema map[string]any) string {
	switch t := schema["type"].(type) {
	case string:
		return t
	case []any:
		for _, x := range t {
			if xs, ok := x.(string); ok && xs != "null" {
				return xs
			}
		}
	}
	return ""
}

// objectShape flattens allOf: the properties and required fields of the
// schema and all its allOf parts, and whether other keys are allowed.
func (s *Spec) objectShape(schema map[string]any) (props map[string]any, required []string, open bool) {
	props = map[string]any{}
	var walk func(map[string]any)
	walk = func(sc map[string]any) {
		for k, v := range mapOf(sc["properties"]) {
			props[k] = v
		}
		for _, r := range listOf(sc["required"]) {
			if rs, ok := r.(string); ok {
				required = append(required, rs)
			}
		}
		if ap, ok := sc["additionalProperties"]; ok && ap != false {
			open = true
		}
		for _, part := range listOf(sc["allOf"]) {
			if pm, ok := s.resolve(part).(map[string]any); ok {
				walk(pm)
			}
		}
	}
	walk(schema)
	return props, required, open
}

func mapOf(v any) map[string]any { m, _ := v.(map[string]any); return m }
func listOf(v any) []any         { l, _ := v.([]any); return l }

// check validates value against schema at path.
func (s *Spec) check(value any, schemaV any, path string, strict bool) []string {
	schema, ok := s.resolve(schemaV).(map[string]any)
	if !ok || len(schema) == 0 {
		return nil
	}
	types := s.types(schema)
	if value == nil {
		if slices.Contains(types, "null") || len(types) == 0 && schema["oneOf"] != nil && s.anyNull(schema) {
			return nil
		}
		if len(types) == 0 && schema["oneOf"] == nil && schema["anyOf"] == nil && schema["allOf"] == nil {
			return nil
		}
		if len(types) == 0 && s.anyNull(schema) {
			return nil
		}
		return []string{path + ": null isn't allowed"}
	}
	for _, key := range []string{"oneOf", "anyOf"} {
		alts := listOf(schema[key])
		if len(alts) == 0 {
			continue
		}
		var all []string
		matched := false
		for _, alt := range alts {
			errs := s.check(value, alt, path, strict)
			if len(errs) == 0 {
				matched = true
				break
			}
			all = append(all, errs...)
		}
		if !matched {
			return append([]string{path + ": matches none of " + key}, all...)
		}
	}

	var errs []string
	if e, ok := schema["enum"].([]any); ok {
		found := false
		for _, x := range e {
			if fmt.Sprint(x) == fmt.Sprint(value) {
				found = true
			}
		}
		if !found {
			errs = append(errs, fmt.Sprintf("%s: %v isn't one of %v", path, value, e))
		}
	}

	t := typeOf(schema)
	if t == "" && (schema["properties"] != nil || schema["allOf"] != nil) {
		t = "object"
	}
	switch t {
	case "object":
		obj, ok := value.(map[string]any)
		if !ok {
			return append(errs, path+": not an object")
		}
		props, required, open := s.objectShape(schema)
		for _, r := range required {
			if _, ok := obj[r]; !ok {
				errs = append(errs, fmt.Sprintf("%s: required field %q missing", path, r))
			}
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		ap := schema["additionalProperties"]
		for _, k := range keys {
			p, ok := props[k]
			if !ok {
				if apm, isMap := ap.(map[string]any); isMap {
					errs = append(errs, s.check(obj[k], apm, path+"."+k, strict)...)
				} else if strict && !open && len(props) > 0 {
					errs = append(errs, fmt.Sprintf("%s: field %q isn't in the spec", path, k))
				}
				continue
			}
			errs = append(errs, s.check(obj[k], p, path+"."+k, strict)...)
		}
		if len(props) == 0 {
			for _, part := range listOf(schema["allOf"]) {
				errs = append(errs, s.check(value, part, path, false)...)
			}
		}
	case "array":
		arr, ok := value.([]any)
		if !ok {
			return append(errs, path+": not an array")
		}
		for i, x := range arr {
			errs = append(errs, s.check(x, schema["items"], fmt.Sprintf("%s[%d]", path, i), strict)...)
		}
	case "string":
		str, ok := value.(string)
		if !ok {
			return append(errs, fmt.Sprintf("%s: %v is not a string", path, value))
		}
		switch schema["format"] {
		case "date":
			if _, err := time.Parse(time.DateOnly, str); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %q isn't a date", path, str))
			}
		case "date-time":
			if _, err := time.Parse(time.RFC3339, str); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %q isn't a date-time", path, str))
			}
		}
	case "integer", "number":
		f, ok := value.(float64)
		if !ok {
			return append(errs, fmt.Sprintf("%s: %v is not a number", path, value))
		}
		if t == "integer" && f != math.Trunc(f) {
			errs = append(errs, fmt.Sprintf("%s: %v is not an integer", path, value))
		}
		if m, ok := bound(schema["minimum"]); ok && f < m {
			errs = append(errs, fmt.Sprintf("%s: %v is less than %v", path, value, m))
		}
		if m, ok := bound(schema["maximum"]); ok && f > m {
			errs = append(errs, fmt.Sprintf("%s: %v is more than %v", path, value, m))
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			errs = append(errs, fmt.Sprintf("%s: %v is not a boolean", path, value))
		}
	}
	return errs
}

// bound reads a schema's minimum or maximum, which YAML gives as an int or a
// float.
func bound(v any) (float64, bool) {
	switch v := v.(type) {
	case int:
		return float64(v), true
	case float64:
		return v, true
	}
	return 0, false
}

// anyNull: a oneOf/anyOf/allOf that allows null.
func (s *Spec) anyNull(schema map[string]any) bool {
	for _, key := range []string{"oneOf", "anyOf", "allOf"} {
		for _, alt := range listOf(schema[key]) {
			am, _ := s.resolve(alt).(map[string]any)
			if slices.Contains(s.types(am), "null") {
				return true
			}
		}
	}
	return false
}
