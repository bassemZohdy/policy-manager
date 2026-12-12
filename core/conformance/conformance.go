// Package conformance runs the conformance vectors of /spec (ADR-015
// decision 3). The policy vectors are transport-neutral: they run against
// any Target, which may be the decision service in process or an interface
// of a running Verdict. The language vectors run against one engine.
// Passing both layers is the gate an engine has to clear before it can be
// registered (FR-6.10).
package conformance

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"reflect"
	"sort"
	"strings"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/evaluator"
	"github.com/bassemZohdy/policy-manager/core/service"
	"github.com/bassemZohdy/policy-manager/spec"
)

// Target is something that answers decide requests.
type Target interface {
	// Load installs the policies of a suite (published documents in the
	// target's language) as the active bundle. noBundle asks for a target
	// that has no bundle at all.
	Load(policies []map[string]any, noBundle bool) error
	// Decide sends one request, given as plain JSON values exactly as
	// the vector states it. It returns the output as plain JSON values,
	// or the error code of the error model.
	Decide(request any) (output map[string]any, errorCode string, err error)
}

// Failure is one vector that did not pass.
type Failure struct {
	Suite, Case string
	Message     string
}

func (f Failure) String() string { return fmt.Sprintf("%s / %s: %s", f.Suite, f.Case, f.Message) }

// Report is the result of a run.
type Report struct {
	Language string
	Cases    int
	Failures []Failure
	// Skipped counts malformed-request cases the transport cannot express
	// and error-model cases a target without a bundle layer cannot produce.
	Skipped int
}

// Passed reports whether every vector passed and at least one ran.
func (r Report) Passed() bool { return r.Cases > 0 && len(r.Failures) == 0 }

func (r Report) Error() error {
	if r.Passed() {
		return nil
	}
	if r.Cases == 0 {
		return fmt.Errorf("conformance (%s): no vectors ran", r.Language)
	}
	lines := make([]string, 0, len(r.Failures))
	for _, f := range r.Failures {
		lines = append(lines, f.String())
	}
	return fmt.Errorf("conformance (%s): %d of %d vectors failed:\n  %s", r.Language, len(r.Failures), r.Cases, strings.Join(lines, "\n  "))
}

