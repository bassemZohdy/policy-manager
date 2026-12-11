package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/spec"
)

// Namespace is a team or unit that owns policies, and what it requires of
// them (FR-2.17, FR-7.8, ADR-024). Namespaces are declared by the operator
// in a file; a policy names one in its namespace field.
type Namespace struct {
	ID          string                `json:"id"`
	Description string                `json:"description,omitempty"`
	Constraints *NamespaceConstraints `json:"constraints,omitempty"`
	// Review "required": a publish or a promotion of a policy of this
	// namespace waits for the approval of a second person (ADR-025).
	Review string `json:"review,omitempty"`
}

// NamespaceConstraints are checked with every validation of a policy of
// the namespace, so a draft that breaks one is invalid and cannot be
// published.
type NamespaceConstraints struct {
	DefaultOutcome       []any    `json:"defaultOutcome,omitempty"`
	IndeterminateOutcome []any    `json:"indeterminateOutcome,omitempty"`
	Modes                []string `json:"modes,omitempty"`
}

// NamespaceSchema is the schema of the namespaces file.
const NamespaceSchema = "namespaces.schema.json"

// LoadNamespaces reads the namespaces file. An empty path means that this
// Studio has no namespaces.
func LoadNamespaces(path string) ([]Namespace, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseNamespaces(path, raw)
}

// ParseNamespaces checks a namespaces document (YAML or JSON, by the
// extension of name) against its schema.
func ParseNamespaces(name string, raw []byte) ([]Namespace, error) {
	doc, err := spec.Decode(name, raw)
	if err != nil {
		return nil, err
	}
	schema, err := spec.Schema(NamespaceSchema)
	if err != nil {
		return nil, err
	}
	if err := schema.Validate(doc); err != nil {
		return nil, fmt.Errorf("%s does not match spec/%s: %s", name, NamespaceSchema, oneLine(err))
	}
	plain, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var file struct {
		Namespaces []Namespace `json:"namespaces"`
	}
	if err := json.Unmarshal(plain, &file); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, n := range file.Namespaces {
		if seen[n.ID] {
			return nil, fmt.Errorf("%s: namespace %q is listed twice", name, n.ID)
		}
		seen[n.ID] = true
	}
	return file.Namespaces, nil
}

// oneLine puts a schema error, which spans lines, on one.
func oneLine(err error) string {
	lines := strings.Split(strings.TrimSpace(err.Error()), "\n")
	if len(lines) > 1 {
		lines = lines[1:] // the first names the schema
	}
	for i := range lines {
		lines[i] = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), "- "))
	}
	return strings.Join(lines, "; ")
}

func (s *Service) namespace(id string) *Namespace {
	for i := range s.Namespaces {
		if s.Namespaces[i].ID == id {
			return &s.Namespaces[i]
		}
	}
	return nil
}

// ListNamespaces returns the namespaces of this Studio.
func (s *Service) ListNamespaces(context.Context) ([]Namespace, *Error) {
	out := s.Namespaces
	if out == nil {
		out = []Namespace{}
	}
	return out, nil
}

