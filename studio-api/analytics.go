package studio

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/bassemZohdy/policy-manager/core"
)

// ---- feedback analytics (FR-5.6, ADR-040) ----------------------------------
//
// What the stored decisions of a period say about a policy: how often
// each rule gave the answer, which rules never did, where a shadow version
// disagreed with the answer callers got, and which decisions a person
// overrode. It is a report. Nothing here writes a policy, a draft, a test
// case or a deployment: a person reads it and changes the policy the way
// every change is made.

// Bounds of analytics and of an override.
const (
	MaxAnalyticsDecisions = 50000 // the newest decisions one report reads
	MaxAnalyticsListed    = 50    // transitions and overrides listed in a report
	MaxOverrideReason     = 2000
	MaxOverrideOutcome    = 16 * 1024
	analyticsPage         = 1000
)

// ActionOverride and ActionOverrideRemove are the audit actions of an
// override.
const (
	ActionOverride       = "decision.override"
	ActionOverrideRemove = "decision.override.remove"
)

// Override is the record that a person decided otherwise than a policy
// did. It is a note on a stored decision and goes when that decision goes.
type Override struct {
	Decision     string    `json:"decision"`
	Policy       string    `json:"policy"`
	Version      int       `json:"version"`
	Environment  string    `json:"environment"`
	DecisionTime time.Time `json:"decisionTime"`
	// Recorded is what the policy answered.
	Recorded ReplayAnswer `json:"recorded"`
	// DecidedBy names the rules that answer came from, when the record
	// says so.
	DecidedBy []string `json:"decidedBy"`
	// Outcome is what the person decided instead, when it was given.
	Outcome any    `json:"outcome,omitempty"`
	Reason  string `json:"reason"`
	// Person is who overrode, when somebody else recorded it for them.
	Person string    `json:"person,omitempty"`
	Actor  string    `json:"actor"` // who recorded it
	Time   time.Time `json:"time"`
}

// OverrideFilter selects overrides by the decision they are about.
type OverrideFilter struct {
	Policy, Environment string
	From, To            time.Time // of the decision; From inclusive, To exclusive; zero is open
	Limit               int       // zero is all
}

func (f OverrideFilter) matches(o *Override) bool {
	return (f.Policy == "" || o.Policy == f.Policy) && (f.Environment == "" || o.Environment == f.Environment) &&
		(f.From.IsZero() || !o.DecisionTime.Before(f.From)) && (f.To.IsZero() || o.DecisionTime.Before(f.To))
}

// OverrideInput is what a caller says about an override.
type OverrideInput struct {
	Outcome json.RawMessage `json:"outcome"`
	Reason  string          `json:"reason"`
	Person  string          `json:"person"`
}

// what analytics read of a record.
type analyzedRecord struct {
	DecidedBy []string `json:"decidedBy"`
	Output    struct {
		Status  string          `json:"status"`
		Outcome json.RawMessage `json:"outcome"`
		Reason  string          `json:"reason"`
		Trace   struct {
			DefaultApplied         bool             `json:"defaultApplied"`
			OnIndeterminateApplied bool             `json:"onIndeterminateApplied"`
			Evaluated              []core.TraceNode `json:"evaluated"`
		} `json:"trace"`
	} `json:"output"`
	Answered *struct {
		Version int             `json:"version"`
		Status  string          `json:"status"`
		Outcome json.RawMessage `json:"outcome"`
	} `json:"answered"`
}

// decidedBy names the rules the answer of a record came from, and whether
// that is known. A record written before the runtime said so is read from
// its trace: a single rule that fired is the one that decided, and with
// several the trace alone does not say which.
func (r *analyzedRecord) decidedBy() (rules []string, known bool) {
	if r.Output.Status != core.Fired || r.Output.Trace.DefaultApplied || r.Output.Trace.OnIndeterminateApplied {
		return nil, true
	}
	if len(r.DecidedBy) > 0 {
		return r.DecidedBy, true
	}
	var fired []string
	for _, n := range r.Output.Trace.Evaluated {
		if n.Status == core.Fired {
			fired = append(fired, n.Rule)
		}
	}
	if len(fired) == 1 {
		return fired, true
	}
	return nil, false
}

