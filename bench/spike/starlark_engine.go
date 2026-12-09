package main

import (
	"fmt"
	"regexp"

	"go.starlark.net/starlark"
)

type starlarkEngine struct{}

func NewStarlarkEngine() Engine { return &starlarkEngine{} }

func (e *starlarkEngine) Name() string { return "Starlark (starlark-go)" }

func (e *starlarkEngine) Capabilities() Capabilities {
	return Capabilities{
		Language:        "starlark",
		Version:         "go.starlark.net " + depVersion("go.starlark.net"),
		CostLimits:      "yes: thread.SetMaxExecutionSteps (used here, 1M steps per evaluation) and memory limits",
		StaticTypeCheck: false,
		Notes:           "hermetic and deterministic, but a full programming language; regex support is not in the core (the harness predeclares a matches() builtin).",
	}
}

func starlarkPredeclared() starlark.StringDict {
	return starlark.StringDict{
		"matches": starlark.NewBuiltin("matches", func(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			if len(args) != 2 {
				return nil, fmt.Errorf("matches: want 2 args")
			}
			s, ok := starlark.AsString(args[0])
			if !ok {
				return nil, fmt.Errorf("matches: first arg must be a string")
			}
			re, ok := starlark.AsString(args[1])
			if !ok {
				return nil, fmt.Errorf("matches: second arg must be a string")
			}
			okb, err := regexp.MatchString(re, s)
			if err != nil {
				return nil, err
			}
			return starlark.Bool(okb), nil
		}),
	}
}

type starlarkCompiled struct {
	fn *starlark.Function
}

func (e *starlarkEngine) Compile(src string) (Compiled, error) {
	thread := &starlark.Thread{Name: "compile"}
	globals, err := starlark.ExecFile(thread, "cond.star", src, starlarkPredeclared())
	if err != nil {
		return nil, err
	}
	fn, ok := globals["_cond"].(*starlark.Function)
	if !ok {
		return nil, fmt.Errorf("compiled source defines no _cond function")
	}
	return starlarkCompiled{fn: fn}, nil
}

// toStarlark converts the plain input map into Starlark values. The cost of
// this conversion is measured separately (Convert).
func toStarlark(v any) (starlark.Value, error) {
	switch t := v.(type) {
	case nil:
		return starlark.None, nil
	case bool:
		return starlark.Bool(t), nil
	case int:
		return starlark.MakeInt(t), nil
	case int64:
		return starlark.MakeInt64(t), nil
	case float64:
		return starlark.Float(t), nil
	case string:
		return starlark.String(t), nil
	case []any:
		list := starlark.NewList(make([]starlark.Value, len(t)))
		for i, e := range t {
			ev, err := toStarlark(e)
			if err != nil {
				return nil, err
			}
			list.SetIndex(i, ev)
		}
		return list, nil
	case map[string]any:
		dict := starlark.NewDict(len(t))
		for k, e := range t {
			ev, err := toStarlark(e)
			if err != nil {
				return nil, err
			}
			if err := dict.SetKey(starlark.String(k), ev); err != nil {
				return nil, err
			}
		}
		return dict, nil
	default:
		return nil, fmt.Errorf("unsupported input value %T", v)
	}
}

func (c starlarkCompiled) Evaluate(input map[string]any) (bool, error) {
	in, err := toStarlark(input)
	if err != nil {
		return false, err
	}
	thread := &starlark.Thread{Name: "eval"}
	thread.SetMaxExecutionSteps(1_000_000)
	out, err := starlark.Call(thread, c.fn, starlark.Tuple{in}, nil)
	if err != nil {
		return false, err
	}
	b, ok := out.(starlark.Bool)
	if !ok {
		return false, fmt.Errorf("non-bool result %T", out)
	}
	return bool(b), nil
}

func (c starlarkCompiled) Convert(input map[string]any) error {
	_, err := toStarlark(input)
	return err
}
