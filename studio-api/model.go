package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/spec"
)

// ---- shared outcome types and references (FR-1.9, FR-1.10, ADR-028) --------

// More actions of the audit log.
const (
	ActionOutcomeTypeSave   = "outcome-type.save"
	ActionOutcomeTypeDelete = "outcome-type.delete"
)

// OutcomeType is a shared outcome type: a name for what a policy returns,
// so that callers and other policies know what to expect.
type OutcomeType struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// The definition, as in a policy document: a decision enum or a typed
	// value.
	Kind   string         `json:"kind"`
	Values []string       `json:"values,omitempty"`
	Closed string         `json:"closed,omitempty"`
	Open   string         `json:"open,omitempty"`
	Schema map[string]any `json:"schema,omitempty"`
}

// definition is the type as a policy document writes it.
func (o OutcomeType) definition() map[string]any {
	d := map[string]any{"kind": o.Kind}
	if o.Kind == "enum" {
		values := make([]any, len(o.Values))
		for i, v := range o.Values {
			values[i] = v
		}
		d["values"] = values
		if o.Closed != "" {
			d["closed"] = o.Closed
		}
		if o.Open != "" {
			d["open"] = o.Open
		}
	} else {
		d["schema"] = o.Schema
	}
	return d
}

// parseOutcomeType checks a shared outcome type with the rules a policy
// document is checked with.
func (s *Service) parseOutcomeType(name string, raw json.RawMessage) (OutcomeType, *Error) {
	var o OutcomeType
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		return o, errf(CodeMalformed, "the outcome type is not valid: %v", err)
	}
	if o.Name == "" {
		o.Name = name
	}
	if o.Name != name {
		return o, errf(CodeMalformed, "the outcome type's name is '%s', the address says '%s'", o.Name, name)
	}
	if !validID(name) {
		return o, errf(CodeMalformed, "the name of an outcome type is lower-case letters, digits and single hyphens, starting with a letter, at most %d characters", maxPolicyIDChars)
	}
	if len(o.Description) > 2000 {
		return o, errf(CodeMalformed, "the description is longer than 2000 characters")
	}
	if o.Kind != "enum" && o.Kind != "value" {
		return o, errf(CodeMalformed, "kind is 'enum' for a set of decision values or 'value' for a typed value")
	}
	if o.Kind == "enum" && o.Schema != nil || o.Kind == "value" && (o.Values != nil || o.Closed != "" || o.Open != "") {
		return o, errf(CodeMalformed, "an enum has values, closed and open; a value has a schema")
	}
	// The remaining rules are those of a policy: compile the smallest
	// policy that has this outcome type.
	schema, err := spec.Schema(spec.PolicySchema + "#/$defs/outcomeType")
	if err != nil {
		return o, internal(err)
	}
	def, err := jsonschema.UnmarshalJSON(bytes.NewReader(mustJSONBytes(o.definition())))
	if err != nil {
		return o, internal(err)
	}
	if err := schema.Validate(def); err != nil {
		return o, errf(CodeMalformed, "the outcome type is not valid: %s", firstLineOf(err))
	}
	if o.Kind == "enum" {
		has := func(v string) bool {
			for _, x := range o.Values {
				if x == v {
					return true
				}
			}
			return false
		}
		switch {
		case o.Closed != "" && !has(o.Closed):
			return o, errf(CodeMalformed, "closed value %s is not one of the values", o.Closed)
		case o.Open != "" && !has(o.Open):
			return o, errf(CodeMalformed, "open value %s is not one of the values", o.Open)
		case o.Closed != "" && o.Closed == o.Open:
			return o, errf(CodeMalformed, "closed and open must be different values")
		}
	} else if err := core.CheckSchema(o.Schema); err != nil {
		return o, errf(CodeMalformed, "schema is not a valid JSON Schema: %v", err)
	}
	return o, nil
}

func mustJSONBytes(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("null")
	}
	return b
}

func firstLineOf(err error) string {
	s := err.Error()
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			return s[:i]
		}
	}
	return s
}

// outcomeTypes reads the shared outcome types. One stored under an older
// form is left out, so that it cannot take the others away.
func (s *Service) outcomeTypes(tx Tx) (map[string]OutcomeType, error) {
	stored, err := tx.OutcomeTypes()
	if err != nil {
		return nil, err
	}
	out := make(map[string]OutcomeType, len(stored))
	for name, raw := range stored {
		var o OutcomeType
		if err := json.Unmarshal(raw, &o); err != nil || o.Name != name {
			continue
		}
		out[name] = o
	}
	return out, nil
}