// PutOverride records that a person decided otherwise than the stored
// decision says, replacing an earlier record about the same decision.
func (s *Service) PutOverride(ctx context.Context, decision string, in OverrideInput) (*Override, *Error) {
	d, e := s.GetDecision(ctx, decision)
	if e != nil {
		return nil, e
	}
	if d.Shadow {
		return nil, errf(CodeConflict, "decision '%s' is the record of a shadow version: no caller received it, so nobody can have overridden it", decision)
	}
	in.Reason, in.Person = strings.TrimSpace(in.Reason), strings.TrimSpace(in.Person)
	if in.Reason == "" || len(in.Reason) > MaxOverrideReason {
		return nil, errf(CodeMalformed, "'reason' says why the person decided otherwise, in at most %d characters", MaxOverrideReason)
	}
	if len(in.Person) > maxDecisionField {
		return nil, errf(CodeMalformed, "'person' is at most %d characters", maxDecisionField)
	}
	if len(in.Outcome) > MaxOverrideOutcome {
		return nil, errf(CodeMalformed, "'outcome' is at most %d bytes", MaxOverrideOutcome)
	}
	var rec analyzedRecord
	json.Unmarshal(d.Record, &rec)
	o := Override{
		Decision: d.ID, Policy: d.Policy, Version: d.Version, Environment: d.Environment, DecisionTime: d.Time,
		Recorded: ReplayAnswer{Status: rec.Output.Status, Reason: rec.Output.Reason}, DecidedBy: []string{},
		Reason: in.Reason, Person: in.Person, Actor: actorOf(ctx), Time: s.now(),
	}
	if len(rec.Output.Outcome) > 0 {
		json.Unmarshal(rec.Output.Outcome, &o.Recorded.Outcome)
	}
	if by, _ := rec.decidedBy(); by != nil {
		o.DecidedBy = by
	}
	if len(in.Outcome) > 0 && string(in.Outcome) != "null" {
		if json.Unmarshal(in.Outcome, &o.Outcome) != nil {
			return nil, errf(CodeMalformed, "'outcome' is not JSON")
		}
	}
	if err := s.Store.PutOverride(ctx, o); err != nil {
		return nil, internal(err)
	}
	if err := s.Store.Update(ctx, func(tx Tx) error {
		return s.audit(ctx, tx, ActionOverride, o.Policy, map[string]any{"decision": o.Decision, "version": o.Version, "environment": o.Environment})
	}); err != nil {
		return nil, internal(err)
	}
	return &o, nil
}

// DeleteOverride takes back the record of an override.
func (s *Service) DeleteOverride(ctx context.Context, decision string) *Error {
	notFound := errf(CodeNotFound, "decision '%s' has no record of an override", decision)
	if !s.DecisionsEnabled || !decisionID.MatchString(decision) {
		return notFound
	}
	o, err := s.Store.Override(ctx, decision)
	if err != nil {
		return internal(err)
	}
	if o == nil {
		return notFound
	}
	if _, err := s.Store.DeleteOverride(ctx, decision); err != nil {
		return internal(err)
	}
	if err := s.Store.Update(ctx, func(tx Tx) error {
		return s.audit(ctx, tx, ActionOverrideRemove, o.Policy, map[string]any{"decision": o.Decision, "version": o.Version, "environment": o.Environment})
	}); err != nil {
		return internal(err)
	}
	return nil
}

// AnalyticsRequest names the decisions to report on.
type AnalyticsRequest struct {
	Environment string    // only decisions made there; empty is all
	Version     int       // only decisions of this version; zero is all
	From, To    time.Time // only decisions in this time; zero is open
}

// RuleStats counts what one rule did in the decisions of a report. A
// reference to another policy and an evaluator leaf count as the rule
// they are in this policy.
type RuleStats struct {
	Rule string `json:"rule"`
	// InVersion: a rule of the version the report lists the rules of.
	// False for a rule that only older or newer versions have.
	InVersion bool `json:"inVersion"`
	// Evaluated: decisions in which the rule was reached.
	Evaluated int `json:"evaluated"`
	// Fired: decisions in which its condition held.
	Fired int `json:"fired"`
	// Decided: decisions whose answer came from this rule, alone or put
	// together with other rules by a sum or a collecting table.
	Decided int `json:"decided"`
	// Overruled: decisions in which the rule fired and other rules gave
	// the answer.
	Overruled int `json:"overruled"`
	// Indeterminate: decisions in which the rule could not be evaluated.
	Indeterminate int `json:"indeterminate"`
	// Overridden: decisions this rule decided that a person overrode.
	Overridden int `json:"overridden"`
}

// VersionCount is how many decisions of a report a version made.
type VersionCount struct {
	Version   int `json:"version"`
	Decisions int `json:"decisions"`
	// Differs: for a shadow version, how many of them are not what the
	// caller got.
	Differs int `json:"differs,omitempty"`
}

// ShadowStats is where shadow versions disagreed with the answers given.
type ShadowStats struct {
	Decisions int            `json:"decisions"`
	Differs   int            `json:"differs"`
	Versions  []VersionCount `json:"versions"`
	// Transitions counts the disagreements from what the caller got to
	// what the shadow version said, the most frequent first, at most
	// MaxAnalyticsListed.
	Transitions []ReplayTransition `json:"transitions"`
}

