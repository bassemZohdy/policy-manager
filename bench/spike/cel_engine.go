package main

import (
	"fmt"

	"github.com/google/cel-go/cel"
)

type celEngine struct{ env *cel.Env }

func NewCELEngine() Engine {
	env, err := cel.NewEnv(
		cel.Variable("input", cel.MapType(cel.StringType, cel.DynType)),
	)
	if err != nil {
		panic(err)
	}
	return &celEngine{env: env}
}

func (e *celEngine) Name() string { return "CEL (cel-go)" }

func (e *celEngine) Capabilities() Capabilities {
	return Capabilities{
		Language:        "cel",
		Version:         "cel-go " + depVersion("github.com/google/cel-go"),
		CostLimits:      "yes: cost estimation API and a cost budget on the program",
		StaticTypeCheck: true,
		Notes:           "static type check runs against declared types; the spike declares input as map(string, dyn), so field-level typing is dynamic here. Schema-to-proto/type mapping is available and is the follow-up design work (P0-12).",
	}
}

type celCompiled struct{ prg cel.Program }

func (e *celEngine) Compile(src string) (Compiled, error) {
	ast, iss := e.env.Compile(src)
	if iss != nil && iss.Err() != nil {
		return nil, fmt.Errorf("compile: %w", iss.Err())
	}
	prg, err := e.env.Program(ast)
	if err != nil {
		return nil, err
	}
	return celCompiled{prg: prg}, nil
}

func (c celCompiled) Evaluate(input map[string]any) (bool, error) {
	out, _, err := c.prg.Eval(map[string]any{"input": input})
	if err != nil {
		return false, err
	}
	b, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("non-bool result %T", out.Value())
	}
	return b, nil
}
