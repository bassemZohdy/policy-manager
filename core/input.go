package core

import (
	"encoding/json"
	"math"
)

// typeNode is the part of an inputSchema that decides how a JSON number is
// presented to the condition language (spec/policy.md, "Input value
// model"): a field declared `type: number` is always a double, a field
// declared `type: integer` is always an integer, and any other number is an
// integer when its value is integral and within ±2^53, else a double.
// Only type, properties and items are followed; composition keywords
// ($ref, allOf, oneOf, ...) leave the value-based rule in force.
type typeNode struct {
	number     bool // type: number
	integer    bool // type: integer
	properties map[string]*typeNode
	items      *typeNode
}

func typesOf(schema map[string]any) *typeNode {
	if schema == nil {
		return nil
	}
	n := &typeNode{}
	switch t := schema["type"].(type) {
	case string:
		n.number, n.integer = t == "number", t == "integer"
	case []any:
		for _, e := range t {
			n.number = n.number || e == "number"
			n.integer = n.integer || e == "integer"
		}
		n.integer = n.integer && !n.number
	}
	if props, ok := schema["properties"].(map[string]any); ok {
		for name, sub := range props {
			if m, ok := sub.(map[string]any); ok {
				if c := typesOf(m); c != nil {
					if n.properties == nil {
						n.properties = map[string]*typeNode{}
					}
					n.properties[name] = c
				}
			}
		}
	}
	if items, ok := schema["items"].(map[string]any); ok {
		n.items = typesOf(items)
	}
	if !n.number && !n.integer && n.properties == nil && n.items == nil {
		return nil
	}
	return n
}

// normalizeInput converts a decoded request input into plain values for
// the engine, typed by the schema as described on typeNode. The input is
// not modified.
func normalizeInput(v any, t *typeNode) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			var sub *typeNode
			if t != nil {
				sub = t.properties[k]
			}
			out[k] = normalizeInput(e, sub)
		}
		return out
	case []any:
		out := make([]any, len(x))
		var sub *typeNode
		if t != nil {
			sub = t.items
		}
		for i, e := range x {
			out[i] = normalizeInput(e, sub)
		}
		return out
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return x.String()
		}
		return typedNumber(f, t)
	case float64:
		return typedNumber(x, t)
	case float32:
		return typedNumber(float64(x), t)
	case int:
		return typedNumber(float64(x), t)
	case int32:
		return typedNumber(float64(x), t)
	case int64:
		if t != nil && t.number {
			return float64(x)
		}
		return x
	}
	return v
}

func typedNumber(f float64, t *typeNode) any {
	if t != nil && t.number {
		return f
	}
	if t != nil && t.integer && f == math.Trunc(f) && math.Abs(f) < math.MaxInt64 {
		return int64(f)
	}
	return plainNumber(f)
}

// PlainInput converts a decoded input into the plain values an engine
// receives, typed by inputSchema (see typeNode). It is exported for the
// conformance runner and for tools; Evaluate applies it itself.
func PlainInput(inputSchema map[string]any, input map[string]any) map[string]any {
	if input == nil {
		input = map[string]any{}
	}
	return normalizeInput(input, typesOf(inputSchema)).(map[string]any)
}
