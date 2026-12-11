// Package evaluator defines the evaluator-leaf interface (ADR-015,
// ADR-030, FR-1.11). A leaf is a node of a policy that is answered outside
// the policy's own rules: by an external engine, a classifier or an agent.
// It gets the input of the decision and returns what a rule returns: an
// outcome, or that it does not apply.
//
// A leaf may be slow, unavailable or not deterministic, which a rule never
// is. Core therefore calls it with a deadline that is part of the policy,
// stops calling one that keeps failing, and records in the trace which
// evaluator answered.
package evaluator

import (
	"context"
	"sync"
)

// InterfaceVersion is the version of this contract.
const InterfaceVersion = 1

// The types of evaluator. A policy states the type of each leaf, so that
// the rules for a type can be checked where the evaluator itself is not
// available, and a runtime refuses a leaf whose evaluator is of another
// type.
const (
	TypeEngine     = "engine"     // an external decision engine, such as OPA or a DMN service
	TypeClassifier = "classifier" // a model that labels content
	TypeAgent      = "agent"      // a model that judges; never enforcing without review (FR-6.4)
)

// Capabilities is what an evaluator reports about itself.
type Capabilities struct {
	InterfaceVersion int    `json:"interfaceVersion"`
	Name             string `json:"name"`
	Type             string `json:"type"`
	// Deterministic: the same request always gets the same result.
	Deterministic bool   `json:"deterministic"`
	Version       string `json:"version,omitempty"`
}

// Request is one call of a leaf.
type Request struct {
	Policy  string         // the policy that holds the leaf
	Version int            // its version; 0 for a draft
	Node    string         // the id of the leaf
	Input   map[string]any // the input of the decision, as plain JSON values
	Params  map[string]any // the leaf's `params` from the policy, nil when it has none

	// For a classifier leaf with a `classify` part (FR-6.3): the text to
	// label and the labels the policy asks about. Input is then not sent:
	// a classifier gets the text and nothing else of the decision.
	Text   string
	Labels []string
}

// Result statuses. A leaf that cannot answer returns an error, not a
// status: Core turns it into INDETERMINATE.
const (
	Fired         = "FIRED"
	NotApplicable = "NOT_APPLICABLE"
)

// Result is what a leaf answers.
type Result struct {
	Status      string
	Outcome     any // for FIRED; Core checks it against the policy's outcome type
	Reason      string
	Obligations []map[string]any

	// Scores is the answer to a request with Labels: for each label a
	// score from 0 to 1. The policy's thresholds decide what a score
	// means, so Status and Outcome are not used.
	Scores map[string]float64
}

// Evaluator answers leaves. Evaluate must be safe for concurrent use and
// must return when ctx ends.
type Evaluator interface {
	Capabilities() Capabilities
	Evaluate(ctx context.Context, req Request) (Result, error)
}

// ParamChecker is implemented by an evaluator that can tell, when a policy
// is loaded, that a leaf's params are not ones it can work with.
type ParamChecker interface {
	CheckParams(params map[string]any) error
}

// Resolver finds an evaluator by the name a policy uses for it.
type Resolver interface {
	Evaluator(name string) (Evaluator, bool)
}

// Registry is a Resolver that evaluators are added to.
type Registry struct {
	mu sync.RWMutex
	by map[string]Evaluator
}

// NewRegistry returns a registry that holds the given evaluators under
// the names they report.
func NewRegistry(evaluators ...Evaluator) *Registry {
	r := &Registry{by: map[string]Evaluator{}}
	for _, e := range evaluators {
		r.Register(e)
	}
	return r
}

// Register adds an evaluator, replacing one of the same name.
func (r *Registry) Register(e Evaluator) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.by[e.Capabilities().Name] = e
}

// Evaluator implements Resolver.
func (r *Registry) Evaluator(name string) (Evaluator, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.by[name]
	return e, ok
}

// Names lists the registered evaluators with their types.
func (r *Registry) Names() map[string]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := map[string]string{}
	for name, e := range r.by {
		out[name] = e.Capabilities().Type
	}
	return out
}