// namespaceIssues checks what the policy's namespace requires. doc is the
// document; p is the compiled policy, or nil when it did not compile, in
// which case only what the document alone shows is checked.
func (s *Service) namespaceIssues(doc map[string]any, p *core.Policy) core.Issues {
	name, ok := doc["namespace"].(string)
	if !ok || name == "" {
		return nil
	}
	fail := func(code, path, format string, a ...any) core.Issue {
		return core.Issue{Severity: "error", Code: code, Path: path, Message: fmt.Sprintf(format, a...)}
	}
	ns := s.namespace(name)
	if ns == nil {
		known := make([]string, 0, len(s.Namespaces))
		for _, n := range s.Namespaces {
			known = append(known, n.ID)
		}
		if len(known) == 0 {
			return core.Issues{fail("UNKNOWN_NAMESPACE", "/namespace", "this Studio has no namespaces (studio.namespaces.file is not set), so a policy cannot name one")}
		}
		return core.Issues{fail("UNKNOWN_NAMESPACE", "/namespace", "'%s' is not a namespace of this Studio; the namespaces are: %s", name, strings.Join(known, ", "))}
	}
	c := ns.Constraints
	if c == nil {
		return nil
	}
	var out core.Issues
	if mode, _ := doc["mode"].(string); len(c.Modes) > 0 && mode != "" && !slices.Contains(c.Modes, mode) {
		out = append(out, fail("NAMESPACE_CONSTRAINT", "/mode", "namespace %s allows the modes %s, and this policy is in mode %s", name, strings.Join(c.Modes, ", "), mode))
	}
	if p == nil {
		return out
	}
	if len(c.DefaultOutcome) > 0 {
		if got, has := p.DefaultOutcome(); !has {
			out = append(out, fail("NAMESPACE_CONSTRAINT", "/default", "namespace %s requires a default with the outcome %s, and this policy has no default", name, oneOf(c.DefaultOutcome)))
		} else if !containsValue(c.DefaultOutcome, got) {
			out = append(out, fail("NAMESPACE_CONSTRAINT", "/default/outcome", "namespace %s requires the default outcome %s, and this policy's default is %s", name, oneOf(c.DefaultOutcome), show(got)))
		}
	}
	if len(c.IndeterminateOutcome) > 0 {
		if got, has := p.IndeterminateOutcome(); !has {
			out = append(out, fail("NAMESPACE_CONSTRAINT", "/onIndeterminate", "namespace %s requires that a policy which cannot be evaluated answers %s, and this policy answers with no outcome (onIndeterminate: %s)", name, oneOf(c.IndeterminateOutcome), show(doc["onIndeterminate"])))
		} else if !containsValue(c.IndeterminateOutcome, got) {
			out = append(out, fail("NAMESPACE_CONSTRAINT", "/onIndeterminate", "namespace %s requires that a policy which cannot be evaluated answers %s, and this policy answers %s", name, oneOf(c.IndeterminateOutcome), show(got)))
		}
	}
	return out
}

func show(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	if s, ok := v.(string); ok {
		return s
	}
	return string(b)
}

func oneOf(values []any) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = show(v)
	}
	return strings.Join(parts, " or ")
}

// containsValue compares as JSON values, so that 1 and 1.0 are equal.
func containsValue(values []any, v any) bool {
	norm := func(x any) any {
		b, err := json.Marshal(x)
		if err != nil {
			return x
		}
		var out any
		if json.Unmarshal(b, &out) != nil {
			return x
		}
		return out
	}
	want := norm(v)
	for _, c := range values {
		if reflect.DeepEqual(norm(c), want) {
			return true
		}
	}
	return false
}

// namespaceOfDocument reads the namespace of a stored policy document.
func namespaceOfDocument(document []byte) string {
	var doc struct {
		Namespace string `json:"namespace"`
	}
	_ = json.Unmarshal(document, &doc)
	return doc.Namespace
}

// policyNamespace returns the namespace of a policy: that of its latest
// version, or of its draft while it was never published. found is false
// when the policy does not exist.
func policyNamespace(tx Tx, id string) (namespace string, found bool, err error) {
	latest, err := latestOf(tx, id)
	if err != nil {
		return "", false, err
	}
	if latest != nil {
		return namespaceOfDocument(latest.Document), true, nil
	}
	draft, err := tx.Draft(id)
	if err != nil || draft == nil {
		return "", false, err
	}
	return namespaceOfDocument(draft.Document), true, nil
}

// PolicyNamespace is policyNamespace in a transaction of its own.
func (s *Service) PolicyNamespace(ctx context.Context, id string) (namespace string, found bool, e *Error) {
	err := s.Store.View(ctx, func(tx Tx) (err error) {
		namespace, found, err = policyNamespace(tx, id)
		return err
	})
	if err != nil {
		return "", false, internal(err)
	}
	return namespace, found, nil
}
