package conformance

import (
	"fmt"
	"reflect"

	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/spec"
)

// Gate is the conformance gate of spec/engine-interface.md: an engine may
// be registered for its language only when it passes every policy vector,
// rendered in that language, and every language vector of that language.
// It returns nil when the engine passes, and otherwise an error that names
// the failing vectors.
func Gate(e engine.Engine) error {
	caps := e.Capabilities()
	if caps.InterfaceVersion != engine.InterfaceVersion {
		return fmt.Errorf("engine %s was built against engine interface version %d, this build uses version %d", caps.Implementation, caps.InterfaceVersion, engine.InterfaceVersion)
	}
	if caps.Language == "" || caps.Implementation == "" {
		return fmt.Errorf("an engine must report its language and implementation name")
	}
	policy := RunPolicyVectors(NewServiceTarget(engine.Single{Engine: e}), caps.Language)
	if err := policy.Error(); err != nil {
		return fmt.Errorf("engine %s failed the conformance gate for %s: %w", caps.Implementation, caps.Language, err)
	}
	lang := RunLanguageVectors(e)
	if lang.Cases == 0 {
		if languageVectorsOptional(caps.Language) {
			return nil
		}
		return fmt.Errorf("engine %s failed the conformance gate: the language %s has no language vectors", caps.Implementation, caps.Language)
	}
	if err := lang.Error(); err != nil {
		return fmt.Errorf("engine %s failed the conformance gate for %s: %w", caps.Implementation, caps.Language, err)
	}
	return nil
}

func languageVectorsOptional(language string) bool {
	doc, err := spec.ReadDoc("conformance/languages.yaml")
	if err != nil {
		return false
	}
	l, _ := doc.(map[string]any)["languages"].(map[string]any)[language].(map[string]any)
	return l["languageVectors"] == "none"
}

// Difference is one input on which two engines disagree.
type Difference struct {
	Layer string // policy or language
	Suite string
	Case  string
	A, B  string
}

func (d Difference) String() string {
	return fmt.Sprintf("[%s] %s / %s\n      A: %s\n      B: %s", d.Layer, d.Suite, d.Case, d.A, d.B)
}

// DifferentialReport is the result of running two engines side by side.
type DifferentialReport struct {
	A, B        string // implementation names
	Compared    int
	Differences []Difference
}

// Differential runs the same policies and inputs through two engines and
// reports every difference in output or trace (FR-6.14). Both engines run
// the neutral policy vectors, each rendered in its own language. When they
// implement the same language, every expression of that language's vectors
// is compared too. Expected values play no part: this compares the engines
// with each other, so it also finds differences the vectors do not pin
// down. extra adds expressions to compare for same-language engines.
func Differential(a, b engine.Engine, extra ...Expression) DifferentialReport {
	ca, cb := a.Capabilities(), b.Capabilities()
	rep := DifferentialReport{A: ca.Implementation, B: cb.Implementation}

	ta, tb := NewServiceTarget(engine.Single{Engine: a}), NewServiceTarget(engine.Single{Engine: b})
	ra, errA := RendererFor(ca.Language)
	rb, errB := RendererFor(cb.Language)
	files, _ := listSuites("conformance/policy")
	if errA == nil && errB == nil {
		for _, f := range files {
			doc, err := spec.ReadDoc(f)
			if err != nil {
				continue
			}
			suite := doc.(map[string]any)
			name := suite["suite"].(string)
			var pa, pb []map[string]any
			for _, p := range suite["policies"].([]any) {
				pa = append(pa, ra.Policy(p.(map[string]any)))
				pb = append(pb, rb.Policy(p.(map[string]any)))
			}
			noBundle := suite["noBundle"] == true
			la, lb := ta.Load(pa, noBundle), tb.Load(pb, noBundle)
			if (la == nil) != (lb == nil) {
				rep.Compared++
				rep.Differences = append(rep.Differences, Difference{Layer: "policy", Suite: name, Case: "(loading the suite's policies)", A: errText(la), B: errText(lb)})
				continue
			}
			if la != nil {
				continue
			}
			for _, c := range suite["cases"].([]any) {
				cs := c.(map[string]any)
				rep.Compared++
				da, db := describeDecision(ta.Decide(Request(cs))), describeDecision(tb.Decide(Request(cs)))
				if da != db {
					rep.Differences = append(rep.Differences, Difference{Layer: "policy", Suite: name, Case: cs["name"].(string), A: da, B: db})
				}
			}
		}
	}

	if ca.Language != cb.Language {
		return rep
	}
	exprs := append(languageExpressions(ca.Language), extra...)
	for _, x := range exprs {
		rep.Compared++
		xa, xb := EvaluateAs(a, x.Kind, x.Expr, x.InputSchema, x.Input), EvaluateAs(b, x.Kind, x.Expr, x.InputSchema, x.Input)
		same := xa.Kind() == xb.Kind() && (xa.Kind() != "value" || reflect.DeepEqual(canonical(xa.Value), canonical(xb.Value)))
		if !same {
			rep.Differences = append(rep.Differences, Difference{Layer: "language", Suite: x.Suite, Case: x.Name, A: xa.String(), B: xb.String()})
		}
	}
	return rep
}

