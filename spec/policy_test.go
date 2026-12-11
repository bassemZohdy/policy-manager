package spec

import (
	"io/fs"
	"path"
	"sort"
	"strings"
	"testing"
)

func listDocs(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := fs.WalkDir(Files, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		switch path.Ext(p) {
		case ".yaml", ".yml", ".json":
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func TestValidPolicyExamples(t *testing.T) {
	s, err := Schema(PolicySchema)
	if err != nil {
		t.Fatal(err)
	}
	files := listDocs(t, "examples/valid")
	if len(files) < 5 {
		t.Fatalf("expected at least 5 valid examples, found %d", len(files))
	}
	for _, f := range files {
		doc, err := ReadDoc(f)
		if err != nil {
			t.Errorf("%v", err)
			continue
		}
		if err := s.Validate(doc); err != nil {
			t.Errorf("%s should be valid: %v", f, err)
		}
	}
}

// TestInvalidPolicyExamples checks every file under examples/invalid against
// its entry in expect.yaml: schema-layer cases must fail the JSON Schema,
// semantic-layer cases must pass it (the Core validator rejects those).
func TestInvalidPolicyExamples(t *testing.T) {
	s, err := Schema(PolicySchema)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := ReadDoc("examples/invalid/expect.yaml")
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{}
	for _, c := range manifest.(map[string]any)["cases"].([]any) {
		m := c.(map[string]any)
		expected["examples/invalid/"+m["file"].(string)] = m["layer"].(string)
	}
	seen := map[string]bool{}
	schemaCases := 0
	for _, f := range listDocs(t, "examples/invalid") {
		if strings.HasSuffix(f, "/expect.yaml") {
			continue
		}
		seen[f] = true
		layer, ok := expected[f]
		if !ok {
			t.Errorf("%s has no entry in expect.yaml", f)
			continue
		}
		doc, err := ReadDoc(f)
		if err != nil {
			t.Errorf("%v", err)
			continue
		}
		err = s.Validate(doc)
		switch layer {
		case "schema":
			schemaCases++
			if err == nil {
				t.Errorf("%s must be rejected by the policy schema", f)
			}
		case "semantic":
			if err != nil {
				t.Errorf("%s is a semantic case and must pass the schema: %v", f, err)
			}
		default:
			t.Errorf("%s: unknown layer %q", f, layer)
		}
	}
	for f := range expected {
		if !seen[f] {
			t.Errorf("expect.yaml lists %s, which does not exist", f)
		}
	}
	if !seen["examples/invalid/missing-default.yaml"] || expected["examples/invalid/missing-default.yaml"] != "schema" {
		t.Error("a policy with no default must be a schema-layer invalid example (TASK-003.1)")
	}
	if schemaCases < 10 {
		t.Errorf("expected at least 10 schema-layer invalid examples, found %d", schemaCases)
	}
}

// TestInvalidExamplesFailForTheStatedReason guards against an example that
// is invalid for a different reason than intended: the base document every
// invalid example is derived from must itself be valid.
func TestInvalidExamplesBaseIsValid(t *testing.T) {
	s, err := Schema(PolicySchema)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ReadDoc("examples/invalid/duplicate-rule-ids.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rules := doc.(map[string]any)["body"].(map[string]any)["rules"].([]any)
	doc.(map[string]any)["body"].(map[string]any)["rules"] = rules[:1]
	if err := s.Validate(doc); err != nil {
		t.Fatalf("base document of the invalid examples is not valid: %v", err)
	}
}
