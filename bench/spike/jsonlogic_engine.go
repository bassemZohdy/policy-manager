package main

import (
	"encoding/json"
	"fmt"

	"github.com/diegoholiveira/jsonlogic/v3"
)

type jsonlogicEngine struct{}

func NewJSONLogicEngine() Engine { return &jsonlogicEngine{} }

func (e *jsonlogicEngine) Name() string { return "JSONLogic (PaesslerAG)" }

func (e *jsonlogicEngine) Capabilities() Capabilities {
	return Capabilities{
		Language:        "jsonlogic",
		Version:         "diegoholiveira/jsonlogic " + depVersion("github.com/diegoholiveira/jsonlogic/v3"),
		CostLimits:      "none: no compile step, no cost model, evaluation terminates by construction but unbounded rules can nest deeply",
		StaticTypeCheck: false,
		Notes:           "rules are JSON, so they map 1:1 from a visual builder, but the language is untyped and silently maps missing paths to null; string regex, length and startswith/endswith have no expression (capability gaps in the corpus).",
	}
}

type jsonlogicCompiled struct {
	rule *jsonlogic.Rule
}

func (e *jsonlogicEngine) Compile(src string) (Compiled, error) {
	var rule any
	if err := json.Unmarshal([]byte(src), &rule); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	r, err := jsonlogic.Prepare(rule)
	if err != nil {
		return nil, fmt.Errorf("prepare: %w", err)
	}
	return jsonlogicCompiled{rule: r}, nil
}

// Evaluate applies the rule and converts the result with JavaScript
// truthiness, which is JSONLogic's semantics for non-boolean results.
// The port only accepts JSON-compatible values, so the input is normalized
// (ints to floats) on every evaluation; that cost is measured separately.
func (c jsonlogicCompiled) Evaluate(input map[string]any) (bool, error) {
	out, err := c.rule.Apply(normalizeJSON(input))
	if err != nil {
		return false, err
	}
	switch t := out.(type) {
	case bool:
		return t, nil
	case nil:
		return false, nil
	case float64:
		return t != 0, nil
	case string:
		return t != "", nil
	default:
		return true, nil
	}
}

func normalizeJSON(v any) any {
	switch t := v.(type) {
	case int:
		return float64(t)
	case int64:
		return float64(t)
	case float64, string, bool, nil:
		return v
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = normalizeJSON(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[k] = normalizeJSON(e)
		}
		return out
	default:
		return v
	}
}

func (c jsonlogicCompiled) Convert(input map[string]any) error {
	normalizeJSON(input)
	return nil
}
