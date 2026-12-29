package jsonschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	js "github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	Draft202012URI       = "https://json-schema.org/draft/2020-12/schema"
	StudentVisibleMarker = "x-student-visible"
)

var (
	ErrInvalidSchema    = errors.New("invalid Draft 2020-12 JSON Schema")
	ErrValidationFailed = errors.New("JSON document failed schema validation")
)

// ValidationIssue represents a single structured JSON Schema validation violation.
type ValidationIssue struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ValidationError wraps structured Draft 2020-12 validation issues.
type ValidationError struct {
	Issues []ValidationIssue
}

func (e *ValidationError) Error() string {
	if len(e.Issues) == 0 {
		return ErrValidationFailed.Error()
	}
	parts := make([]string, 0, len(e.Issues))
	for _, iss := range e.Issues {
		if iss.Path != "" {
			parts = append(parts, fmt.Sprintf("%s: %s", iss.Path, iss.Message))
		} else {
			parts = append(parts, iss.Message)
		}
	}
	return fmt.Sprintf("%s: %s", ErrValidationFailed.Error(), strings.Join(parts, "; "))
}

func (e *ValidationError) Unwrap() error {
	return ErrValidationFailed
}

// Schema is a compiled Draft 2020-12 JSON Schema validator.
type Schema struct {
	compiled *js.Schema
}

// CompileDraft202012 validates and compiles a Draft 2020-12 JSON Schema document.
// Non-Draft-2020-12 $schema declarations and malformed schema syntax are rejected.
func CompileDraft202012(rawSchema []byte) (*Schema, error) {
	if len(bytes.TrimSpace(rawSchema)) == 0 {
		return nil, fmt.Errorf("%w: empty schema", ErrInvalidSchema)
	}

	doc, err := js.UnmarshalJSON(bytes.NewReader(rawSchema))
	if err != nil {
		return nil, fmt.Errorf("%w: parse JSON: %v", ErrInvalidSchema, err)
	}

	// Enforce Draft 2020-12 meta-schema if $schema is explicitly provided.
	if obj, ok := doc.(map[string]any); ok {
		if rawURI, exists := obj["$schema"]; exists {
			uriStr, ok := rawURI.(string)
			if !ok {
				return nil, fmt.Errorf("%w: $schema must be a string", ErrInvalidSchema)
			}
			trimmed := strings.TrimRight(strings.TrimSpace(uriStr), "#")
			if trimmed != Draft202012URI {
				return nil, fmt.Errorf("%w: unsupported $schema %q (must be %q)", ErrInvalidSchema, uriStr, Draft202012URI)
			}
		}
	} else {
		// Schema root must be a JSON object (boolean schemas are not meaningful for problem/answer configs).
		return nil, fmt.Errorf("%w: root schema must be a JSON object", ErrInvalidSchema)
	}

	compiler := js.NewCompiler()
	compiler.DefaultDraft(js.Draft2020)
	const resourceURL = "simulsys://schema.json"
	if err := compiler.AddResource(resourceURL, doc); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSchema, err)
	}
	compiled, err := compiler.Compile(resourceURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSchema, err)
	}
	return &Schema{compiled: compiled}, nil
}

// ValidateJSON validates rawJSON against the compiled Draft 2020-12 schema.
func (s *Schema) ValidateJSON(rawJSON []byte) error {
	if s == nil || s.compiled == nil {
		return fmt.Errorf("%w: nil schema", ErrInvalidSchema)
	}
	val, err := js.UnmarshalJSON(bytes.NewReader(rawJSON))
	if err != nil {
		return &ValidationError{
			Issues: []ValidationIssue{{Path: "", Message: fmt.Sprintf("invalid JSON: %v", err)}},
		}
	}
	if err := s.compiled.Validate(val); err != nil {
		var ve *js.ValidationError
		if errors.As(err, &ve) {
			issues := flattenValidationErrors(ve)
			if len(issues) == 0 {
				issues = []ValidationIssue{{Path: "", Message: err.Error()}}
			}
			return &ValidationError{Issues: issues}
		}
		return &ValidationError{
			Issues: []ValidationIssue{{Path: "", Message: err.Error()}},
		}
	}
	return nil
}

func flattenValidationErrors(ve *js.ValidationError) []ValidationIssue {
	var out []ValidationIssue
	basic := ve.BasicOutput()
	if basic != nil {
		for _, unit := range basic.Errors {
			if unit.Error == nil {
				continue
			}
			msg := unit.Error.String()
			if msg == "" {
				continue
			}
			out = append(out, ValidationIssue{
				Path:    unit.InstanceLocation,
				Message: msg,
			})
		}
	}
	return out
}

