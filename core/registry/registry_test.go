package registry

import (
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/core/conformance"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/engine/celgo"
)

// failOpen is a deliberately broken implementation of cel@1: it turns an
// evaluation error into false. That is the accidental fail-open ADR-011
// forbids — a failing deny rule would silently not deny.
type failOpen struct{ *celgo.Engine }

func (f failOpen) Capabilities() engine.Capabilities {
	c := f.Engine.Capabilities()
	c.Implementation = "cel-fail-open"
	return c
}

func (f failOpen) Compile(src string, kind engine.ResultKind, schema map[string]any) (engine.Compiled, []engine.CompileError) {
	c, errs := f.Engine.Compile(src, kind, schema)
	if errs != nil {
		return nil, errs
	}
	return swallow{Compiled: c, condition: kind == engine.Condition}, nil
}

type swallow struct {
	engine.Compiled
	condition bool
}

func (s swallow) Evaluate(in engine.Input) (any, error) {
	v, err := s.Compiled.Evaluate(in)
	if err != nil && s.condition {
		return false, nil
	}
	return v, err
}

func TestDefaultRegistry(t *testing.T) {
	r, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.Languages(), ","); got != "cel@1,scripted@1" {
		t.Errorf("languages: %s", got)
	}
	if r.Selected("cel@1") != "cel-go" {
		t.Errorf("selected: %s", r.Selected("cel@1"))
	}
	if _, ok := r.EngineFor("rego@1"); ok {
		t.Error("an unregistered language must not resolve")
	}
	if err := r.Select("cel@1", "cel-rust"); err == nil || !strings.Contains(err.Error(), "registered: cel-go") {
		t.Errorf("selecting an unregistered implementation must fail and list the registered ones, got %v", err)
	}
	if err := r.Register(celgo.MustNew()); err == nil {
		t.Error("registering the same implementation twice must fail")
	}
}

func TestBrokenImplementationCannotBeRegistered(t *testing.T) {
	r := New()
	err := r.Register(failOpen{celgo.MustNew()})
	if err == nil {
		t.Fatal("a broken implementation was registered")
	}
	msg := err.Error()
	for _, want := range []string{"cel-fail-open failed the conformance gate", "condition error is indeterminate", "row 2: an indeterminate first child stops evaluation"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal should mention %q; got:\n%s", want, msg)
		}
	}
	if _, ok := r.EngineFor("cel@1"); ok {
		t.Error("the broken implementation must not be resolvable")
	}
	if err := r.Select("cel@1", "cel-fail-open"); err == nil {
		t.Error("the broken implementation must not be selectable")
	}
}

type wrongVersion struct{ *celgo.Engine }

func (w wrongVersion) Capabilities() engine.Capabilities {
	c := w.Engine.Capabilities()
	c.Implementation, c.InterfaceVersion = "cel-old", engine.InterfaceVersion+1
	return c
}

func TestInterfaceVersionIsChecked(t *testing.T) {
	if err := New().Register(wrongVersion{celgo.MustNew()}); err == nil || !strings.Contains(err.Error(), "engine interface version") {
		t.Errorf("an engine built against another interface version must be refused, got %v", err)
	}
}

func TestDifferentialRunnerReportsDifferences(t *testing.T) {
	good := celgo.MustNew()
	same := conformance.Differential(good, celgo.MustNew())
	if len(same.Differences) != 0 || same.Compared < 200 {
		t.Fatalf("two instances of the reference engine must agree on everything: %d compared, differences %v", same.Compared, same.Differences)
	}
	rep := conformance.Differential(good, failOpen{celgo.MustNew()})
	if len(rep.Differences) == 0 {
		t.Fatal("the differential runner found no difference for a broken engine")
	}
	var policy, sawTrace bool
	for _, d := range rep.Differences {
		if d.Layer == "policy" && d.Suite == "first-match" && strings.HasPrefix(d.Case, "row 2: an indeterminate first child") {
			policy = true
			// The good engine stops at r1; the broken one walks on and fires r2.
			sawTrace = strings.Contains(d.A, `"status":"INDETERMINATE"`) && strings.Contains(d.B, `"outcome":"DENY"`)
		}
	}
	if !policy || !sawTrace {
		t.Errorf("expected the difference in output and trace for the first-match row 2 case; got %d differences", len(rep.Differences))
	}
	t.Logf("%d of %d comparisons differ for the fail-open engine", len(rep.Differences), rep.Compared)

	// Two languages are compared on the neutral policy vectors.
	r, _ := Default()
	scriptedEngine, _ := r.EngineFor("scripted@1")
	cross := conformance.Differential(good, scriptedEngine)
	if len(cross.Differences) != 0 || cross.Compared == 0 {
		t.Errorf("cel@1 and scripted@1 must agree on the neutral policy vectors: %v", cross.Differences)
	}
}
