package bundle

import (
	"bytes"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/engine/celgo"
	"github.com/bassemZohdy/policy-manager/core/engine/scripted"
	"github.com/bassemZohdy/policy-manager/spec"
)

var cel = engine.Single{Engine: celgo.MustNew()}

func example(t *testing.T, name string, version int) map[string]any {
	t.Helper()
	raw, err := spec.Files.ReadFile("examples/valid/" + name)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := core.ParseDocument(name, raw)
	if err != nil {
		t.Fatal(err)
	}
	doc["version"] = version
	return doc
}

func TestSameInputsGiveTheSameHash(t *testing.T) {
	a := example(t, "guardrail-agent-tool.yaml", 2)
	b := example(t, "authorization-records-access.yaml", 1)
	c := example(t, "business-rule-transfer-fee.yaml", 5)
	raw1, hash1, err := Build("default", []map[string]any{a, b, c})
	if err != nil {
		t.Fatal(err)
	}
	// Other order, freshly parsed documents.
	raw2, hash2, err := Build("default", []map[string]any{example(t, "business-rule-transfer-fee.yaml", 5), example(t, "guardrail-agent-tool.yaml", 2), example(t, "authorization-records-access.yaml", 1)})
	if err != nil {
		t.Fatal(err)
	}
	if hash1 != hash2 || !bytes.Equal(raw1, raw2) {
		t.Fatalf("the same inputs gave different bundles: %s and %s", hash1, hash2)
	}
	if !strings.HasPrefix(hash1, "sha256:") || len(hash1) != 71 {
		t.Errorf("unexpected hash format %q", hash1)
	}
	// Any change changes the hash.
	_, hash3, _ := Build("default", []map[string]any{a, b, example(t, "business-rule-transfer-fee.yaml", 6)})
	_, hash4, _ := Build("staging", []map[string]any{a, b, c})
	if hash3 == hash1 || hash4 == hash1 {
		t.Error("a different version or environment must change the hash")
	}

	l, err := Load(raw1, cel, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if l.Hash != hash1 || l.Count() != 3 || l.Environment != "default" {
		t.Errorf("loaded bundle: %+v", l)
	}
	if p, found := l.Policy("transfer-fee", 0); !found || p == nil || p.Version != 5 {
		t.Error("the active version must be found")
	}
	if p, found := l.Policy("transfer-fee", 4); !found || p != nil {
		t.Error("an unknown version of a known policy must be found=true, policy=nil")
	}
	if _, found := l.Policy("nope", 0); found {
		t.Error("an unknown policy must not be found")
	}
}

func TestBadBundlesAreRejectedWhole(t *testing.T) {
	good, _, err := Build("default", []map[string]any{example(t, "guardrail-agent-tool.yaml", 1), example(t, "authorization-records-access.yaml", 1)})
	if err != nil {
		t.Fatal(err)
	}
	invalid := example(t, "guardrail-agent-tool.yaml", 1)
	invalid["body"].(map[string]any)["rules"].([]any)[0].(map[string]any)["when"] = "input.tool == "
	withInvalid, _, _ := Build("default", []map[string]any{invalid, example(t, "authorization-records-access.yaml", 1)})
	noDefault := example(t, "guardrail-agent-tool.yaml", 1)
	delete(noDefault, "default")
	withNoDefault, _, _ := Build("default", []map[string]any{noDefault})
	otherLanguage := example(t, "guardrail-agent-tool.yaml", 1)
	otherLanguage["language"] = "rego@1"
	withOtherLanguage, _, _ := Build("default", []map[string]any{otherLanguage})

	flipped := append([]byte(nil), good...)
	flipped[len(flipped)/2] ^= 0x01 // inside a policy file: breaks the gzip checksum or the file hash

	cases := map[string]struct {
		raw  []byte
		want string
	}{
		"empty":                  {nil, "not a gzip archive"},
		"not an archive":         {[]byte("hello, this is not a bundle"), "not a gzip archive"},
		"truncated":              {good[:len(good)/2], "corrupt archive"},
		"bit flipped":            {flipped, ""},
		"invalid policy":         {withInvalid, "invalid policies"},
		"policy with no default": {withNoDefault, "invalid policies"},
		"unsupported language":   {withOtherLanguage, "no engine is registered for the language rego@1"},
		"over the size limit":    {good, "larger than the limit"},
	}
	for name, c := range cases {
		opts := LoadOptions{}
		if name == "over the size limit" {
			opts.MaxBytes = 100
		}
		l, err := Load(c.raw, cel, opts)
		if err == nil || l != nil {
			t.Errorf("%s: the bundle must be rejected", name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error should mention %q, got: %v", name, c.want, err)
		}
	}
	// The scripted engine does not run cel@1 policies (FR-6.11).
	if _, err := Load(good, engine.Single{Engine: scripted.New()}, LoadOptions{}); err == nil || !strings.Contains(err.Error(), "cel@1") {
		t.Errorf("a bundle that needs an unsupported language must be refused with the reason, got %v", err)
	}
	if _, _, err := Build("default", []map[string]any{{"id": "x"}}); err == nil {
		t.Error("a policy without a version cannot be bundled")
	}
}
