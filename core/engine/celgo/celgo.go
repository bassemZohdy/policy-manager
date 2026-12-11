// Package celgo is the reference engine for the language cel@1 (ADR-009):
// an adapter from the engine interface to github.com/google/cel-go.
//
// cel@1 is the CEL standard library and macros plus the strings extension
// (version 4), with one variable in scope, `input`, typed map(string, dyn).
// There is no clock, no randomness and no I/O. Evaluation has a cost budget
// of CostLimit CEL cost units; exceeding it is an evaluation error.
package celgo

import (
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"

	"github.com/google/cel-go/cel"
	celast "github.com/google/cel-go/common/ast"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/common/types/ref"
	"github.com/google/cel-go/common/types/traits"
	"github.com/google/cel-go/ext"

	"github.com/bassemZohdy/policy-manager/core/engine"
)

// Language is the language this engine implements.
const Language = "cel@1"

// CostLimit is the evaluation budget of one cel@1 expression, in CEL cost
// units. It belongs to the language version (see engine.Capabilities).
const CostLimit = 1_000_000

// Engine is the cel-go adapter. It is safe for concurrent use.
type Engine struct {
	env *cel.Env
}

// New builds the cel@1 environment.
func New() (*Engine, error) {
	env, err := cel.NewEnv(
		cel.Variable("input", cel.MapType(cel.StringType, cel.DynType)),
		cel.CustomTypeAdapter(sortedAdapter{types.DefaultTypeAdapter}),
		ext.Strings(ext.StringsVersion(4)),
	)
	if err != nil {
		return nil, fmt.Errorf("celgo: %w", err)
	}
	return &Engine{env: env}, nil
}

// MustNew is New for package-level setup; the environment is static, so
// an error is a programming mistake.
func MustNew() *Engine {
	e, err := New()
	if err != nil {
		panic(err)
	}
	return e
}

// Capabilities implements engine.Engine.
func (*Engine) Capabilities() engine.Capabilities {
	return engine.Capabilities{
		InterfaceVersion:      engine.InterfaceVersion,
		Language:              Language,
		Implementation:        "cel-go",
		ImplementationVersion: "0.30.0",
		TypedInputs:           false,
		StaticResultCheck:     true,
		CostLimit:             CostLimit,
		FieldDependencies:     true,
	}
}

type compiled struct {
	program cel.Program
	fields  []string
}

// Compile implements engine.Engine.
func (e *Engine) Compile(source string, kind engine.ResultKind, _ map[string]any) (engine.Compiled, []engine.CompileError) {
	ast, issues := e.env.Compile(source)
	if issues != nil && issues.Err() != nil {
		var out []engine.CompileError
		for _, ce := range issues.Errors() {
			out = append(out, engine.CompileError{Line: ce.Location.Line(), Column: ce.Location.Column() + 1, Message: ce.Message})
		}
		if len(out) == 0 {
			out = append(out, engine.CompileError{Message: issues.Err().Error()})
		}
		return nil, out
	}
	if kind == engine.Condition {
		if t := ast.OutputType(); !t.IsExactType(cel.BoolType) && t.Kind() != types.DynKind {
			return nil, []engine.CompileError{{Line: 1, Column: 1, Message: fmt.Sprintf("a condition must be a boolean expression, this one is of type %s", t)}}
		}
	}
	program, err := e.env.Program(ast, cel.CostLimit(CostLimit), cel.EvalOptions(cel.OptOptimize))
	if err != nil {
		return nil, []engine.CompileError{{Message: err.Error()}}
	}
	return &compiled{program: program, fields: fieldsOf(ast)}, nil
}

