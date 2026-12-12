package spec

import (
	"fmt"
	"strings"
	"testing"
)

// requiredCoverage is what TASK-003.4 asks the policy vectors to contain:
// every ADR-011 truth-table row and the skip option, both default postures with defaultApplied,
// and the negative and boundary cases.
var requiredCoverage = []string{
	"fr-1.8/unique", "fr-1.8/first", "fr-1.8/priority", "fr-1.8/collect", "fr-1.8/ambiguous", "fr-1.8/row",
	"fr-1.4/permit-overrides", "fr-1.4/priority", "fr-1.4/sum", "fr-1.4/max",
	"adr-011/deny-overrides/1", "adr-011/deny-overrides/2", "adr-011/deny-overrides/3", "adr-011/deny-overrides/4",
	"adr-011/first-match/1", "adr-011/first-match/2", "adr-011/first-match/3",
	"adr-011/root/default", "adr-011/root/on-indeterminate",
	"default/allow", "default/deny", "default/none",
	"adr-011/skip",
	"boundary/missing-field", "boundary/wrong-type", "boundary/expression-error",
	// FEAT-006.7: escalate, references between policies, shared outcome types.
	"fr-4.8/escalate", "fr-4.8/not-on-default",
	"fr-1.10/fired", "fr-1.10/not-applicable", "fr-1.10/indeterminate", "fr-1.10/default", "fr-1.10/on-indeterminate", "fr-1.10/escalate", "fr-1.10/chain", "fr-1.10/sum", "fr-1.10/answering-version", "fr-1.10/rules",
	"fr-1.9/named",
	// FEAT-007.1: evaluator leaves.
	"fr-1.11/fired", "fr-1.11/not-applicable", "fr-1.11/not-asked", "fr-1.11/trace", "fr-1.11/invalid-outcome", "fr-1.11/combinator", "fr-1.11/agent",
	"fr-4.10/error", "fr-4.10/timeout", "fr-4.10/skip",
	"fr-6.4/after-rules", "fr-6.4/enforced",
	"fr-6.3/fired", "fr-6.3/scores", "fr-6.3/threshold", "fr-6.3/below", "fr-6.3/not-asked", "fr-6.3/no-text", "fr-6.3/not-a-string", "fr-6.3/bad-scores", "fr-6.3/error",
}

func TestPolicyVectors(t *testing.T) {
	suiteSchema, err := Schema(VectorSchema)
	if err != nil {
		t.Fatal(err)
	}
	outputSchema, err := Schema(OutputSchema)
	if err != nil {
		t.Fatal(err)
	}
	decisionErrors := map[string]bool{}
	for _, e := range loadErrorModel(t) {
		if e.Scope == "decision" {
			decisionErrors[e.Code] = true
		}
	}
	covered := map[string]int{}
	names := map[string]bool{}
	total := 0
	for _, f := range listDocs(t, "conformance/policy") {
		doc, err := ReadDoc(f)
		if err != nil {
			t.Errorf("%v", err)
			continue
		}
		if err := suiteSchema.Validate(doc); err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		suite := doc.(map[string]any)
		if want := "conformance/policy/" + suite["suite"].(string) + ".yaml"; f != want {
			t.Errorf("%s: suite name does not match the file name", f)
		}
		policies := map[string]bool{}
		for _, p := range suite["policies"].([]any) {
			policies[p.(map[string]any)["id"].(string)] = true
		}
		for _, c := range suite["cases"].([]any) {
			total++
			cs := c.(map[string]any)
			id := suite["suite"].(string) + "/" + cs["name"].(string)
			if names[id] {
				t.Errorf("duplicate case name %s", id)
			}
			names[id] = true
			if tags, ok := cs["covers"].([]any); ok {
				for _, tag := range tags {
					covered[tag.(string)]++
				}
			}
			expect := cs["expect"].(map[string]any)
			if code, ok := expect["error"].(string); ok {
				if !decisionErrors[code] {
					t.Errorf("%s: %s is not a decision-scope error code of error-model.yaml", id, code)
				}
				continue
			}
			out := expect["output"].(map[string]any)
			trace, ok := out["trace"].(map[string]any)
			if !ok {
				t.Errorf("%s: expected output has no trace", id)
				continue
			}
			if _, has := trace["bundle"]; has {
				t.Errorf("%s: expected outputs must not fix trace.bundle", id)
			}
			if p, _ := cs["policy"].(string); !policies[p] || trace["policy"] != p {
				t.Errorf("%s: the case must name a policy of the suite, and trace.policy must match", id)
			}
			// With a bundle hash filled in, the expectation must be a
			// valid output.
			trace["bundle"] = "sha256:" + strings.Repeat("0", 64)
			if err := outputSchema.Validate(out); err != nil {
				t.Errorf("%s: expected output violates the output contract: %v", id, err)
			}
			delete(trace, "bundle")
		}
	}
	if total < 50 {
		t.Errorf("TASK-003.4 needs at least 50 transport-neutral cases, found %d", total)
	}
	for _, tag := range requiredCoverage {
		if covered[tag] == 0 {
			t.Errorf("no policy vector covers %s", tag)
		}
	}
	for tag := range covered {
		known := false
		for _, r := range requiredCoverage {
			known = known || r == tag
		}
		if !known {
			t.Errorf("unknown coverage tag %q", tag)
		}
	}
}

func TestLanguageVectors(t *testing.T) {
	s, err := Schema(LanguageSchema)
	if err != nil {
		t.Fatal(err)
	}
	categories := map[string]int{}
	for _, f := range listDocs(t, "conformance/language") {
		doc, err := ReadDoc(f)
		if err != nil {
			t.Errorf("%v", err)
			continue
		}
		if err := s.Validate(doc); err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		suite := doc.(map[string]any)
		if want := fmt.Sprintf("conformance/language/%s/%s.yaml", suite["language"], suite["suite"]); f != want {
			t.Errorf("%s: expected the path %s", f, want)
		}
		seen := map[string]bool{}
		for _, c := range suite["cases"].([]any) {
			name := c.(map[string]any)["name"].(string)
			if seen[name] {
				t.Errorf("%s: duplicate case name %q", f, name)
			}
			seen[name] = true
		}
		categories[fmt.Sprintf("%s/%s", suite["language"], suite["category"])] += len(suite["cases"].([]any))
	}
	// ADR-015: numeric limits and overflow, missing and null values,
	// strings and Unicode, timestamps, and error behaviour.
	for _, c := range []string{"numbers", "missing-and-null", "strings", "timestamps", "errors"} {
		if categories["cel@1/"+c] == 0 {
			t.Errorf("no cel@1 language vectors in the category %s", c)
		}
	}
}
