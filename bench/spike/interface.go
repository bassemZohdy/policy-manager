package main

import "errors"

// ErrUndefined marks a condition whose evaluation is undefined rather than
// false (Rego semantics). It maps to INDETERMINATE in the task model.
var ErrUndefined = errors.New("undefined result")

// Compiled is a condition compiled once, ready for repeated evaluation.
type Compiled interface {
	Evaluate(input map[string]any) (bool, error)
}

// Capabilities reports what an engine supports, per ADR-015.
type Capabilities struct {
	Language        string
	Version         string
	CostLimits      string
	StaticTypeCheck bool
	Notes           string
}

// Engine is the prototype condition-engine interface from ADR-015:
// compile once (publish time), evaluate on the decision path, errors as values.
type Engine interface {
	Name() string
	Capabilities() Capabilities
	Compile(src string) (Compiled, error)
}

// Converter reports engines that must convert the plain input map into their
// own values on every evaluation (ADR-015 item 7: the conversion cost is
// measured separately from evaluation).
type Converter interface {
	Convert(input map[string]any) error
}

// NullCompiled measures the interface boundary itself: one indirect call and
// a passthrough, with no engine work behind it.
type NullCompiled struct{}

func (NullCompiled) Evaluate(map[string]any) (bool, error) { return false, nil }

func directNull(map[string]any) (bool, error) { return false, nil }
