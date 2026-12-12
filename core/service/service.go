// Package service is the transport-neutral decision service (ADR-016
// decision 1, FR-8.1). It takes a request and returns the output contract
// or an error from the one error model; it knows no protocol. Every
// interface of Verdict is a thin adapter over it, so all of them answer the
// same request the same way.
package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/spec"
)

// Error codes of the decision scope (spec/error-model.yaml).
const (
	MalformedRequest = "MALFORMED_REQUEST"
	PolicyNotFound   = "POLICY_NOT_FOUND"
	VersionNotFound  = "VERSION_NOT_FOUND"
	NoBundle         = "NO_BUNDLE"
	Internal         = "INTERNAL"
)

// Error is a request that could not be answered. It is never a decision
// and never reads as an allow (NFR-12).
type Error struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Request is a decoded decide request (spec/decide-request.schema.json).
type Request struct {
	Policy  string
	Version int // 0 asks for the active version
	Input   map[string]any
}

var printer = message.NewPrinter(language.English)

// ParseRequest decodes and validates a JSON request body.
func ParseRequest(body []byte) (Request, *Error) {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return Request{}, &Error{Code: MalformedRequest, Message: "the request body is not valid JSON"}
	}
	return RequestFromValue(v)
}

// RequestFromValue validates an already decoded request (plain JSON
// values) against the request schema.
func RequestFromValue(v any) (Request, *Error) {
	schema, err := spec.Schema(spec.RequestSchema)
	if err != nil {
		return Request{}, &Error{Code: Internal, Message: "internal error"}
	}
	if err := schema.Validate(v); err != nil {
		msg := "the request does not match the decide request schema"
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			leaf := ve
			for len(leaf.Causes) > 0 {
				leaf = leaf.Causes[0]
			}
			at := ""
			if len(leaf.InstanceLocation) > 0 {
				at = fmt.Sprintf(" at /%s", joinPath(leaf.InstanceLocation))
			}
			msg = fmt.Sprintf("invalid request%s: %s", at, leaf.ErrorKind.LocalizedString(printer))
		}
		return Request{}, &Error{Code: MalformedRequest, Message: msg}
	}
	m := v.(map[string]any)
	req := Request{Policy: m["policy"].(string), Input: m["input"].(map[string]any)}
	switch n := m["version"].(type) {
	case json.Number:
		i, _ := n.Int64()
		req.Version = int(i)
	case float64:
		req.Version = int(n)
	case int:
		req.Version = n
	case int64:
		req.Version = int(n)
	}
	return req, nil
}

func joinPath(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "/"
		}
		out += p
	}
	return out
}

// Service answers decide requests from the bundle it currently holds.
// The zero value has no bundle. It is safe for concurrent use; swapping the
// bundle is atomic, and each decision is made entirely by one bundle
// (NFR-5).
type Service struct {
	current atomic.Pointer[bundle.Loaded]
}

// New returns a service without a bundle.
func New() *Service { return &Service{} }

// Swap makes b the active bundle in one step and returns the previous one.
// b must come from bundle.Load, which has already validated it.
func (s *Service) Swap(b *bundle.Loaded) *bundle.Loaded { return s.current.Swap(b) }

// Bundle returns the active bundle, or nil.
func (s *Service) Bundle() *bundle.Loaded { return s.current.Load() }

// Decide answers one request. A decision of any status is a success; an
// *Error means the request could not be answered.
func (s *Service) Decide(req Request) (core.Output, *Error) {
	out, _, err := s.DecideWith(req)
	return out, err
}

// DecideWith is Decide that also returns the policy that answered, for
// callers that need its settings, such as what it keeps out of the log.
func (s *Service) DecideWith(req Request) (core.Output, *core.Policy, *Error) {
	d, err := s.DecideAll(req)
	return d.Output, d.Policy, err
}

// Evaluation is the result of evaluating one policy version.
type Evaluation struct {
	Output core.Output
	Policy *core.Policy
}

// Decision is everything one request produced (ADR-023): the answer for
// the caller, and the evaluations of shadow versions, which the caller
// never sees and which exist to be logged and compared.
type Decision struct {
	Output core.Output  // the answer
	Policy *core.Policy // the policy version that answered
	// NoVerdict: the answering version is itself in shadow mode. Output is
	// then a placeholder that says so, and the real result is the first of
	// Shadows.
	NoVerdict bool
	Shadows   []Evaluation
}

// DecideAll answers one request and also returns what its shadow versions
// said.
func (s *Service) DecideAll(req Request) (Decision, *Error) {
	b := s.current.Load()
	if b == nil {
		return Decision{}, &Error{Code: NoBundle, Message: "no bundle is loaded"}
	}
	return decideIn(b, req)
}

// BatchResult is the answer to one entry of a batch: an output, or the
// error a single decide would have returned for that entry.
type BatchResult struct {
	Request Request
	Output  core.Output
	Policy  *core.Policy // the policy that answered; nil with Err
	Err     *Error
	// As in Decision.
	NoVerdict bool
	Shadows   []Evaluation
}

