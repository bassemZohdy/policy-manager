package conformance

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/spec"
)

// RunLanguageVectors runs the language-layer suites of the engine's
// language against the engine. A language without language vectors
// reports zero cases; the gate decides whether that is acceptable.
func RunLanguageVectors(e engine.Engine) Report {
	language := e.Capabilities().Language
	rep := Report{Language: language}
	fail := func(suite, name, format string, a ...any) {
		rep.Failures = append(rep.Failures, Failure{Suite: suite, Case: name, Message: fmt.Sprintf(format, a...)})
	}
	files, err := listSuites("conformance/language")
	if err != nil {
		return rep
	}
	for _, f := range files {
		if !strings.HasPrefix(f, "conformance/language/"+language+"/") {
			continue
		}
		doc, err := spec.ReadDoc(f)
		if err != nil {
			fail(f, "", "%v", err)
			continue
		}
		suite := doc.(map[string]any)
		suiteName := suite["suite"].(string)
		suiteSchema, _ := suite["inputSchema"].(map[string]any)
		for _, c := range suite["cases"].([]any) {
			cs := c.(map[string]any)
			rep.Cases++
			name := cs["name"].(string)
			schema, ok := cs["inputSchema"].(map[string]any)
			if !ok {
				schema = suiteSchema
			}
			if schema == nil {
				schema = map[string]any{"type": "object"}
			}
			input, _ := cs["input"].(map[string]any)
			expect := cs["expect"].(map[string]any)
			kind := engine.Value
			if cs["kind"] == "condition" {
				kind = engine.Condition
			}
			got := EvaluateAs(e, kind, cs["expr"].(string), schema, input)
			switch {
			case expect["compileError"] == true:
				if got.CompileErrors == nil {
					fail(suiteName, name, "expected a compile error, got %s", got)
				}
			case expect["error"] == true:
				if got.CompileErrors != nil || got.Err == nil {
					fail(suiteName, name, "expected an evaluation error, got %s", got)
				}
			default:
				want := expect["value"]
				if got.CompileErrors != nil || got.Err != nil || !reflect.DeepEqual(canonical(want), canonical(got.Value)) {
					fail(suiteName, name, "expected the value %s, got %s", compact(want), got)
				}
			}
		}
	}
	return rep
}

// ExpressionResult is the outcome of compiling and evaluating one
// expression: compile errors, an evaluation error, or a plain value.
type ExpressionResult struct {
	CompileErrors []engine.CompileError
	Err           error
	Value         any
}

func (r ExpressionResult) String() string {
	switch {
	case r.CompileErrors != nil:
		return fmt.Sprintf("the compile error %q", r.CompileErrors[0].Message)
	case r.Err != nil:
		return fmt.Sprintf("the evaluation error %q", r.Err.Error())
	}
	return "the value " + compact(r.Value)
}

// Kind classifies the result for comparison between implementations.
func (r ExpressionResult) Kind() string {
	switch {
	case r.CompileErrors != nil:
		return "compileError"
	case r.Err != nil:
		return "error"
	}
	return "value"
}

// EvaluateExpression compiles one expression as a value and evaluates it
// against input, typed by inputSchema as Core does for a decision.
func EvaluateExpression(e engine.Engine, expr string, inputSchema, input map[string]any) ExpressionResult {
	return EvaluateAs(e, engine.Value, expr, inputSchema, input)
}

// EvaluateAs is EvaluateExpression for either kind of expression. A
// condition that does not evaluate to a boolean is an evaluation error, as
// it is in a rule (spec/policy.md).
func EvaluateAs(e engine.Engine, kind engine.ResultKind, expr string, inputSchema, input map[string]any) ExpressionResult {
	compiled, errs := e.Compile(expr, kind, inputSchema)
	if len(errs) > 0 {
		return ExpressionResult{CompileErrors: errs}
	}
	prepared, err := e.Prepare(core.PlainInput(inputSchema, input))
	if err != nil {
		return ExpressionResult{Err: err}
	}
	v, err := compiled.Evaluate(prepared)
	if err != nil {
		return ExpressionResult{Err: err}
	}
	if _, isBool := v.(bool); kind == engine.Condition && !isBool {
		return ExpressionResult{Err: fmt.Errorf("the condition is not a boolean")}
	}
	return ExpressionResult{Value: v}
}
