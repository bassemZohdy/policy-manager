package evaluator

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"
)

// Scripted is an evaluator for tests and conformance vectors (FR-6.15).
// What it answers is written in the leaf's params, so a vector is complete
// in itself:
//
//	params:
//	  script:
//	    - when: { tool: shell }         # every listed input field equals the value
//	      result: { status: FIRED, outcome: DENY, reason: No shell }
//	    - when: { tool: slow }
//	      delayMs: 200                  # answers after the delay, or when the deadline ends
//	    - when: { tool: broken }
//	      error: the service said no
//	    - result: { status: FIRED, outcome: ALLOW }   # no when: every other input
//
// An input no entry matches is NOT_APPLICABLE.
type Scripted struct {
	Name string
	Type string
}

func (s Scripted) Capabilities() Capabilities {
	return Capabilities{InterfaceVersion: InterfaceVersion, Name: s.Name, Type: s.Type, Deterministic: true, Version: "scripted"}
}

func (s Scripted) Evaluate(ctx context.Context, req Request) (Result, error) {
	script, _ := req.Params["script"].([]any)
	for _, e := range script {
		entry, _ := e.(map[string]any)
		when, _ := entry["when"].(map[string]any)
		matches := true
		for field, want := range when {
			if !reflect.DeepEqual(fmt.Sprint(req.Input[field]), fmt.Sprint(want)) {
				matches = false
				break
			}
		}
		if !matches {
			continue
		}
		if ms, ok := number(entry["delayMs"]); ok {
			select {
			case <-ctx.Done():
				return Result{}, ctx.Err()
			case <-time.After(time.Duration(ms) * time.Millisecond):
			}
		}
		if msg, ok := entry["error"].(string); ok {
			return Result{}, errors.New(msg)
		}
		res, _ := entry["result"].(map[string]any)
		out := Result{Status: NotApplicable}
		if s, ok := res["status"].(string); ok {
			out.Status = s
		}
		out.Outcome = res["outcome"]
		out.Reason, _ = res["reason"].(string)
		if obs, ok := res["obligations"].([]any); ok {
			for _, o := range obs {
				if m, ok := o.(map[string]any); ok {
					out.Obligations = append(out.Obligations, m)
				}
			}
		}
		return out, nil
	}
	return Result{Status: NotApplicable}, nil
}

func number(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		return int64(n), true
	case interface{ Int64() (int64, error) }:
		i, err := n.Int64()
		return i, err == nil
	}
	return 0, false
}