// BatchFromValue checks the batch envelope (spec/decide-batch-request.schema.json)
// and returns its entries undecoded. maxItems bounds the number of entries.
func BatchFromValue(v any, maxItems int) ([]any, *Error) {
	schema, err := spec.Schema(spec.BatchRequestSchema)
	if err != nil {
		return nil, &Error{Code: Internal, Message: "internal error"}
	}
	if err := schema.Validate(v); err != nil {
		return nil, &Error{Code: MalformedRequest, Message: `a batch is an object with one property, "requests", holding at least one request`}
	}
	items := v.(map[string]any)["requests"].([]any)
	if maxItems > 0 && len(items) > maxItems {
		return nil, &Error{Code: MalformedRequest, Message: fmt.Sprintf("the batch has %d requests, more than the limit of %d", len(items), maxItems)}
	}
	return items, nil
}

// ParseBatch decodes a JSON batch body.
func ParseBatch(body []byte, maxItems int) ([]any, *Error) {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return nil, &Error{Code: MalformedRequest, Message: "the request body is not valid JSON"}
	}
	return BatchFromValue(v, maxItems)
}

// DecideBatch answers every entry exactly as Decide would, in order, and
// against one bundle: the one active when the batch arrives, even if another
// is activated meanwhile (FR-4.6, NFR-5). An entry that cannot be answered
// gets its error in its own result; without a bundle that is NO_BUNDLE for
// every well-formed entry.
func (s *Service) DecideBatch(items []any) []BatchResult {
	b := s.current.Load()
	results := make([]BatchResult, len(items))
	for i, item := range items {
		req, perr := RequestFromValue(item)
		switch {
		case perr != nil:
			results[i].Err = perr
		case b == nil:
			results[i].Err = &Error{Code: NoBundle, Message: "no bundle is loaded"}
		default:
			results[i].Request = req
			d, err := decideIn(b, req)
			results[i].Output, results[i].Policy, results[i].NoVerdict, results[i].Shadows, results[i].Err = d.Output, d.Policy, d.NoVerdict, d.Shadows, err
		}
	}
	return results
}

func decideIn(b *bundle.Loaded, req Request) (Decision, *Error) {
	p, found := b.Policy(req.Policy, req.Version)
	if !found {
		return Decision{}, &Error{Code: PolicyNotFound, Message: fmt.Sprintf("policy %q is not in the loaded bundle", req.Policy)}
	}
	if p == nil {
		return Decision{}, &Error{Code: VersionNotFound, Message: fmt.Sprintf("policy %q has no version %d in the loaded bundle", req.Policy, req.Version)}
	}
	out := p.Evaluate(req.Input)
	out.Trace.Bundle = b.Hash
	if p.Mode == core.ModeShadow {
		// Evaluated for the log only. The caller learns that the policy
		// is in shadow mode and nothing of what it would have said.
		return Decision{Output: noVerdict(p, b.Hash), Policy: p, NoVerdict: true, Shadows: []Evaluation{{out, p}}}, nil
	}
	d := Decision{Output: out, Policy: p}
	if req.Version == 0 {
		for _, sp := range b.Shadows(req.Policy) {
			so := sp.Evaluate(req.Input)
			so.Trace.Bundle = b.Hash
			d.Shadows = append(d.Shadows, Evaluation{so, sp})
		}
	}
	return d, nil
}

// noVerdict is what a caller gets from a policy in shadow mode: no
// outcome, and the reason.
func noVerdict(p *core.Policy, bundleHash string) core.Output {
	return core.Output{
		Status:      core.NotApplicable,
		Reason:      "the policy is in shadow mode: it is evaluated and logged, and gives no verdict",
		Obligations: []map[string]any{},
		Trace:       core.Trace{Policy: p.ID, Version: p.Version, Bundle: bundleHash, Mode: core.ModeShadow, Evaluated: []core.TraceNode{}},
	}
}

// DecideValue validates a decoded request and answers it. It is the entry
// point for adapters whose transport already produced plain values.
func (s *Service) DecideValue(v any) (core.Output, *Error) {
	req, perr := RequestFromValue(v)
	if perr != nil {
		return core.Output{}, perr
	}
	return s.Decide(req)
}

// Permits says whether an output is a yes for a caller that can only act
// on yes or no (ADR-029): FIRED with the open decision of the policy's
// outcome type, or with the value true. Everything else is a no, also a
// decision enum without an open value.
func Permits(p *core.Policy, out core.Output) bool {
	if out.Status != core.Fired {
		return false
	}
	if b, ok := out.Outcome.(bool); ok {
		return b
	}
	s, ok := out.Outcome.(string)
	if !ok || p == nil {
		return false
	}
	ot, _ := p.Doc["outcomeType"].(map[string]any)
	open, _ := ot["open"].(string)
	return open != "" && s == open
}

// Verdict reads a decision as yes or no (ADR-034). binding is what the
// caller acts on. An advisory answer does not bind, so it never blocks:
// binding is yes, and advice is what the policy said. A policy that only
// has a shadow version, a failure and an escalation are never a yes.
func Verdict(d Decision) (binding, advice, advisory bool) {
	said := !d.NoVerdict && Permits(d.Policy, d.Output)
	if !d.NoVerdict && d.Output.Trace.Mode == core.ModeAdvisory {
		return true, said, true
	}
	return said, said, false
}
