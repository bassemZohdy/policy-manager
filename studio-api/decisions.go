package studio

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ---- the decision store (FR-5.4, FR-2.16, ADR-026) -------------------------

// Bounds on what a runtime may send. A record that breaks one is refused
// by itself; the rest of its batch is kept.
const (
	MaxDecisionBatch       = 1000
	MaxDecisionRecordBytes = 256 * 1024
	maxDecisionField       = 200
	decisionClockSlack     = 5 * time.Minute
)

var decisionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,79}$`)

// DecisionSummary is the part of a stored decision record that can be
// listed and filtered.
type DecisionSummary struct {
	ID          string    `json:"id"`
	Time        time.Time `json:"time"`
	Environment string    `json:"environment"`
	Runtime     string    `json:"runtime,omitempty"`
	Policy      string    `json:"policy"`
	Version     int       `json:"version"`
	Status      string    `json:"status"`
	// Outcome is the outcome as text: a string outcome as it is, any other
	// value as compact JSON, and empty when the decision has none.
	Outcome string `json:"outcome,omitempty"`
	Mode    string `json:"mode,omitempty"`
	// Shadow: the record of a shadow version; the caller did not get it.
	Shadow bool `json:"shadow"`
	// Differs: a shadow record whose result is not what the caller got.
	Differs       bool   `json:"differs"`
	Interface     string `json:"interface,omitempty"`
	Caller        string `json:"caller,omitempty"`
	LatencyMicros int64  `json:"latencyMicros"`
}

// StoredDecision is a decision record in the store: the summary, and the
// record as the runtime sent it, with input, output and trace.
type StoredDecision struct {
	DecisionSummary
	ReceivedAt time.Time       `json:"receivedAt"`
	Record     json.RawMessage `json:"record"`
	// Override: the record that a person decided otherwise (FR-5.6). It
	// is read with one decision, not stored in it.
	Override *Override `json:"override,omitempty"`
}

// DecisionFilter selects stored decisions. The zero value selects all.
type DecisionFilter struct {
	Policy, Environment, Status, Outcome string
	Shadow                               *bool
	Differs                              bool
	From, To                             time.Time // From inclusive, To exclusive; zero is open
	Before                               string    // only records older than the one with this id
	Limit                                int
}

func (f DecisionFilter) matches(d *DecisionSummary) bool {
	return (f.Policy == "" || d.Policy == f.Policy) && (f.Environment == "" || d.Environment == f.Environment) &&
		(f.Status == "" || d.Status == f.Status) && (f.Outcome == "" || d.Outcome == f.Outcome) &&
		(f.Shadow == nil || d.Shadow == *f.Shadow) && (!f.Differs || d.Differs) &&
		(f.From.IsZero() || !d.Time.Before(f.From)) && (f.To.IsZero() || d.Time.Before(f.To))
}

// IngestResult says what became of a batch of records.
type IngestResult struct {
	Stored     int `json:"stored"`
	Duplicates int `json:"duplicates"` // already stored: the batch was sent before
	Rejected   int `json:"rejected"`   // malformed, too large, or outside the retention
}

// what Studio reads of a record; the rest is kept as sent.
type shippedRecord struct {
	ID        string `json:"id"`
	Time      string `json:"time"`
	Interface string `json:"interface"`
	Caller    string `json:"caller"`
	Policy    string `json:"policy"`
	Version   int    `json:"version"`
	Output    struct {
		Status  string          `json:"status"`
		Outcome json.RawMessage `json:"outcome"`
		Trace   struct {
			Mode string `json:"mode"`
		} `json:"trace"`
	} `json:"output"`
	LatencyMicros int64 `json:"latencyMicros"`
	Shadow        bool  `json:"shadow"`
	Answered      *struct {
		Differs bool `json:"differs"`
	} `json:"answered"`
}

func outcomeText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	b, _ := json.Marshal(v) // compact, keys sorted
	return string(b)
}

func bounded(s string) string {
	if len(s) > maxDecisionField {
		s = s[:maxDecisionField]
	}
	return strings.ToValidUTF8(s, "")
}

// IngestDecisions stores the records a runtime sent. The values come from
// whoever holds the bundle key, so each record is checked and bounded. A
// record that was stored before is skipped, which makes sending a batch
// again harmless.
func (s *Service) IngestDecisions(ctx context.Context, environment, runtime string, records []json.RawMessage) (IngestResult, *Error) {
	if !s.DecisionsEnabled {
		return IngestResult{}, errf(CodeDisabled, "the decision store is switched off (studio.decisions.enabled)")
	}
	if len(records) > MaxDecisionBatch {
		return IngestResult{}, errf(CodeMalformed, "a batch holds at most %d records", MaxDecisionBatch)
	}
	if !instanceID.MatchString(runtime) {
		runtime = ""
	}
	now := s.now()
	var res IngestResult
	batch := make([]StoredDecision, 0, len(records))
	seen := map[string]bool{}
	for _, raw := range records {
		var r shippedRecord
		if len(raw) > MaxDecisionRecordBytes || json.Unmarshal(raw, &r) != nil {
			res.Rejected++
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, r.Time)
		if err != nil || !decisionID.MatchString(r.ID) || !validID(r.Policy) || r.Version < 0 || r.Output.Status == "" || len(r.Output.Status) > 64 ||
			at.After(now.Add(decisionClockSlack)) || (s.DecisionRetention > 0 && at.Before(now.Add(-s.DecisionRetention))) {
			res.Rejected++
			continue
		}
		if seen[r.ID] {
			res.Duplicates++
			continue
		}
		seen[r.ID] = true
		batch = append(batch, StoredDecision{
			DecisionSummary: DecisionSummary{
				ID: r.ID, Time: at.UTC(), Environment: environment, Runtime: runtime, Policy: r.Policy, Version: r.Version,
				Status: r.Output.Status, Outcome: bounded(outcomeText(r.Output.Outcome)), Mode: bounded(r.Output.Trace.Mode),
				Shadow: r.Shadow, Differs: r.Answered != nil && r.Answered.Differs,
				Interface: bounded(r.Interface), Caller: bounded(r.Caller), LatencyMicros: max(r.LatencyMicros, 0),
			},
			ReceivedAt: now, Record: slices.Clone(raw),
		})
	}
	added, err := s.Store.AddDecisions(ctx, batch)
	if err != nil {
		return IngestResult{}, internal(err)
	}
	res.Stored, res.Duplicates = added, res.Duplicates+len(batch)-added
	return res, nil
}

// ListDecisions returns stored decisions, newest first.
func (s *Service) ListDecisions(ctx context.Context, f DecisionFilter) ([]DecisionSummary, *Error) {
	if !s.DecisionsEnabled {
		return []DecisionSummary{}, nil
	}
	out, err := s.Store.Decisions(ctx, f)
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// GetDecision returns one stored decision with its record.
func (s *Service) GetDecision(ctx context.Context, id string) (*StoredDecision, *Error) {
	if s.DecisionsEnabled && decisionID.MatchString(id) {
		d, err := s.Store.Decision(ctx, id)
		if err != nil {
			return nil, internal(err)
		}
		if d != nil {
			if d.Override, err = s.Store.Override(ctx, id); err != nil {
				return nil, internal(err)
			}
			return d, nil
		}
	}
	return nil, errf(CodeNotFound, "decision '%s' is not in the store; it may be older than the retention", id)
}

// PurgeDecisions removes the records older than the retention and returns
// how many went.
func (s *Service) PurgeDecisions(ctx context.Context) (int, error) {
	if !s.DecisionsEnabled || s.DecisionRetention <= 0 {
		return 0, nil
	}
	return s.Store.PurgeDecisions(ctx, s.now().Add(-s.DecisionRetention))
}

// purgeInterval is how often old records are removed: often enough that
// a record outlives the retention by a tenth of it at most.
func purgeInterval(retention time.Duration) time.Duration {
	return min(max(retention/10, time.Second), 10*time.Minute)
}
