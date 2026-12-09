package main

import (
	"context"
	"fmt"

	"github.com/open-policy-agent/opa/v1/rego"
)

type regoEngine struct{}

func NewRegoEngine() Engine { return &regoEngine{} }

func (e *regoEngine) Name() string { return "Rego (OPA, in-process)" }

func (e *regoEngine) Capabilities() Capabilities {
	return Capabilities{
		Language:        "rego",
		Version:         "open-policy-agent/opa " + depVersion("github.com/open-policy-agent/opa"),
		CostLimits:      "partial: evaluation time limit and term size limit, no per-condition cost model",
		StaticTypeCheck: false,
		Notes:           "a full policy language with its own evaluator. Boolean composition is body-level, so and/or/not render through helper functions in the module preamble; membership renders through internal.member_2. Missing input paths produce 'undefined', which the harness maps to ErrUndefined — Rego cannot distinguish undefined from false in a plain comparison.",
	}
}

type regoCompiled struct {
	pq rego.PreparedEvalQuery
}

func (e *regoEngine) Compile(src string) (Compiled, error) {
	pq, err := rego.New(
		rego.Query("result = ("+src+")"),
		rego.Module("spike.rego", regoModule),
	).PrepareForEval(context.Background())
	if err != nil {
		return nil, err
	}
	return &regoCompiled{pq: pq}, nil
}

func (c *regoCompiled) Evaluate(input map[string]any) (bool, error) {
	rs, err := c.pq.Eval(context.Background(), rego.EvalInput(input))
	if err != nil {
		return false, err
	}
	if len(rs) == 0 {
		return false, ErrUndefined
	}
	b, ok := rs[0].Bindings["result"].(bool)
	if !ok {
		return false, fmt.Errorf("non-bool result %T", rs[0].Bindings["result"])
	}
	return b, nil
}
