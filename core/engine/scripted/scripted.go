// Package scripted is the scripted test engine (ADR-015 decision 8,
// FR-6.15). It implements the language scripted@1, whose expressions name a
// preset result carried in the input:
//
//	conditions.<name>   the value of input.conditions.<name>
//	values.<name>       the value of input.values.<name>
//
// A name that is absent from the input is an evaluation error. This lets
// combinators, defaults and INDETERMINATE be tested without a real
// language: the test presets true, false, an error or a value per name.
package scripted

import (
	"fmt"
	"regexp"

	"github.com/bassemZohdy/policy-manager/core/engine"
)

// Language is the language this engine implements.
const Language = "scripted@1"

var sourcePattern = regexp.MustCompile(`^(conditions|values)\.([a-z][a-z0-9_]*)$`)

// Engine is the scripted engine. The zero value is ready to use.
type Engine struct{}

// New returns the scripted engine.
func New() Engine { return Engine{} }

// Capabilities implements engine.Engine.
func (Engine) Capabilities() engine.Capabilities {
	return engine.Capabilities{InterfaceVersion: engine.InterfaceVersion, Language: Language, Implementation: "scripted", ImplementationVersion: "1", FieldDependencies: true}
}

type compiled struct{ group, name string }

// Compile implements engine.Engine.
func (Engine) Compile(source string, kind engine.ResultKind, _ map[string]any) (engine.Compiled, []engine.CompileError) {
	m := sourcePattern.FindStringSubmatch(source)
	if m == nil {
		return nil, []engine.CompileError{{Line: 1, Column: 1, Message: "expected conditions.<name> or values.<name>"}}
	}
	return compiled{group: m[1], name: m[2]}, nil
}

// Prepare implements engine.Engine. The scripted engine reads the plain
// input directly.
func (Engine) Prepare(input map[string]any) (engine.Input, error) { return input, nil }

func (c compiled) Evaluate(in engine.Input) (any, error) {
	input, _ := in.(map[string]any)
	group, ok := input[c.group].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("no preset %s in the input", c.group)
	}
	v, ok := group[c.name]
	if !ok {
		return nil, fmt.Errorf("no preset result for %s.%s", c.group, c.name)
	}
	return v, nil
}

func (c compiled) Fields() []string { return []string{"input." + c.group + "." + c.name} }
