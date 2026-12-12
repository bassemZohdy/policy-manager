package e2e

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	studio "github.com/bassemZohdy/policy-manager/studio-api"
	"github.com/bassemZohdy/policy-manager/verdict"
)

// FR-4.9, ADR-023, end to end: a new version of a policy is published in
// shadow mode, a running Verdict keeps answering with the version before
// it and logs what the new one would have said, and publishing it as
// enforce is the switch.
func TestShadowThenEnforce(t *testing.T) {
	st := startStudio(t, studio.NewMemoryStore())
	defer st.Shutdown(context.Background())
	studioURL := "http://" + st.Addr()

	cfg, err := config.Load(config.Verdict, config.Source{Env: []string{
		"PM_VERDICT_SYNC_URL=" + studioURL + "/v1/bundles/latest", "PM_VERDICT_SYNC_API_KEY=" + bundleKey, "PM_VERDICT_SYNC_INTERVAL=100ms",
		"PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0",
	}})
	if err != nil {
		t.Fatal(err)
	}
	sink := &verdict.MemorySink{}
	vd, err := verdict.New(cfg, verdict.Options{Decisions: sink, Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := vd.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		vd.Shutdown(ctx)
	}()
	decideURL := "http://" + vd.Addr(verdict.InterfaceHTTP) + "/v1/decide"
	request := map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}}
	decide := func() (outcome any, version float64, mode any) {
		s, m := call(t, "POST", decideURL, "", request)
		if s != 200 {
			return nil, 0, nil
		}
		trace := m["trace"].(map[string]any)
		return m["outcome"], trace["version"].(float64), trace["mode"]
	}
	// serving waits for the nth bundle and checks how many versions it holds.
	serving := func(sequence, versions int) {
		t.Helper()
		var m map[string]any
		eventually(t, "the new bundle", func() bool {
			_, m = call(t, "GET", "http://"+vd.Addr(verdict.InterfaceManagement)+"/readyz", "", nil)
			return m["sequence"] == float64(sequence)
		})
		if m["policies"] != float64(versions) {
			t.Fatalf("bundle %d holds %v policy versions, want %d", sequence, m["policies"], versions)
		}
	}

	publish(t, studioURL, example(t, "guardrail-agent-tool.yaml")) // 1: denies external email
	serving(1, 1)
	if outcome, version, mode := decide(); outcome != "DENY" || version != 1 || mode != "enforce" {
		t.Fatalf("before the trial: %v %v %v", outcome, version, mode)
	}

	// The candidate allows external email, and is published to be watched.
	candidate := example(t, "guardrail-agent-tool.yaml")
	body := candidate["body"].(map[string]any)
	body["rules"] = body["rules"].([]any)[1:]
	candidate["mode"] = "shadow"
	publish(t, studioURL, candidate) // 2
	serving(2, 2)
	before := len(sink.Records())
	if outcome, version, mode := decide(); outcome != "DENY" || version != 1 || mode != "enforce" {
		t.Fatalf("during the trial the caller must get the enforcing answer: %v %v %v", outcome, version, mode)
	}
	eventually(t, "the shadow record", func() bool { return len(sink.Records()) >= before+2 })
	var shadow *verdict.Record
	for _, r := range sink.Records()[before:] {
		if r.Shadow {
			shadow = &r
		}
	}
	if shadow == nil || shadow.Version != 2 || shadow.Output.Outcome != "ALLOW" || shadow.Answered == nil || shadow.Answered.Version != 1 || shadow.Answered.Outcome != "DENY" || !shadow.Answered.Differs {
		t.Fatalf("the log must show what the candidate would have said next to the answer: %+v", shadow)
	}

	// The switch: the same rules published as enforce.
	candidate["mode"] = "enforce"
	publish(t, studioURL, candidate) // 3
	serving(3, 1)
	if outcome, version, mode := decide(); outcome != "ALLOW" || version != 3 || mode != "enforce" {
		t.Fatalf("after the switch: %v %v %v", outcome, version, mode)
	}
}