func listSuites(dir string) ([]string, error) {
	var out []string
	err := fs.WalkDir(spec.Files, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && path.Ext(p) == ".yaml" {
			out = append(out, p)
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

// Renderer writes the neutral expressions of the policy vectors in one
// language, as configured in spec/conformance/languages.yaml.
type Renderer struct {
	Language         string
	condition, value string
}

// RendererFor returns the renderer of a language.
func RendererFor(language string) (Renderer, error) {
	doc, err := spec.ReadDoc("conformance/languages.yaml")
	if err != nil {
		return Renderer{}, err
	}
	l, ok := doc.(map[string]any)["languages"].(map[string]any)[language].(map[string]any)
	if !ok {
		return Renderer{}, fmt.Errorf("spec/conformance/languages.yaml does not say how to render the policy vectors in %s", language)
	}
	return Renderer{Language: language, condition: l["condition"].(string), value: l["value"].(string)}, nil
}

// Policy renders a neutral policy document: the language is set and every
// expression name is replaced by source text.
func (r Renderer) Policy(neutral map[string]any) map[string]any {
	doc := deepCopy(neutral).(map[string]any)
	doc["language"] = r.Language
	var walk func(n map[string]any)
	walk = func(n map[string]any) {
		if n["kind"] == "policy" || n["kind"] == "evaluator" {
			return // a reference or an evaluator leaf has no expression of its own
		}
		if rules, ok := n["rules"].([]any); ok {
			for _, c := range rules {
				walk(c.(map[string]any))
			}
			return
		}
		if rows, ok := n["rows"].([]any); ok {
			for _, c := range rows {
				walk(c.(map[string]any))
			}
			return
		}
		if cells, ok := n["when"].(map[string]any); ok { // a table row
			for col, name := range cells {
				cells[col] = strings.ReplaceAll(r.condition, "{name}", name.(string))
			}
		} else {
			n["when"] = strings.ReplaceAll(r.condition, "{name}", n["when"].(string))
		}
		if then, ok := n["then"].(map[string]any); ok {
			if e, ok := then["outcomeExpr"].(string); ok {
				then["outcomeExpr"] = strings.ReplaceAll(r.value, "{name}", e)
			}
		}
	}
	walk(doc["body"].(map[string]any))
	return doc
}

// Request builds the request of a case: the preset conditions and values
// travel in the input, and a preset of "error" is an absent name.
func Request(c map[string]any) any {
	if req, ok := c["request"]; ok {
		return deepCopy(req)
	}
	input := map[string]any{}
	if extra, ok := c["input"].(map[string]any); ok {
		input = deepCopy(extra).(map[string]any)
	}
	if conds, ok := c["conditions"].(map[string]any); ok {
		m := map[string]any{}
		for k, v := range conds {
			if v != "error" {
				m[k] = deepCopy(v)
			}
		}
		input["conditions"] = m
	}
	if vals, ok := c["values"].(map[string]any); ok {
		input["values"] = deepCopy(vals)
	}
	req := map[string]any{"policy": c["policy"], "input": input}
	if v, ok := c["version"]; ok {
		req["version"] = v
	}
	return req
}

// RunPolicyVectors runs every policy-layer suite against target, with the
// policies rendered in the given language.
// ErrNotExpressible is returned by a Target whose transport has a typed
// envelope that cannot carry a request at all, for example a policy id
// that is a number in protobuf. The caller's own library refuses such a
// request, so the server is never asked. It is accepted only for cases
// that expect MALFORMED_REQUEST, and counted in Report.Skipped.
var ErrNotExpressible = errors.New("the request cannot be expressed on this transport")

// ErrOutOfScope is returned by a Target that evaluates one policy document
// directly and has no bundle and no decide request, such as Studio's test
// run. It is accepted only for cases that expect an error of the error
// model, which such a target has no way to produce, and counted in
// Report.Skipped. Every case that expects a decision must still be
// answered, except in a suite marked serviceOnly, which is about what the
// decision service does with the versions of a bundle.
var ErrOutOfScope = errors.New("the target has no bundle or request layer")

func RunPolicyVectors(target Target, language string) Report {
	rep := Report{Language: language}
	fail := func(suite, name, format string, a ...any) {
		rep.Failures = append(rep.Failures, Failure{Suite: suite, Case: name, Message: fmt.Sprintf(format, a...)})
	}
	r, err := RendererFor(language)
	if err != nil {
		fail("", "", "%v", err)
		return rep
	}
	files, err := listSuites("conformance/policy")
	if err != nil {
		fail("", "", "%v", err)
		return rep
	}
	for _, f := range files {
		doc, err := spec.ReadDoc(f)
		if err != nil {
			fail(f, "", "%v", err)
			continue
		}
		suite := doc.(map[string]any)
		name := suite["suite"].(string)
		var policies []map[string]any
		for _, p := range suite["policies"].([]any) {
			policies = append(policies, r.Policy(p.(map[string]any)))
		}
		noBundle := suite["noBundle"] == true
		if err := target.Load(policies, noBundle); err != nil {
			cases := suite["cases"].([]any)
			rep.Cases += len(cases)
			fail(name, "", "the suite's policies could not be loaded: %v", err)
			continue
		}
		for _, c := range suite["cases"].([]any) {
			cs := c.(map[string]any)
			rep.Cases++
			caseName := cs["name"].(string)
			out, code, err := target.Decide(Request(cs))
			expect := cs["expect"].(map[string]any)
			if errors.Is(err, ErrOutOfScope) {
				if _, wantsError := expect["error"].(string); wantsError || suite["serviceOnly"] == true {
					rep.Skipped++
				} else {
					fail(name, caseName, "the target did not answer a case that expects a decision")
				}
				continue
			}
			if errors.Is(err, ErrNotExpressible) {
				// Only a request the vectors expect to be refused as
				// malformed may be impossible to send.
				if expect["error"] == "MALFORMED_REQUEST" {
					rep.Skipped++
				} else {
					fail(name, caseName, "the transport cannot express a request that must be answered")
				}
				continue
			}
			if err != nil {
				fail(name, caseName, "%v", err)
				continue
			}
			if want, ok := expect["error"].(string); ok {
				if code != want {
					got := code
					if got == "" {
						got = "a decision: " + compact(out)
					}
					fail(name, caseName, "expected the error %s, got %s", want, got)
				}
				continue
			}
			if code != "" {
				fail(name, caseName, "expected a decision, got the error %s", code)
				continue
			}
			if diff := CompareOutput(expect["output"].(map[string]any), out); diff != "" {
				fail(name, caseName, "%s", diff)
			}
		}
	}
	return rep
}

// StripInformational removes what the vectors do not fix: the bundle hash
// and implementation-specific message text.
func StripInformational(out map[string]any) map[string]any {
	out = deepCopy(out).(map[string]any)
	if trace, ok := out["trace"].(map[string]any); ok {
		delete(trace, "bundle")
		if ind, ok := trace["indeterminate"].(map[string]any); ok {
			delete(ind, "message")
		}
		stripErrors(trace["evaluated"])
	}
	return out
}

// stripErrors removes the error text of trace nodes, also of the nodes a
// reference to another policy evaluated.
func stripErrors(evaluated any) {
	list, _ := evaluated.([]any)
	for _, n := range list {
		if m, ok := n.(map[string]any); ok {
			delete(m, "error")
			stripErrors(m["evaluated"])
		}
	}
}

// CompareOutput returns "" when got equals want apart from informational
// fields, else a description of the difference. Numbers compare by value.
func CompareOutput(want, got map[string]any) string {
	w, g := canonical(want), canonical(StripInformational(got))
	if reflect.DeepEqual(w, g) {
		return ""
	}
	return fmt.Sprintf("output differs\n      want %s\n      got  %s", compact(w), compact(g))
}

func compact(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// canonical makes two decodings of the same JSON comparable: every number
// becomes float64.
func canonical(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = canonical(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = canonical(e)
		}
		return out
	case []map[string]any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = canonical(e)
		}
		return out
	case json.Number:
		f, _ := x.Float64()
		return f
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case float32:
		return float64(x)
	}
	return v
}

func deepCopy(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = deepCopy(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = deepCopy(e)
		}
		return out
	}
	return v
}

// ServiceTarget runs the vectors against the decision service in process,
// through the real bundle build and load path.
type ServiceTarget struct {
	Engines engine.Resolver
	Service *service.Service
}

// NewServiceTarget returns a target over a fresh service.
func NewServiceTarget(engines engine.Resolver) *ServiceTarget {
	return &ServiceTarget{Engines: engines, Service: service.New()}
}

// Load implements Target.
// Evaluators are the evaluators the vectors with evaluator leaves name
// (FR-1.11): one scripted evaluator of each type. Every target that runs
// those vectors registers them; what each answers is in the leaf's params.
func Evaluators() *evaluator.Registry {
	return evaluator.NewRegistry(
		evaluator.Scripted{Name: "scripted-engine", Type: evaluator.TypeEngine},
		evaluator.Scripted{Name: "scripted-classifier", Type: evaluator.TypeClassifier},
		evaluator.Scripted{Name: "scripted-agent", Type: evaluator.TypeAgent},
	)
}

func (t *ServiceTarget) Load(policies []map[string]any, noBundle bool) error {
	if noBundle {
		t.Service.Swap(nil)
		return nil
	}
	raw, _, err := bundle.Build("conformance", policies)
	if err != nil {
		return err
	}
	loaded, err := bundle.Load(raw, t.Engines, bundle.LoadOptions{Compile: core.Options{Evaluators: Evaluators()}})
	if err != nil {
		return err
	}
	t.Service.Swap(loaded)
	return nil
}

// Decide implements Target. The request and the output take a round trip
// through JSON, as they would on any transport.
func (t *ServiceTarget) Decide(request any) (map[string]any, string, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return nil, "", err
	}
	req, perr := service.ParseRequest(body)
	if perr != nil {
		return nil, perr.Code, nil
	}
	out, derr := t.Service.Decide(req)
	if derr != nil {
		return nil, derr.Code, nil
	}
	return OutputValue(out)
}

// OutputValue converts an Output to plain JSON values.
func OutputValue(out core.Output) (map[string]any, string, error) {
	b, err := json.Marshal(out)
	if err != nil {
		return nil, "", err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, "", err
	}
	return m, "", nil
}
