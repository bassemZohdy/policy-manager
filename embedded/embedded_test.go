package embedded_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/conformance"
	"github.com/bassemZohdy/policy-manager/core/sign"
	"github.com/bassemZohdy/policy-manager/embedded"
)

// target runs the conformance vectors against the library, through its
// public API only.
type target struct{ pm *embedded.Manager }

func (t *target) Load(policies []map[string]any, noBundle bool) error {
	if noBundle {
		t.pm.Unload()
		return nil
	}
	raw, _, err := bundle.Build("conformance", policies)
	if err != nil {
		return err
	}
	return t.pm.Load(raw, "")
}

func (t *target) Decide(request any) (map[string]any, string, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return nil, "", err
	}
	d, err := t.pm.DecideJSON(body)
	var perr *embedded.Error
	if errors.As(err, &perr) {
		return nil, perr.Code, nil
	}
	if err != nil {
		return nil, "", err
	}
	return conformance.OutputValue(d.Output)
}

// FR-4.11: the library passes every transport-neutral vector, so it
// decides as Verdict does.
func TestConformanceVectors(t *testing.T) {
	pm, err := embedded.New(embedded.Options{Evaluators: conformance.Evaluators()})
	if err != nil {
		t.Fatal(err)
	}
	rep := conformance.RunPolicyVectors(&target{pm}, "cel@1")
	if err := rep.Error(); err != nil {
		t.Fatal(err)
	}
	if rep.Skipped != 0 {
		t.Errorf("the library must run every vector, skipped: %v", rep.Skipped)
	}
	t.Logf("%d vectors", rep.Cases)
}

