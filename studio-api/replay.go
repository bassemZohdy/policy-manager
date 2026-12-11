package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/bassemZohdy/policy-manager/core"
)

// ---- what-if: replay stored inputs (FR-5.5) --------------------------------

// Bounds of one replay.
const (
	DefaultReplayLimit = 1000
	MaxReplayLimit     = 5000
	MaxReplayChanges   = 200 // changed decisions listed in the answer
)

// ReplayRequest names what to evaluate and against which stored
// decisions. Exactly one of Version, Draft and Document is set.
type ReplayRequest struct {
	Version     int             // a published version
	Draft       bool            // the draft as saved
	Document    json.RawMessage // a document that is not saved
	Environment string          // only decisions made there; empty is all
	From, To    time.Time       // only decisions in this time; zero is open
	Limit       int             // the newest decisions, at most this many
}

// ReplayTarget says what was evaluated.
type ReplayTarget struct {
	Kind     string `json:"kind"` // version, draft or document
	Version  int    `json:"version,omitempty"`
	Revision int    `json:"revision,omitempty"`
}

// ReplayAnswer is a status and an outcome, recorded or replayed.
type ReplayAnswer struct {
	Version int    `json:"version,omitempty"` // of a recorded answer
	Status  string `json:"status"`
	Outcome any    `json:"outcome,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// ReplayChange is one stored decision that the target would answer
// differently.
type ReplayChange struct {
	Decision    string         `json:"decision"`
	Time        time.Time      `json:"time"`
	Environment string         `json:"environment"`
	Input       map[string]any `json:"input"`
	Recorded    ReplayAnswer   `json:"recorded"`
	Replayed    ReplayAnswer   `json:"replayed"`
}

// ReplayTransition counts the changes from one answer to another, as
// text: the outcome, or the status when there is none.
type ReplayTransition struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Count int    `json:"count"`
}

// ReplayReport is the result of a replay. Nothing was stored or changed.
type ReplayReport struct {
	Target ReplayTarget `json:"target"`
	// Replayed = Changed + Unchanged. The skipped decisions could not be
	// replayed: they have no input, or a redacted one.
	Replayed        int `json:"replayed"`
	Changed         int `json:"changed"`
	Unchanged       int `json:"unchanged"`
	SkippedNoInput  int `json:"skippedNoInput"`
	SkippedRedacted int `json:"skippedRedacted"`
	// Truncated: more stored decisions matched than the limit; the newest
	// were replayed.
	Truncated   bool               `json:"truncated"`
	Oldest      *time.Time         `json:"oldest,omitempty"` // the time span of what was replayed
	Newest      *time.Time         `json:"newest,omitempty"`
	Transitions []ReplayTransition `json:"transitions"`
	// Changes lists the changed decisions, newest first, at most
	// MaxReplayChanges.
	Changes []ReplayChange `json:"changes"`
}

type replayRecord struct {
	Input  map[string]any `json:"input"`
	Output struct {
		Status  string          `json:"status"`
		Outcome json.RawMessage `json:"outcome"`
		Reason  string          `json:"reason"`
	} `json:"output"`
}

// hasRedaction reports whether a logged value holds the marker a policy's
// log.redact leaves in place of a value.
func hasRedaction(v any) bool {
	switch x := v.(type) {
	case string:
		return x == core.Redacted
	case map[string]any:
		for _, e := range x {
			if hasRedaction(e) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if hasRedaction(e) {
				return true
			}
		}
	}
	return false
}

func answerText(status string, outcome json.RawMessage) string {
	if t := outcomeText(outcome); t != "" {
		return t
	}
	return status
}

// Replay evaluates a version, the draft or an unsaved document of a
// policy against the inputs of its stored decisions, and reports the
// decisions it would answer differently from what callers received
// (FR-5.5). The records of shadow versions are left out: the comparison is
// with the answers that were given. It stores nothing.
func (s *Service) Replay(ctx context.Context, id string, req ReplayRequest) (*ReplayReport, *Error) {
	if !s.DecisionsEnabled {
		return nil, errf(CodeDisabled, "the decision store is switched off (studio.decisions.enabled), so there are no stored inputs to replay")
	}
	report := &ReplayReport{Transitions: []ReplayTransition{}, Changes: []ReplayChange{}}
	var raw json.RawMessage
	what := "the document"
	err := s.Store.View(ctx, func(tx Tx) error {
		switch {
		case req.Document != nil:
			if _, found, err := policyNamespace(tx, id); err != nil {
				return err
			} else if !found {
				return errf(CodeNotFound, "policy '%s' does not exist", id)
			}
			raw, report.Target = req.Document, ReplayTarget{Kind: "document"}
		case req.Draft:
			d, err := tx.Draft(id)
			if err != nil {
				return err
			}
			if d == nil {
				return errf(CodeNotFound, "policy '%s' has no draft", id)
			}
			raw, report.Target, what = d.Document, ReplayTarget{Kind: "draft", Revision: d.Revision}, "the draft"
		default:
			v, err := tx.Version(id, req.Version)
			if err != nil {
				return err
			}
			if v == nil {
				return errf(CodeNotFound, "policy '%s' has no version %d", id, req.Version)
			}
			raw, report.Target = v.Document, ReplayTarget{Kind: "version", Version: v.Version}
		}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	doc, e := s.decodeDocument(raw)
	if e != nil {
		return nil, e
	}
	if stringField(doc, "id") != id {
		return nil, errf(CodeMalformed, "the document is policy '%s', not '%s'", stringField(doc, "id"), id)
	}
	p, v := s.compile(ctx, doc)
	if !v.Valid {
		return nil, invalid(v, what)
	}

	limit := req.Limit
	if limit <= 0 {
		limit = DefaultReplayLimit
	}
	answers := false
	records, err := s.Store.DecisionRecords(ctx, DecisionFilter{Policy: id, Environment: req.Environment, Shadow: &answers, From: req.From, To: req.To, Limit: limit + 1})
	if err != nil {
		return nil, internal(err)
	}
	if len(records) > limit {
		records, report.Truncated = records[:limit], true
	}
	transitions := map[[2]string]int{}
	for i := range records {
		d := &records[i]
		var rec replayRecord
		if json.Unmarshal(d.Record, &rec) != nil || rec.Input == nil {
			report.SkippedNoInput++
			continue
		}
		var recorded any
		if len(rec.Output.Outcome) > 0 {
			json.Unmarshal(rec.Output.Outcome, &recorded)
		}
		if hasRedaction(rec.Input) || hasRedaction(recorded) {
			report.SkippedRedacted++
			continue
		}
		at := d.Time
		if report.Newest == nil {
			report.Newest = &at
		}
		report.Oldest = &at
		report.Replayed++
		out := p.Evaluate(rec.Input)
		replayed, _ := json.Marshal(out.Outcome)
		if out.Outcome == nil {
			replayed = nil
		}
		was := rec.Output.Outcome
		if string(was) == "null" {
			was = nil
		}
		if out.Status == rec.Output.Status && jsonEqual(was, replayed) {
			report.Unchanged++
			continue
		}
		report.Changed++
		transitions[[2]string{answerText(rec.Output.Status, was), answerText(out.Status, replayed)}]++
		if len(report.Changes) < MaxReplayChanges {
			report.Changes = append(report.Changes, ReplayChange{
				Decision: d.ID, Time: d.Time, Environment: d.Environment, Input: rec.Input,
				Recorded: ReplayAnswer{Version: d.Version, Status: rec.Output.Status, Outcome: recorded, Reason: rec.Output.Reason},
				Replayed: ReplayAnswer{Status: out.Status, Outcome: core.PlainJSON(out.Outcome), Reason: out.Reason},
			})
		}
	}
	for k, n := range transitions {
		report.Transitions = append(report.Transitions, ReplayTransition{From: k[0], To: k[1], Count: n})
	}
	sort.Slice(report.Transitions, func(i, j int) bool {
		a, b := report.Transitions[i], report.Transitions[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.From != b.From {
			return a.From < b.From
		}
		return a.To < b.To
	})
	return report, nil
}

// jsonEqual compares two JSON values, however they are written. Empty
// means absent.
func jsonEqual(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	p, _ := json.Marshal(x)
	q, _ := json.Marshal(y)
	return bytes.Equal(p, q)
}
