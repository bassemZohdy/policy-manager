package studio

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// With an evaluators file Studio asks the evaluators in a test run and is
// as strict about leaves as a Verdict; without one it checks their form
// only (ADR-030, ADR-031).
func TestStudioEvaluatorsFile(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"result":{"outcome":"DENY","reason":"The engine said no"}}`)
	}))
	defer engine.Close()
	file := filepath.Join(t.TempDir(), "evaluators.yaml")
	os.WriteFile(file, []byte(`evaluators: [{name: risk-engine, type: engine, protocol: opa, url: "`+engine.URL+`"}]`), 0o600)

	doc := example(t, "guardrail-with-evaluator.yaml")
	run := func(rt *Runtime, doc map[string]any) (int, map[string]any) {
		s, m, _, _ := client{t: t, h: rt.Handler(), token: testToken}.do("POST", "/v1/test-run", map[string]any{"document": doc, "input": map[string]any{"tool": "browser"}})
		return s, m
	}

	with, err := newStudioErr(t, "PM_STUDIO_EVALUATORS_FILE="+file)
	if err != nil {
		t.Fatal(err)
	}
	s, m := run(with, doc)
	out, _ := m["output"].(map[string]any)
	if s != 200 || out["outcome"] != "DENY" || out["reason"] != "The engine said no" {
		t.Fatalf("the evaluator answers a test run: %d %v", s, m)
	}
	wrong := example(t, "guardrail-with-evaluator.yaml")
	leaf := wrong["body"].(map[string]any)["rules"].([]any)[1].(map[string]any)
	leaf["evaluator"] = "other-engine"
	if s, m := run(with, wrong); s == 200 || !strings.Contains(fmt.Sprint(m), "EVALUATOR_NOT_FOUND") {
		t.Errorf("an evaluator that is not in the file: %d %v", s, m)
	}

	without, err := newStudioErr(t)
	if err != nil {
		t.Fatal(err)
	}
	s, m = run(without, wrong)
	out, _ = m["output"].(map[string]any)
	trace, _ := out["trace"].(map[string]any)
	why, _ := trace["indeterminate"].(map[string]any)
	if s != 200 || why["cause"] != "EVALUATOR_UNAVAILABLE" {
		t.Errorf("without a file the leaf is not available: %d %v", s, m)
	}

	if _, err := newStudioErr(t, "PM_STUDIO_EVALUATORS_FILE=/does/not/exist.yaml"); err == nil || !strings.Contains(err.Error(), "evaluators.file") {
		t.Errorf("a file that is not there stops the start: %v", err)
	}
}