func policy(t testing.TB, id string, version int, mode, extra string) map[string]any {
	t.Helper()
	doc, err := core.ParseDocument(id+".yaml", []byte(`
id: `+id+`
version: `+string(rune('0'+version))+`
scope: {kind: access}
inputSchema: {type: object, required: [role], properties: {role: {type: string}, card: {type: string}}}
language: cel@1
outcomeType: {kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW}
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - {id: admins, when: 'input.role == "admin"', then: {outcome: ALLOW, reason: Admins may}}
default: {outcome: DENY, reason: Nothing allows this}
onIndeterminate: fail-closed
mode: `+mode+"\n"+extra))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func build(t testing.TB, env string, sequence int64, policies ...map[string]any) []byte {
	t.Helper()
	raw, _, err := bundle.BuildSequenced(env, sequence, policies)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func code(err error) string {
	var perr *embedded.Error
	if errors.As(err, &perr) {
		return perr.Code
	}
	return ""
}

func TestDecide(t *testing.T) {
	pm, err := embedded.New(embedded.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pm.Decide(embedded.Request{Policy: "access", Input: map[string]any{"role": "admin"}}); code(err) != "NO_BUNDLE" {
		t.Errorf("before a bundle: %v", err)
	}
	if _, ok := pm.Bundle(); ok {
		t.Error("no bundle yet")
	}
	raw := build(t, "test", 0, policy(t, "access", 1, "enforce", ""), policy(t, "trial", 1, "advisory", ""), policy(t, "quiet", 1, "shadow", ""))
	if err := pm.Load(raw, ""); err != nil {
		t.Fatal(err)
	}
	info, ok := pm.Bundle()
	if !ok || info.Hash != bundle.Hash(raw) || info.Environment != "test" || info.Policies != 3 {
		t.Errorf("bundle info: %+v", info)
	}

	d, err := pm.Decide(embedded.Request{Policy: "access", Input: map[string]any{"role": "admin"}})
	if err != nil || !d.Allowed() || d.Status != core.Fired || d.Outcome != "ALLOW" || d.Reason != "Admins may" || d.Trace.Bundle != info.Hash || len(d.Trace.Evaluated) == 0 {
		t.Errorf("allowed, with the trace: %+v %v", d, err)
	}
	if d, err := pm.Decide(embedded.Request{Policy: "access", Input: map[string]any{"role": "guest"}}); err != nil || d.Allowed() || d.Outcome != "DENY" {
		t.Errorf("denied: %+v %v", d, err)
	}
	// An input that does not match the schema is a decision: the policy's
	// failure setting answers, here closed.
	if d, err := pm.Decide(embedded.Request{Policy: "access", Input: map[string]any{}}); err != nil || d.Allowed() || d.Outcome != "DENY" || !d.Trace.OnIndeterminateApplied {
		t.Errorf("indeterminate: %+v %v", d, err)
	}
	// Advisory: the caller is not bound, and can see what was said.
	d, err = pm.Decide(embedded.Request{Policy: "trial", Input: map[string]any{"role": "guest"}})
	if said, advisory := d.Advisory(); err != nil || !d.Allowed() || !advisory || said || d.Outcome != "DENY" {
		t.Errorf("advisory: %+v %v", d, err)
	}
	// Shadow only: no verdict, never a yes.
	if d, err := pm.Decide(embedded.Request{Policy: "quiet", Input: map[string]any{"role": "admin"}}); err != nil || d.Allowed() || d.Status != core.NotApplicable {
		t.Errorf("shadow: %+v %v", d, err)
	}
	for want, req := range map[string]embedded.Request{
		"POLICY_NOT_FOUND":  {Policy: "nope", Input: map[string]any{}},
		"VERSION_NOT_FOUND": {Policy: "access", Version: 9, Input: map[string]any{}},
	} {
		if d, err := pm.Decide(req); code(err) != want || d.Allowed() {
			t.Errorf("%s: %+v %v", want, d, err)
		}
	}
	if _, err := pm.DecideJSON([]byte(`{"policy": "access"}`)); code(err) != "MALFORMED_REQUEST" {
		t.Errorf("a request without input: %v", err)
	}
	if d, err := pm.DecideJSON([]byte(`{"policy": "access", "input": {"role": "admin"}}`)); err != nil || !d.Allowed() {
		t.Errorf("JSON request: %+v %v", d, err)
	}

	// A bundle that is refused leaves the active one in place.
	if err := pm.Load([]byte("not a bundle"), ""); err == nil {
		t.Error("garbage must be refused")
	}
	if now, _ := pm.Bundle(); now.Hash != info.Hash {
		t.Error("a refused bundle must not replace the active one")
	}
}

// The checks Verdict makes before a bundle may decide: signature,
// environment, not older than the active one, known evaluators.
func TestLoadRules(t *testing.T) {
	private, public, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := sign.ParsePrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := embedded.New(embedded.Options{TrustedKeys: public, Environment: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	second := build(t, "prod", 2, policy(t, "access", 2, "enforce", ""))
	refused := func(name string, raw []byte, signature, want string) {
		t.Helper()
		if err := pm.Load(raw, signature); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want an error with %q, got %v", name, want, err)
		}
	}
	refused("unsigned", second, "", "sign")
	_, otherPublic, _ := sign.GenerateKey()
	_ = otherPublic
	otherPrivate, _, _ := sign.GenerateKey()
	other, _ := sign.ParsePrivateKey(otherPrivate)
	refused("signed by a key that is not trusted", second, other.Sign(second), "")
	dev := build(t, "dev", 5, policy(t, "access", 1, "enforce", ""))
	refused("another environment", dev, signer.Sign(dev), `environment "dev"`)
	if err := pm.Load(second, signer.Sign(second)); err != nil {
		t.Fatal(err)
	}
	first := build(t, "prod", 1, policy(t, "access", 1, "enforce", ""))
	refused("older than the active bundle", first, signer.Sign(first), "not newer")
	if info, _ := pm.Bundle(); info.Sequence != 2 {
		t.Errorf("the active bundle stays: %+v", info)
	}
	withLeaf := build(t, "prod", 3, func() map[string]any {
		doc := policy(t, "access", 3, "enforce", "")
		rules := doc["body"].(map[string]any)["rules"].([]any)
		doc["body"].(map[string]any)["rules"] = append(rules, map[string]any{"kind": "evaluator", "id": "risk", "evaluator": "risk-engine", "type": "engine", "timeout": "1s"})
		return doc
	}())
	refused("an evaluator this program does not have", withLeaf, signer.Sign(withLeaf), "risk-engine")

	if _, err := embedded.New(embedded.Options{TrustedKeys: "not a key"}); err == nil {
		t.Error("TrustedKeys that cannot be read must fail New")
	}

	// LoadFile reads the signature next to the bundle.
	dir := t.TempDir()
	path := filepath.Join(dir, "bundle.tar.gz")
	third := build(t, "prod", 4, policy(t, "access", 4, "enforce", ""))
	if err := os.WriteFile(path, third, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pm.LoadFile(path); err == nil {
		t.Error("a bundle file without its signature must be refused")
	}
	if err := os.WriteFile(path+sign.FileSuffix, []byte(signer.Sign(third)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pm.LoadFile(path); err != nil {
		t.Fatal(err)
	}
	if info, _ := pm.Bundle(); info.Sequence != 4 {
		t.Errorf("after LoadFile: %+v", info)
	}
	if err := pm.LoadFile(filepath.Join(dir, "missing.tar.gz")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
}

// The Decisions hook gets what a decision log needs: every evaluation,
// shadow versions included, with what the policy redacts removed.
func TestDecisionsHook(t *testing.T) {
	var mu sync.Mutex
	var got []embedded.Record
	pm, err := embedded.New(embedded.Options{Decisions: func(r embedded.Record) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r)
	}})
	if err != nil {
		t.Fatal(err)
	}
	redacting := "log: {redact: [/input/card]}\n"
	raw := build(t, "test", 0, policy(t, "access", 1, "enforce", redacting), policy(t, "access", 2, "shadow", redacting), policy(t, "quiet", 1, "shadow", ""))
	if err := pm.Load(raw, ""); err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"role": "admin", "card": "4111111111111111"}
	if _, err := pm.Decide(embedded.Request{Policy: "access", Input: input}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Shadow || got[0].Version != 1 || !got[1].Shadow || got[1].Version != 2 || got[0].Output.Outcome != "ALLOW" || got[0].Time.IsZero() {
		t.Fatalf("one record for the answer and one for the shadow version: %+v", got)
	}
	for _, r := range got {
		if r.Input["card"] == "4111111111111111" || r.Input["role"] != "admin" {
			t.Errorf("the record must be redacted: %v", r.Input)
		}
	}
	if input["card"] != "4111111111111111" {
		t.Error("the caller's input must not be changed")
	}
	got = nil
	if _, err := pm.Decide(embedded.Request{Policy: "quiet", Input: map[string]any{"role": "admin"}}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Shadow || got[0].Output.Outcome != "ALLOW" {
		t.Errorf("a shadow-only policy has its shadow record and no other: %+v", got)
	}
	got = nil
	if _, err := pm.Decide(embedded.Request{Policy: "nope", Input: map[string]any{}}); err == nil || len(got) != 0 {
		t.Errorf("an error is not a decision record: %v %v", err, got)
	}
}

// Decisions and bundle changes at the same time: every decision is made
// by one bundle (run with -race).
func TestConcurrentLoadAndDecide(t *testing.T) {
	pm, err := embedded.New(embedded.Options{})
	if err != nil {
		t.Fatal(err)
	}
	bundles := [][]byte{build(t, "test", 0, policy(t, "access", 1, "enforce", "")), build(t, "test", 0, policy(t, "access", 2, "enforce", ""))}
	hashes := map[string]int{bundle.Hash(bundles[0]): 1, bundle.Hash(bundles[1]): 2}
	if err := pm.Load(bundles[0], ""); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				d, err := pm.Decide(embedded.Request{Policy: "access", Input: map[string]any{"role": "admin"}})
				if err != nil || !d.Allowed() || hashes[d.Trace.Bundle] != d.Trace.Version {
					t.Errorf("decision %d: %+v %v", i, d.Trace, err)
					return
				}
			}
		}()
	}
	for i := 0; i < 40; i++ {
		if err := pm.Load(bundles[i%2], ""); err != nil {
			t.Error(err)
		}
	}
	wg.Wait()
}

func BenchmarkDecide(b *testing.B) {
	pm, err := embedded.New(embedded.Options{})
	if err != nil {
		b.Fatal(err)
	}
	if err := pm.Load(build(b, "test", 0, policy(b, "access", 1, "enforce", "")), ""); err != nil {
		b.Fatal(err)
	}
	req := embedded.Request{Policy: "access", Input: map[string]any{"role": "admin"}}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := pm.Decide(req); err != nil {
			b.Fatal(err)
		}
	}
}