// OverrideStats is what people overrode.
type OverrideStats struct {
	Count int `json:"count"`
	// Recent lists the overrides of the newest decisions, at most
	// MaxAnalyticsListed.
	Recent []Override `json:"recent"`
}

// Analytics is the report on the stored decisions of a policy.
type Analytics struct {
	Policy      string     `json:"policy"`
	Environment string     `json:"environment,omitempty"`
	From        *time.Time `json:"from,omitempty"`
	To          *time.Time `json:"to,omitempty"`
	// RulesOf is the version whose rules are listed: the one asked for,
	// or the latest published. Zero when the policy has no version.
	RulesOf int `json:"rulesOf"`
	// Decisions counts the answers callers got. Shadow records are
	// counted under Shadow only.
	Decisions int `json:"decisions"`
	// Truncated: more decisions matched than one report reads; the newest
	// were read.
	Truncated bool           `json:"truncated"`
	Oldest    *time.Time     `json:"oldest,omitempty"`
	Newest    *time.Time     `json:"newest,omitempty"`
	Statuses  map[string]int `json:"statuses"`
	Versions  []VersionCount `json:"versions"`
	// Where the answers came from. ByRules + ByDefault + ByOnIndeterminate
	// + Unanswered = Decisions.
	ByRules           int `json:"byRules"`
	ByDefault         int `json:"byDefault"`
	ByOnIndeterminate int `json:"byOnIndeterminate"`
	Unanswered        int `json:"unanswered"` // NOT_APPLICABLE, INDETERMINATE or ESCALATE
	// Unattributed: decisions the rules answered whose record does not
	// say which rule did. A runtime older than this report writes those
	// when more than one rule fired.
	Unattributed int         `json:"unattributed"`
	Rules        []RuleStats `json:"rules"`
	// NeverDecided names the rules of RulesOf that decided nothing in
	// these decisions.
	NeverDecided []string      `json:"neverDecided"`
	Shadow       ShadowStats   `json:"shadow"`
	Overrides    OverrideStats `json:"overrides"`
}

// ruleIDs lists the rules of a policy document in document order: what a
// trace can name. Rule sets and tables are not rules; their children and
// rows are.
func ruleIDs(doc map[string]any) []string {
	var out []string
	var walk func(n map[string]any)
	walk = func(n map[string]any) {
		for _, key := range []string{"rules", "rows"} {
			if list, ok := n[key].([]any); ok {
				for _, c := range list {
					if m, ok := c.(map[string]any); ok {
						walk(m)
					}
				}
				return
			}
		}
		if id, _ := n["id"].(string); id != "" {
			out = append(out, id)
		}
	}
	if body, ok := doc["body"].(map[string]any); ok {
		walk(body)
	}
	return out
}