// ProjectStudentVisible recursively extracts ONLY fields explicitly annotated with
// `"x-student-visible": true` according to schemaJSON (strict default-deny).
// Even if a parent array or object is annotated `"x-student-visible": true`, any nested
// child field lacking `"x-student-visible": true` (e.g., items[].answer_key) is strictly stripped.
func ProjectStudentVisible(schemaJSON, dataJSON []byte) ([]byte, error) {
	rootSchema, err := decodeJSONUseNumber(schemaJSON)
	if err != nil {
		return nil, fmt.Errorf("%w: decode schema: %v", ErrInvalidSchema, err)
	}
	rootMap, ok := rootSchema.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: root schema must be a JSON object", ErrInvalidSchema)
	}

	if len(bytes.TrimSpace(dataJSON)) == 0 {
		return []byte("{}"), nil
	}
	dataVal, err := decodeJSONUseNumber(dataJSON)
	if err != nil {
		return nil, fmt.Errorf("decode data JSON: %w", err)
	}

	p := &projector{root: rootMap, data: dataVal}
	projected := p.projectRoot(rootMap, dataVal)
	if projected == nil {
		return []byte("{}"), nil
	}
	out, err := json.Marshal(projected)
	if err != nil {
		return nil, fmt.Errorf("marshal projected public_problem_config: %w", err)
	}
	return out, nil
}

type projector struct {
	root map[string]any
	data any
}

func (p *projector) projectRoot(schema map[string]any, data any) any {
	resolved := p.resolve(schema, 0)
	if resolved == nil {
		return map[string]any{}
	}
	if obj, ok := data.(map[string]any); ok {
		return p.projectObjectChildren(resolved, obj, 0)
	}
	if hasStudentVisibleTrue(resolved) {
		val, ok := p.projectValue(resolved, data, 0)
		if ok {
			return val
		}
	}
	return map[string]any{}
}

// Conditions require a sibling or an absolute data pointer to match a mode
// or list of modes. Missing values and malformed conditions fail closed.
func (p *projector) visibleProperty(schema, data map[string]any) bool {
	if !hasStudentVisibleTrue(schema) {
		return false
	}
	raw, conditional := schema["x-student-visible-when"]
	if !conditional {
		return true
	}
	conditions, ok := raw.(map[string]any)
	if !ok || len(conditions) == 0 {
		return false
	}
	for key, val := range conditions {
		actual := data[key]
		if strings.HasPrefix(key, "/") {
			actual = lookupPointer(p.data, key[1:])
		}
		mode, ok := actual.(string)
		if !ok {
			return false
		}
		if modes, ok := val.([]any); ok {
			matched := false
			for _, allowed := range modes {
				s, ok := allowed.(string)
				if !ok {
					return false
				}
				matched = matched || mode == s
			}
			if !matched {
				return false
			}
		} else if mode != val {
			return false
		}
	}
	return true
}

// projectObjectChildren keeps ONLY keys whose schema explicitly sets `"x-student-visible": true`.
func (p *projector) projectObjectChildren(schema map[string]any, data map[string]any, depth int) map[string]any {
	out := make(map[string]any)
	if depth > 64 || schema == nil || data == nil {
		return out
	}

	props := p.collectProperties(schema, depth)
	for key, val := range data {
		propSchema, exists := props[key]
		if !exists {
			// Check additionalProperties ONLY if it is a schema explicitly annotated x-student-visible: true.
			if addSchema, ok := schema["additionalProperties"].(map[string]any); ok {
				addResolved := p.resolve(addSchema, depth+1)
				if addResolved != nil && p.visibleProperty(addResolved, data) {
					if projectedVal, keep := p.projectValue(addResolved, val, depth+1); keep {
						out[key] = projectedVal
					}
				}
			}
			continue
		}

		resolvedProp := p.resolve(propSchema, depth+1)
		if resolvedProp == nil || !p.visibleProperty(resolvedProp, data) {
			continue
		}
		if projectedVal, keep := p.projectValue(resolvedProp, val, depth+1); keep {
			out[key] = projectedVal
		}
	}
	return out
}