// ListOutcomeTypes returns the shared outcome types, sorted by name.
func (s *Service) ListOutcomeTypes(ctx context.Context) ([]OutcomeType, *Error) {
	out := []OutcomeType{}
	err := s.Store.View(ctx, func(tx Tx) error {
		types, err := s.outcomeTypes(tx)
		for _, o := range types {
			out = append(out, o)
		}
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// PutOutcomeType stores a shared outcome type, new or replacing the one
// with that name. Published versions keep the definition they were
// published with; drafts and the next publish take the new one.
func (s *Service) PutOutcomeType(ctx context.Context, name string, raw json.RawMessage) (*OutcomeType, *Error) {
	if len(raw) > 64<<10 {
		return nil, errf(CodeTooLarge, "the outcome type is larger than 64 KiB")
	}
	o, e := s.parseOutcomeType(name, raw)
	if e != nil {
		return nil, e
	}
	err := s.Store.Update(ctx, func(tx Tx) error {
		stored, err := tx.OutcomeTypes()
		if err != nil {
			return err
		}
		_, replaced := stored[name]
		if err := tx.PutOutcomeType(name, mustJSONBytes(o)); err != nil {
			return err
		}
		return s.audit(ctx, tx, ActionOutcomeTypeSave, "", map[string]any{"outcomeType": name, "replaced": replaced, "definition": o.definition()})
	})
	if err != nil {
		return nil, internal(err)
	}
	return &o, nil
}

// DeleteOutcomeType removes a shared outcome type. Published versions that
// name it keep working: they carry the definition. A draft that names it
// is no longer valid until it names another type or writes its own.
func (s *Service) DeleteOutcomeType(ctx context.Context, name string) *Error {
	err := s.Store.Update(ctx, func(tx Tx) error {
		stored, err := tx.OutcomeTypes()
		if err != nil {
			return err
		}
		if _, ok := stored[name]; !ok {
			return errf(CodeNotFound, "there is no outcome type '%s'", name)
		}
		if err := tx.DeleteOutcomeType(name); err != nil {
			return err
		}
		return s.audit(ctx, tx, ActionOutcomeTypeDelete, "", map[string]any{"outcomeType": name})
	})
	if err != nil {
		return internal(err)
	}
	return nil
}

// compileTx compiles a document as it would run in the first environment:
// with the shared outcome types of the Registry, and with each reference
// resolved to the version of the other policy that answers there. That is
// where a publish makes a version active.
func (s *Service) compileTx(tx Tx, doc map[string]any) (*core.Policy, Validation) {
	opts := core.Options{MaxRules: s.MaxRules, OutcomeTypes: map[string]map[string]any{}, Evaluators: s.Evaluators, AgentReviewPending: true}
	types, err := s.outcomeTypes(tx)
	if err != nil {
		return nil, Validation{Issues: core.Issues{{Severity: "error", Code: "INTERNAL", Message: "the shared outcome types could not be read"}}}
	}
	for name, o := range types {
		opts.OutcomeTypes[name] = o.definition()
	}
	env := s.firstEnvironment()
	var active map[string]int
	linker := &core.Linker{Engines: s.Engines, Options: opts, Lookup: func(id string) (map[string]any, error) {
		if active == nil {
			if active, err = tx.Active(env); err != nil {
				return nil, err
			}
		}
		version := active[id]
		if version == 0 {
			return nil, nil
		}
		v, err := tx.Version(id, version)
		if err != nil || v == nil {
			return nil, err
		}
		// Next to a shadow version, the version before it keeps answering.
		if modeOf(v.Document) == core.ModeShadow {
			behind, err := s.answeringBehind(tx, env, id, version)
			if err != nil {
				return nil, err
			}
			if behind != 0 {
				if v, err = tx.Version(id, behind); err != nil || v == nil {
					return nil, err
				}
			}
		}
		return core.ParseDocument(id+".json", v.Document)
	}}
	p, issues := linker.Compile(doc)
	if issues == nil {
		issues = core.Issues{}
	}
	if p != nil {
		// Structural mistakes that are not errors (FR-2.10): reported
		// with every validation, so the author sees them before publishing.
		issues = append(issues, p.Analyze()...)
		issues = append(issues, referenceIssues(p)...)
	}
	// What the policy's namespace requires (FR-7.8). Errors: a draft that
	// breaks a constraint is invalid, so it cannot be published.
	issues = append(issues, s.namespaceIssues(doc, p)...)
	return p, Validation{Valid: !issues.HasErrors(), Issues: issues}
}

// compile is compileTx in a read of its own.
func (s *Service) compile(ctx context.Context, doc map[string]any) (p *core.Policy, v Validation) {
	err := s.Store.View(ctx, func(tx Tx) error {
		p, v = s.compileTx(tx, doc)
		return nil
	})
	if err != nil {
		return nil, Validation{Issues: core.Issues{{Severity: "error", Code: "INTERNAL", Message: "the Registry could not be read"}}}
	}
	return p, v
}

// referenceIssues: a policy refers to policies of its own namespace and to
// policies that belong to none. Otherwise one team could change what
// another team's policy decides by publishing its own (ADR-024).
func referenceIssues(p *core.Policy) core.Issues {
	var out core.Issues
	for _, ref := range p.References() {
		if ref.Namespace != "" && ref.Namespace != p.Namespace {
			out = append(out, core.Issue{Severity: "error", Code: "REFERENCE_NAMESPACE", Path: "/body",
				Message: fmt.Sprintf("policy %s belongs to the namespace %s; a policy can refer to policies of its own namespace (%s) and to policies without a namespace", ref.ID, ref.Namespace, quotedOrNone(p.Namespace))})
		}
	}
	return out
}

// pinOutcomeType writes the definition of the shared outcome type a draft
// names next to the name. A published version then says what it returns
// wherever it is read, and keeps returning it when the shared type changes.
func (s *Service) pinOutcomeType(tx Tx, raw json.RawMessage) (json.RawMessage, error) {
	var doc struct {
		OutcomeType map[string]any `json:"outcomeType"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw, nil // not a document that compiles; the validation says so
	}
	name, _ := doc.OutcomeType["ref"].(string)
	if name == "" {
		return raw, nil
	}
	types, err := s.outcomeTypes(tx)
	if err != nil {
		return nil, err
	}
	o, ok := types[name]
	if !ok {
		return raw, nil
	}
	// Key order as a person would write it.
	pinned := []byte(`{"ref":` + string(mustJSONBytes(name)))
	def := o.definition()
	for _, k := range []string{"kind", "values", "closed", "open", "schema"} {
		if v, ok := def[k]; ok {
			pinned = append(pinned, []byte(`,"`+k+`":`+string(mustJSONBytes(v)))...)
		}
	}
	pinned = append(pinned, '}')
	return setTopLevel(raw, "outcomeType", json.RawMessage(pinned))
}