// fieldsOf collects the select chains rooted at `input`, for example
// input.user.role. Index access with a constant string key counts too.
func fieldsOf(ast *cel.Ast) []string {
	seen := map[string]bool{}
	var path func(e celast.Expr) (string, bool)
	path = func(e celast.Expr) (string, bool) {
		switch e.Kind() {
		case celast.IdentKind:
			if e.AsIdent() == "input" {
				return "input", true
			}
		case celast.SelectKind:
			if p, ok := path(e.AsSelect().Operand()); ok {
				return p + "." + e.AsSelect().FieldName(), true
			}
		}
		return "", false
	}
	root := celast.NavigateAST(ast.NativeRep())
	for _, n := range celast.MatchDescendants(root, celast.KindMatcher(celast.SelectKind)) {
		if p, ok := path(n); ok {
			seen[p] = true
		}
	}
	// Keep only the longest chains: input.user is implied by input.user.role.
	var out []string
	for p := range seen {
		longest := true
		for q := range seen {
			if q != p && strings.HasPrefix(q, p+".") {
				longest = false
				break
			}
		}
		if longest {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// sortedAdapter adapts plain maps so that iterating one visits its keys in
// sorted order. CEL leaves map iteration order unspecified and cel-go
// follows Go's randomized order, which would make expressions such as
// input.m.map(k, k) non-deterministic (ADR-004, NFR-6).
type sortedAdapter struct{ base types.Adapter }

func (a sortedAdapter) NativeToValue(value any) ref.Val {
	if m, ok := value.(map[string]any); ok {
		return sortedMap{Mapper: types.NewStringInterfaceMap(a, m), m: m}
	}
	return a.base.NativeToValue(value)
}

type sortedMap struct {
	traits.Mapper
	m map[string]any
}

func (s sortedMap) Iterator() traits.Iterator {
	keys := make([]string, 0, len(s.m))
	for k := range s.m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return &keyIterator{keys: keys}
}

type keyIterator struct {
	keys []string
	next int
}

func (it *keyIterator) HasNext() ref.Val { return types.Bool(it.next < len(it.keys)) }
func (it *keyIterator) Next() ref.Val {
	if it.next >= len(it.keys) {
		return nil
	}
	it.next++
	return types.String(it.keys[it.next-1])
}
func (it *keyIterator) ConvertToNative(reflect.Type) (any, error) {
	return nil, fmt.Errorf("an iterator has no native form")
}
func (it *keyIterator) ConvertToType(ref.Type) ref.Val {
	return types.NewErr("an iterator cannot be converted")
}
func (it *keyIterator) Equal(ref.Val) ref.Val { return types.False }
func (it *keyIterator) Type() ref.Type        { return types.IteratorType }
func (it *keyIterator) Value() any            { return nil }

// Prepare implements engine.Engine. cel-go adapts plain Go maps, slices
// and scalars lazily, so the activation only wraps the input.
func (*Engine) Prepare(input map[string]any) (engine.Input, error) {
	return map[string]any{"input": input}, nil
}

func (c *compiled) Fields() []string { return c.fields }

func (c *compiled) Evaluate(in engine.Input) (result any, err error) {
	// cel-go reports evaluation errors as values; the recover is a last
	// line of defence so that no engine fault can escape as a panic.
	defer func() {
		if r := recover(); r != nil {
			result, err = nil, fmt.Errorf("evaluation failed: %v", r)
		}
	}()
	val, _, evalErr := c.program.Eval(in)
	if evalErr != nil {
		return nil, evalErr
	}
	return toPlain(val)
}

// toPlain converts a CEL value to the plain value model. Values with no
// plain form (bytes, timestamps, durations, types, NaN, infinities, maps
// with non-string keys) are errors: an outcome must be JSON-like data.
func toPlain(v ref.Val) (any, error) {
	switch x := v.(type) {
	case types.Null:
		return nil, nil
	case types.Bool:
		return bool(x), nil
	case types.Int:
		return int64(x), nil
	case types.Uint:
		if uint64(x) > math.MaxInt64 {
			return nil, fmt.Errorf("unsigned value %d does not fit a plain integer", uint64(x))
		}
		return int64(x), nil
	case types.Double:
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("%v is not a plain number", f)
		}
		return f, nil
	case types.String:
		return string(x), nil
	case *types.Err:
		return nil, x
	}
	switch x := v.(type) {
	case traits.Lister:
		size, ok := x.Size().(types.Int)
		if !ok {
			return nil, fmt.Errorf("list of unknown size")
		}
		out := make([]any, 0, int(size))
		for i := types.Int(0); i < size; i++ {
			e, err := toPlain(x.Get(i))
			if err != nil {
				return nil, err
			}
			out = append(out, e)
		}
		return out, nil
	case traits.Mapper:
		out := map[string]any{}
		it := x.Iterator()
		for it.HasNext() == types.True {
			k := it.Next()
			ks, ok := k.(types.String)
			if !ok {
				return nil, fmt.Errorf("map key %v is not a string", k)
			}
			e, err := toPlain(x.Get(k))
			if err != nil {
				return nil, err
			}
			out[string(ks)] = e
		}
		return out, nil
	}
	return nil, fmt.Errorf("a value of type %s has no plain form", typeName(v))
}

func typeName(v ref.Val) string {
	if v == nil {
		return "nil"
	}
	if t := v.Type(); t != nil {
		return t.TypeName()
	}
	return reflect.TypeOf(v).String()
}