// projectValue projects a value whose schema has ALREADY been verified to have x-student-visible: true
// (or is an item inside an x-student-visible array).
func (p *projector) projectValue(schema map[string]any, data any, depth int) (any, bool) {
	if depth > 64 || schema == nil {
		return nil, false
	}
	resolved := p.resolve(schema, depth)
	if resolved == nil {
		return nil, false
	}
	if hasStudentVisibleFalse(resolved) {
		return nil, false
	}

	switch typed := data.(type) {
	case map[string]any:
		// Strict recursive default-deny: nested object fields MUST each carry x-student-visible: true.
		return p.projectObjectChildren(resolved, typed, depth+1), true

	case []any:
		items, _ := resolved["items"].(map[string]any)
		prefix, _ := resolved["prefixItems"].([]any)
		out := make([]any, 0, len(typed))
		for idx, elem := range typed {
			elemSchema := items
			if idx < len(prefix) {
				// A boolean prefix schema has no visible fields; items only applies after the prefix.
				elemSchema, _ = prefix[idx].(map[string]any)
			}
			if elemSchema == nil {
				// No schema describing array elements -> default-deny for objects; drop unknown objects.
				if _, isObj := elem.(map[string]any); isObj {
					continue
				}
				if _, isArr := elem.([]any); isArr {
					continue
				}
				out = append(out, elem)
				continue
			}
			resolvedElem := p.resolve(elemSchema, depth+1)
			if resolvedElem == nil || hasStudentVisibleFalse(resolvedElem) {
				continue
			}
			switch elemTyped := elem.(type) {
			case map[string]any:
				// Even though parent array is x-student-visible: true, object elements MUST strip unannotated fields!
				out = append(out, p.projectObjectChildren(resolvedElem, elemTyped, depth+1))
			case []any:
				if sub, keep := p.projectValue(resolvedElem, elemTyped, depth+1); keep {
					out = append(out, sub)
				}
			default:
				// Primitive element inside an x-student-visible: true array (e.g., options: ["A","B"]).
				out = append(out, elem)
			}
		}
		return out, true

	default:
		// Primitive (string, number, bool, nil).
		return data, true
	}
}

func (p *projector) collectProperties(schema map[string]any, depth int) map[string]map[string]any {
	props := make(map[string]map[string]any)
	if depth > 64 || schema == nil {
		return props
	}
	if rawProps, ok := schema["properties"].(map[string]any); ok {
		for k, v := range rawProps {
			// Boolean schemas declare a key too. Never apply additionalProperties to it.
			props[k], _ = v.(map[string]any)
		}
	}
	if allOf, ok := schema["allOf"].([]any); ok {
		for _, sub := range allOf {
			if sm, ok := sub.(map[string]any); ok {
				res := p.resolve(sm, depth+1)
				for k, v := range p.collectProperties(res, depth+1) {
					if _, exists := props[k]; !exists {
						props[k] = v
					}
				}
			}
		}
	}
	return props
}

// resolve follows local JSON Pointer "$ref" (e.g. "#/$defs/Foo") while preserving sibling annotations
// (like "x-student-visible": true on the referencing property, valid in Draft 2020-12!).
func (p *projector) resolve(schema map[string]any, depth int) map[string]any {
	if schema == nil || depth > 64 {
		return nil
	}
	refRaw, hasRef := schema["$ref"]
	if !hasRef {
		return schema
	}
	refStr, ok := refRaw.(string)
	if !ok || !strings.HasPrefix(refStr, "#/") {
		return schema
	}
	target, _ := lookupPointer(p.root, strings.TrimPrefix(refStr, "#/")).(map[string]any)
	if target == nil {
		return schema
	}
	resolvedTarget := p.resolve(target, depth+1)
	if resolvedTarget == nil {
		return schema
	}
	// Merge target with sibling keywords on schema (sibling wins, e.g. x-student-visible on property).
	merged := make(map[string]any, len(resolvedTarget)+len(schema))
	for k, v := range resolvedTarget {
		merged[k] = v
	}
	for k, v := range schema {
		if k == "$ref" {
			continue
		}
		merged[k] = v
	}
	return merged
}

func lookupPointer(cur any, ptr string) any {
	if ptr == "" {
		return cur
	}
	parts := strings.Split(ptr, "/")
	for _, rawSeg := range parts {
		seg := strings.ReplaceAll(strings.ReplaceAll(rawSeg, "~1", "/"), "~0", "~")
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur, ok = m[seg]
		if !ok {
			return nil
		}
	}
	return cur
}

func hasStudentVisibleTrue(schema map[string]any) bool {
	if schema == nil {
		return false
	}
	v, ok := schema[StudentVisibleMarker]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	return ok && b
}

func hasStudentVisibleFalse(schema map[string]any) bool {
	if schema == nil {
		return false
	}
	v, ok := schema[StudentVisibleMarker]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	return ok && !b
}

func decodeJSONUseNumber(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}
