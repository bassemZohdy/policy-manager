package conformance

import (
	"testing"

	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/engine/celgo"
	"github.com/bassemZohdy/policy-manager/core/engine/scripted"
)

func TestPolicyVectorsOnTheReferenceEngine(t *testing.T) {
	rep := RunPolicyVectors(NewServiceTarget(engine.Single{Engine: celgo.MustNew()}), celgo.Language)
	if err := rep.Error(); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d policy vectors passed on cel@1", rep.Cases)
}

func TestPolicyVectorsOnTheScriptedEngine(t *testing.T) {
	rep := RunPolicyVectors(NewServiceTarget(engine.Single{Engine: scripted.New()}), scripted.Language)
	if err := rep.Error(); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d policy vectors passed on scripted@1", rep.Cases)
}

func TestLanguageVectorsOnTheReferenceEngine(t *testing.T) {
	rep := RunLanguageVectors(celgo.MustNew())
	if err := rep.Error(); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d language vectors passed on cel@1", rep.Cases)
}
