// Package core is the evaluation library shared by Studio and Verdict
// (ADR-002): one implementation of policy validation, compilation and
// evaluation, so what is tested in Studio is what runs in Verdict. The
// contracts it implements are in /spec; the conformance vectors there are
// its acceptance test.
package core

import "encoding/json"

// Statuses of an evaluation (FR-1.3).
const (
	Fired         = "FIRED"
	NotApplicable = "NOT_APPLICABLE"
	Indeterminate = "INDETERMINATE"
	// Escalate: the policy could not be evaluated and says that a person
	// or another system has to decide (onIndeterminate: escalate, FR-4.8).
	// It is a status of an output, never of a rule.
	Escalate = "ESCALATE"
)

// ReasonEscalated is the reason of an output with status ESCALATE.
const ReasonEscalated = "The policy could not be evaluated and asks for the decision to be escalated"

// Causes of an INDETERMINATE evaluation, and the standard reason of each.
// The reason text is part of the output contract (spec/policy.md).
const (
	CauseInvalidInput    = "INVALID_INPUT"
	CauseExpressionError = "EXPRESSION_ERROR"
	CauseInvalidOutcome  = "INVALID_OUTCOME"
	CauseAmbiguousMatch  = "AMBIGUOUS_MATCH"
	// An evaluator leaf (FR-1.11, FR-4.10) failed, did not answer within
	// its timeout, or is not called: its circuit is open or the place
	// that evaluates has no such evaluator.
	CauseEvaluatorError       = "EVALUATOR_ERROR"
	CauseEvaluatorTimeout     = "EVALUATOR_TIMEOUT"
	CauseEvaluatorUnavailable = "EVALUATOR_UNAVAILABLE"

	ReasonInvalidInput    = "Input does not match the input schema"
	ReasonExpressionError = "A rule could not be evaluated"
	ReasonInvalidOutcome  = "A rule produced an outcome that does not match the outcome type"
	ReasonAmbiguousMatch  = "More than one row of a unique decision table matched"

	ReasonEvaluatorError       = "An evaluator failed"
	ReasonEvaluatorTimeout     = "An evaluator did not answer in time"
	ReasonEvaluatorUnavailable = "An evaluator is not available"
)

func standardReason(cause string) string {
	switch cause {
	case CauseInvalidInput:
		return ReasonInvalidInput
	case CauseInvalidOutcome:
		return ReasonInvalidOutcome
	case CauseAmbiguousMatch:
		return ReasonAmbiguousMatch
	case CauseEvaluatorError:
		return ReasonEvaluatorError
	case CauseEvaluatorTimeout:
		return ReasonEvaluatorTimeout
	case CauseEvaluatorUnavailable:
		return ReasonEvaluatorUnavailable
	}
	return ReasonExpressionError
}

// DraftBundle is trace.bundle for an evaluation outside any bundle.
const DraftBundle = "draft"

// Output is the output contract (spec/output.schema.json).
type Output struct {
	Status      string           `json:"status"`
	Outcome     any              `json:"outcome,omitempty"`
	Reason      string           `json:"reason,omitempty"`
	Obligations []map[string]any `json:"obligations"`
	Trace       Trace            `json:"trace"`
	// DecidedBy names the rules of the policy the outcome comes from: the
	// one rule that decided, or every rule a sum or a collecting table put
	// together. It is empty when no rule gave the outcome: the default or
	// onIndeterminate did, or there is none. It is not part of the output
	// contract and not sent to a caller; the decision log records it
	// (FR-5.6).
	DecidedBy []string `json:"-"`
}

// Trace explains an Output.
type Trace struct {
	Policy                 string              `json:"policy"`
	Version                int                 `json:"version"`
	Bundle                 string              `json:"bundle"`
	Mode                   string              `json:"mode"`
	DefaultApplied         bool                `json:"defaultApplied"`
	OnIndeterminateApplied bool                `json:"onIndeterminateApplied"`
	Indeterminate          *IndeterminateTrace `json:"indeterminate,omitempty"`
	Evaluated              []TraceNode         `json:"evaluated"`
}

// IndeterminateTrace says why an evaluation was INDETERMINATE.
type IndeterminateTrace struct {
	Cause   string `json:"cause"`
	Rule    string `json:"rule,omitempty"`
	Message string `json:"message,omitempty"`
}

// TraceNode is one evaluated rule. For a reference to another policy it
// also says which policy and version stood in its place and what was
// evaluated there.
type TraceNode struct {
	Rule    string `json:"rule"`
	Status  string `json:"status"`
	Skipped bool   `json:"skipped,omitempty"`
	Error   string `json:"error,omitempty"`

	Policy                 string      `json:"policy,omitempty"`
	Version                int         `json:"version,omitempty"`
	DefaultApplied         bool        `json:"defaultApplied,omitempty"`
	OnIndeterminateApplied bool        `json:"onIndeterminateApplied,omitempty"`
	Evaluated              []TraceNode `json:"evaluated,omitempty"`

	// For an evaluator leaf (FR-1.11): the evaluator that was asked, and
	// its type. Present whether or not it answered.
	Evaluator     string `json:"evaluator,omitempty"`
	EvaluatorType string `json:"evaluatorType,omitempty"`
	// On a classifier leaf with a classify part: the score the classifier
	// gave each label the policy asks about (FR-6.3).
	Scores map[string]float64 `json:"scores,omitempty"`
}

// PlainJSON converts a value to the plain JSON value model (maps, slices,
// float64, string, bool, nil), as a round trip through JSON would.
func PlainJSON(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}
