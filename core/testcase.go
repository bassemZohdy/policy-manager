package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/bassemZohdy/policy-manager/spec"
)

// TestCase is one saved test case of a policy (FR-2.7): an input and the
// parts of the output the author expects. spec/test-cases.schema.json is the
// shape.
type TestCase struct {
	Name   string
	Input  map[string]any
	Expect map[string]any
}

// TestResult is the result of one test case.
type TestResult struct {
	Name     string   `json:"name"`
	Passed   bool     `json:"passed"`
	Failures []string `json:"failures,omitempty"` // one line per part that differs
	Output   Output   `json:"output"`
}

// TestReport is the result of running every test case of a policy.
type TestReport struct {
	Passed  bool         `json:"passed"`
	Total   int          `json:"total"`
	Failed  int          `json:"failed"`
	Results []TestResult `json:"results"`
}

// ParseTestCases decodes and checks a test-cases document, JSON or YAML by
// the extension of name. Names must be unique, so a failure names one case.
func ParseTestCases(name string, raw []byte) ([]TestCase, error) {
	doc, err := spec.Decode(name, raw)
	if err != nil {
		return nil, err
	}
	schema, err := spec.Schema(spec.TestCasesSchema)
	if err != nil {
		return nil, err
	}
	if err := schema.Validate(doc); err != nil {
		return nil, fmt.Errorf("%s: %s", name, firstLine(lastLeaf(err)))
	}
	var cases []TestCase
	seen := map[string]bool{}
	for _, t := range doc.(map[string]any)["tests"].([]any) {
		m := t.(map[string]any)
		c := TestCase{Name: m["name"].(string), Input: m["input"].(map[string]any), Expect: m["expect"].(map[string]any)}
		if seen[c.Name] {
			return nil, fmt.Errorf("%s: two test cases are named %q", name, c.Name)
		}
		seen[c.Name] = true
		cases = append(cases, c)
	}
	return cases, nil
}

// RunTests evaluates every case and compares the output with what the case
// expects. Only the parts a case names are compared.
func (p *Policy) RunTests(cases []TestCase) TestReport {
	rep := TestReport{Passed: true, Total: len(cases), Results: []TestResult{}}
	for _, c := range cases {
		out := p.Evaluate(c.Input)
		res := TestResult{Name: c.Name, Output: out}
		keys := make([]string, 0, len(c.Expect))
		for k := range c.Expect {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			want := c.Expect[k]
			var got any
			switch k {
			case "status":
				got = out.Status
			case "outcome":
				got = out.Outcome
			case "reason":
				got = out.Reason
			case "obligations":
				got = out.Obligations
			case "defaultApplied":
				got = out.Trace.DefaultApplied
			case "onIndeterminateApplied":
				got = out.Trace.OnIndeterminateApplied
			case "rule":
				fired := false
				for _, n := range out.Trace.Evaluated {
					fired = fired || (n.Rule == want && n.Status == Fired)
				}
				if !fired {
					res.Failures = append(res.Failures, fmt.Sprintf("rule: %v did not fire", want))
				}
				continue
			}
			if !jsonEqual(want, got) {
				res.Failures = append(res.Failures, fmt.Sprintf("%s: expected %s, got %s", k, compact(want), compact(got)))
			}
		}
		res.Passed = len(res.Failures) == 0
		if !res.Passed {
			rep.Passed = false
			rep.Failed++
		}
		rep.Results = append(rep.Results, res)
	}
	return rep
}

// Summary is the failed cases as text, one line per difference.
func (r TestReport) Summary() string {
	var b strings.Builder
	for _, res := range r.Results {
		for _, f := range res.Failures {
			fmt.Fprintf(&b, "%s: %s\n", res.Name, f)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func compact(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(raw)
}

// normalize turns any JSON-like value into the values encoding/json decodes
// with UseNumber, so values from different decoders compare.
func normalize(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out any
	if dec.Decode(&out) != nil {
		return v
	}
	return out
}

// jsonEqual compares two JSON values. Numbers compare by value, so 1 and
// 1.0 are equal.
func jsonEqual(a, b any) bool { return plainEqual(normalize(a), normalize(b)) }

func plainEqual(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		if x.String() == y.String() {
			return true
		}
		fx, ex := x.Float64()
		fy, ey := y.Float64()
		return ex == nil && ey == nil && fx == fy
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			w, has := y[k]
			if !has || !plainEqual(v, w) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !plainEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	}
	return a == b
}