func errText(err error) string {
	if err == nil {
		return "loaded"
	}
	return "refused: " + err.Error()
}

func describeDecision(out map[string]any, code string, err error) string {
	switch {
	case err != nil:
		return "failure: " + err.Error()
	case code != "":
		return "error " + code
	}
	return compact(canonical(StripInformational(out)))
}

// Expression is one expression with an input, for differential runs.
type Expression struct {
	Suite, Name string
	Kind        engine.ResultKind
	Expr        string
	InputSchema map[string]any
	Input       map[string]any
}

func languageExpressions(language string) []Expression {
	var out []Expression
	files, _ := listSuites("conformance/language/" + language)
	for _, f := range files {
		doc, err := spec.ReadDoc(f)
		if err != nil {
			continue
		}
		suite := doc.(map[string]any)
		suiteSchema, _ := suite["inputSchema"].(map[string]any)
		for _, c := range suite["cases"].([]any) {
			cs := c.(map[string]any)
			schema, ok := cs["inputSchema"].(map[string]any)
			if !ok {
				schema = suiteSchema
			}
			if schema == nil {
				schema = map[string]any{"type": "object"}
			}
			input, _ := cs["input"].(map[string]any)
			kind := engine.Value
			if cs["kind"] == "condition" {
				kind = engine.Condition
			}
			out = append(out, Expression{Suite: suite["suite"].(string), Name: cs["name"].(string), Kind: kind, Expr: cs["expr"].(string), InputSchema: schema, Input: input})
		}
	}
	return out
}

// Compare runs every policy vector through two targets and reports where
// their answers differ. It is the check that two deployments (different
// operational settings, different interfaces) decide identically
// (FR-7.5, FR-8.8). Both targets are loaded with the same policies,
// rendered in language.
func Compare(a, b Target, language string) DifferentialReport {
	rep := DifferentialReport{A: "a", B: "b"}
	r, err := RendererFor(language)
	if err != nil {
		rep.Differences = append(rep.Differences, Difference{Layer: "policy", Case: err.Error()})
		return rep
	}
	files, _ := listSuites("conformance/policy")
	for _, f := range files {
		doc, err := spec.ReadDoc(f)
		if err != nil {
			continue
		}
		suite := doc.(map[string]any)
		name := suite["suite"].(string)
		var policies []map[string]any
		for _, p := range suite["policies"].([]any) {
			policies = append(policies, r.Policy(p.(map[string]any)))
		}
		noBundle := suite["noBundle"] == true
		la, lb := a.Load(policies, noBundle), b.Load(policies, noBundle)
		if la != nil || lb != nil {
			rep.Compared++
			rep.Differences = append(rep.Differences, Difference{Layer: "policy", Suite: name, Case: "(loading the suite's policies)", A: errText(la), B: errText(lb)})
			continue
		}
		for _, c := range suite["cases"].([]any) {
			cs := c.(map[string]any)
			rep.Compared++
			da, db := describeDecision(a.Decide(Request(cs))), describeDecision(b.Decide(Request(cs)))
			if da != db {
				rep.Differences = append(rep.Differences, Difference{Layer: "policy", Suite: name, Case: cs["name"].(string), A: da, B: db})
			}
		}
	}
	return rep
}
