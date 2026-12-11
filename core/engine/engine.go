// Package engine defines the condition-engine interface (ADR-015,
// spec/engine-interface.md). An engine compiles the expressions of one
// condition language once and evaluates them on the decision path:
// thread-safe, deterministic, free of side effects, errors as values.
//
// Values cross this boundary as plain data only: nil, bool, int64, float64,
// string, []any and map[string]any. There is no shared value type between
// engines; each adapter converts in Prepare and the cost is measured
// (NFR-14).
package engine

import "fmt"

// InterfaceVersion is the version of this contract. It changes when the
// interface changes incompatibly.
const InterfaceVersion = 1

// ResultKind says what an expression is compiled for.
type ResultKind int

const (
	// Condition is a rule's `when`. Its result must be a boolean; Core
	// treats any other result as an evaluation error.
	Condition ResultKind = iota
	// Value is a rule's `outcomeExpr`. Its result is a plain value.
	Value
)

// Capabilities is what an engine reports about itself.
type Capabilities struct {
	// InterfaceVersion is the version of this contract the engine was
	// built against; set it to engine.InterfaceVersion.
	InterfaceVersion int `json:"interfaceVersion"`
	// Language and major version the engine implements, for example cel@1.
	Language string `json:"language"`
	// Implementation name, unique per language, for example cel-go.
	Implementation string `json:"implementation"`
	// ImplementationVersion is informational.
	ImplementationVersion string `json:"implementationVersion,omitempty"`
	// TypedInputs: Compile uses the input schema to type-check field access.
	TypedInputs bool `json:"typedInputs"`
	// StaticResultCheck: Compile rejects a condition whose result type is
	// known not to be boolean.
	StaticResultCheck bool `json:"staticResultCheck"`
	// CostLimit is the evaluation cost budget in the language's own
	// units, 0 when evaluation is bounded by construction. The budget is
	// part of the language version, never operational configuration,
	// because exceeding it is an error and so changes a decision.
	CostLimit uint64 `json:"costLimit"`
	// FieldDependencies: Compiled.Fields reports the input fields read.
	FieldDependencies bool `json:"fieldDependencies"`
	// SerializableProgram: the compiled form can be serialized. No
	// Phase 1 engine does; bundles carry source text.
	SerializableProgram bool `json:"serializableProgram"`
}

// CompileError is one problem in an expression, with its location in the
// source text (1-based; 0 when unknown).
type CompileError struct {
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
	Message string `json:"message"`
}

func (e CompileError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%d:%d: %s", e.Line, e.Column, e.Message)
	}
	return e.Message
}

// Input is an input converted by Engine.Prepare for use by that engine's
// compiled expressions. It is opaque to Core and never shared between
// engines.
type Input any

// Engine is one implementation of one condition language.
type Engine interface {
	Capabilities() Capabilities
	// Compile checks and compiles one expression. inputSchema is the
	// policy's inputSchema as plain data (it may be ignored by engines
	// without typed inputs). Compile runs when a policy is validated or a
	// bundle is loaded, never on the decision path. It returns either a
	// compiled expression or at least one CompileError.
	Compile(source string, kind ResultKind, inputSchema map[string]any) (Compiled, []CompileError)
	// Prepare converts a decision input (plain values) for evaluation. It
	// is called once per decision, and the result is passed to every
	// expression of the policy. It must not retain or modify input.
	Prepare(input map[string]any) (Input, error)
}

// Compiled is an expression ready for repeated, concurrent evaluation.
type Compiled interface {
	// Evaluate returns a plain value or an error. It never panics, has no
	// side effects and returns the same result for the same input. An
	// error is a value: Core maps it to INDETERMINATE (ADR-011).
	Evaluate(in Input) (any, error)
	// Fields lists the input paths the expression reads, such as
	// input.user.role, when the engine reports FieldDependencies.
	Fields() []string
}

// Resolver finds the engine that runs a language. Core depends on this,
// not on a concrete registry.
type Resolver interface {
	EngineFor(language string) (Engine, bool)
	Languages() []string
}

// Single is a Resolver over one engine, for tests and tools.
type Single struct{ Engine Engine }

// EngineFor implements Resolver.
func (s Single) EngineFor(language string) (Engine, bool) {
	if s.Engine.Capabilities().Language == language {
		return s.Engine, true
	}
	return nil, false
}

// Languages implements Resolver.
func (s Single) Languages() []string { return []string{s.Engine.Capabilities().Language} }

// Comparison is one comparison of an input field with constants.
type Comparison struct {
	// Field is the input path, for example input.user.tier.
	Field string
	// Op is ==, !=, <, <=, >, >= or in.
	Op string
	// Values holds the constants: one, or the list for in. A constant is a
	// string, a bool, an int64 or a float64.
	Values []any
}

// Simple is a condition of the form c1 && c2 && ..., where every c is a
// Comparison. A condition with no terms is always true; Never marks one
// that is the constant false.
type Simple struct {
	Never bool
	Terms []Comparison
}

// Describer is optional. An engine that implements it lets Core reason
// about conditions without evaluating them: which rules can never fire,
// which overlap, and what no rule covers (FR-2.10). It also lets an editor
// show such a condition as fields and values instead of text (FR-2.9).
type Describer interface {
	// Describe returns the condition in Simple form. ok is false when the
	// condition has any other form, or does not parse; nothing is then
	// known about it.
	Describe(source string) (simple Simple, ok bool)
}