// Analyze reports on the stored decisions of a policy (FR-5.6). It reads
// and changes nothing.
func (s *Service) Analyze(ctx context.Context, id string, req AnalyticsRequest) (*Analytics, *Error) {
	if !s.DecisionsEnabled {
		return nil, errf(CodeDisabled, "the decision store is switched off (studio.decisions.enabled), so there are no stored decisions to report on")
	}
	a := &Analytics{
		Policy: id, Environment: req.Environment, Statuses: map[string]int{}, Versions: []VersionCount{}, Rules: []RuleStats{}, NeverDecided: []string{},
		Shadow:    ShadowStats{Versions: []VersionCount{}, Transitions: []ReplayTransition{}},
		Overrides: OverrideStats{Recent: []Override{}},
	}
	if !req.From.IsZero() {
		a.From = &req.From
	}
	if !req.To.IsZero() {
		a.To = &req.To
	}
	var raw json.RawMessage
	err := s.Store.View(ctx, func(tx Tx) error {
		if _, found, err := policyNamespace(tx, id); err != nil {
			return err
		} else if !found {
			return errf(CodeNotFound, "policy '%s' does not exist", id)
		}
		if req.Version > 0 {
			v, err := tx.Version(id, req.Version)
			if err != nil {
				return err
			}
			if v == nil {
				return errf(CodeNotFound, "policy '%s' has no version %d", id, req.Version)
			}
			raw, a.RulesOf = v.Document, v.Version
			return nil
		}
		versions, err := tx.Versions(id)
		if err == nil && len(versions) > 0 {
			raw, a.RulesOf = versions[0].Document, versions[0].Version
		}
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	stats := map[string]*RuleStats{}
	var order []string
	rule := func(id string) *RuleStats {
		if stats[id] == nil {
			stats[id] = &RuleStats{Rule: id}
			order = append(order, id)
		}
		return stats[id]
	}
	if raw != nil {
		var doc map[string]any
		if json.Unmarshal(raw, &doc) == nil {
			for _, r := range ruleIDs(doc) {
				rule(r).InVersion = true
			}
		}
	}

	answered, shadow := map[int]int{}, map[int]*VersionCount{}
	transitions := map[[2]string]int{}
	decided := map[string][]string{} // decision id -> the rules that decided it, for the overrides
	f := DecisionFilter{Policy: id, Environment: req.Environment, From: req.From, To: req.To, Limit: analyticsPage}
	read := 0
pages:
	for {
		page, err := s.Store.DecisionRecords(ctx, f)
		if err != nil {
			return nil, internal(err)
		}
		for i := range page {
			d := &page[i]
			if req.Version > 0 && d.Version != req.Version {
				continue
			}
			if read == MaxAnalyticsDecisions {
				a.Truncated = true
				break pages
			}
			read++
			var rec analyzedRecord
			json.Unmarshal(d.Record, &rec)
			if d.Shadow {
				a.Shadow.Decisions++
				if shadow[d.Version] == nil {
					shadow[d.Version] = &VersionCount{Version: d.Version}
				}
				shadow[d.Version].Decisions++
				if d.Differs {
					a.Shadow.Differs++
					shadow[d.Version].Differs++
					if rec.Answered != nil {
						transitions[[2]string{answerText(rec.Answered.Status, rec.Answered.Outcome), answerText(rec.Output.Status, rec.Output.Outcome)}]++
					}
				}
				continue
			}
			at := d.Time
			if a.Newest == nil {
				a.Newest = &at
			}
			a.Oldest = &at
			a.Decisions++
			a.Statuses[d.Status]++
			answered[d.Version]++
			by, known := rec.decidedBy()
			switch {
			case rec.Output.Status != core.Fired:
				a.Unanswered++
			case rec.Output.Trace.DefaultApplied:
				a.ByDefault++
			case rec.Output.Trace.OnIndeterminateApplied:
				a.ByOnIndeterminate++
			default:
				a.ByRules++
				if !known {
					a.Unattributed++
				}
			}
			won := map[string]bool{}
			for _, r := range by {
				if !won[r] {
					won[r] = true
					rule(r).Decided++
				}
			}
			if len(by) > 0 {
				decided[d.ID] = by
			}
			seen := map[string]bool{}
			for _, n := range rec.Output.Trace.Evaluated {
				if n.Rule == "" || seen[n.Rule] {
					continue
				}
				seen[n.Rule] = true
				st := rule(n.Rule)
				st.Evaluated++
				switch n.Status {
				case core.Fired:
					st.Fired++
					if known && len(by) > 0 && !won[n.Rule] {
						st.Overruled++
					}
				case core.Indeterminate:
					st.Indeterminate++
				}
			}
		}
		if len(page) < analyticsPage {
			break
		}
		f.Before = page[len(page)-1].ID
	}

	overrides, err := s.Store.Overrides(ctx, OverrideFilter{Policy: id, Environment: req.Environment, From: req.From, To: req.To})
	if err != nil {
		return nil, internal(err)
	}
	for i := range overrides {
		o := &overrides[i]
		if req.Version > 0 && o.Version != req.Version {
			continue
		}
		a.Overrides.Count++
		if len(a.Overrides.Recent) < MaxAnalyticsListed {
			a.Overrides.Recent = append(a.Overrides.Recent, *o)
		}
		by := decided[o.Decision]
		if by == nil {
			by = o.DecidedBy // the decision is beyond what this report read
		}
		for _, r := range by {
			rule(r).Overridden++
		}
	}

	for _, r := range order {
		st := stats[r]
		a.Rules = append(a.Rules, *st)
		if st.InVersion && st.Decided == 0 {
			a.NeverDecided = append(a.NeverDecided, r)
		}
	}
	for v, n := range answered {
		a.Versions = append(a.Versions, VersionCount{Version: v, Decisions: n})
	}
	sort.Slice(a.Versions, func(i, j int) bool { return a.Versions[i].Version > a.Versions[j].Version })
	for _, v := range shadow {
		a.Shadow.Versions = append(a.Shadow.Versions, *v)
	}
	sort.Slice(a.Shadow.Versions, func(i, j int) bool { return a.Shadow.Versions[i].Version > a.Shadow.Versions[j].Version })
	for k, n := range transitions {
		a.Shadow.Transitions = append(a.Shadow.Transitions, ReplayTransition{From: k[0], To: k[1], Count: n})
	}
	sort.Slice(a.Shadow.Transitions, func(i, j int) bool {
		x, y := a.Shadow.Transitions[i], a.Shadow.Transitions[j]
		if x.Count != y.Count {
			return x.Count > y.Count
		}
		return x.From+"\x00"+x.To < y.From+"\x00"+y.To
	})
	if len(a.Shadow.Transitions) > MaxAnalyticsListed {
		a.Shadow.Transitions = a.Shadow.Transitions[:MaxAnalyticsListed]
	}
	return a, nil
}
