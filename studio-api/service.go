package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/evaluator"
)

// Error codes of spec/error-model.yaml used by Studio.
const (
	CodeMalformed    = "MALFORMED_REQUEST"
	CodeUnauth       = "UNAUTHENTICATED"
	CodeForbidden    = "FORBIDDEN"
	CodeNotFound     = "NOT_FOUND"
	CodeConflict     = "CONFLICT"
	CodeTooLarge     = "REQUEST_TOO_LARGE"
	CodeInvalid      = "INVALID_POLICY"
	CodeTestsFailed  = "TESTS_FAILED"
	CodeDisabled     = "ENDPOINT_DISABLED"
	CodeMethod       = "METHOD_NOT_ALLOWED"
	CodeOverloaded   = "OVERLOADED"
	CodeInternal     = "INTERNAL"
	maxPolicyIDChars = 63
)

// Error is a request that could not be carried out.
type Error struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
	// cause is what went wrong inside Studio. It is logged and shown to
	// the process that called the service, and never sent to a client:
	// a database error names hosts, tables and statements.
	cause error
}

func (e *Error) Error() string {
	if e.cause != nil {
		return e.Code + ": " + e.Message + ": " + e.cause.Error()
	}
	return e.Code + ": " + e.Message
}

// Unwrap is the internal cause, when there is one.
func (e *Error) Unwrap() error { return e.cause }

func errf(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// The shapes of spec/studio-api.openapi.yaml.
type (
	Validation struct {
		Valid  bool         `json:"valid"`
		Issues []core.Issue `json:"issues"`
	}
	DraftView struct {
		ID             string          `json:"id"`
		Revision       int             `json:"revision"`
		BasedOnVersion int             `json:"basedOnVersion,omitempty"`
		Document       json.RawMessage `json:"document"`
		UpdatedAt      *time.Time      `json:"updatedAt,omitempty"`
		Validation     Validation      `json:"validation"`
	}
	PolicySummary struct {
		ID            string     `json:"id"`
		Namespace     string     `json:"namespace,omitempty"`
		Description   string     `json:"description,omitempty"`
		Owner         string     `json:"owner,omitempty"`
		ScopeKind     string     `json:"scopeKind,omitempty"`
		LatestVersion int        `json:"latestVersion,omitempty"`
		HasDraft      bool       `json:"hasDraft"`
		DraftValid    *bool      `json:"draftValid,omitempty"`
		UpdatedAt     *time.Time `json:"updatedAt,omitempty"`
		// Deployed lists the environments the policy is active in, in
		// promotion order, with the version active there.
		Deployed []DeployedIn `json:"deployed,omitempty"`
	}
	VersionSummary struct {
		ID          string    `json:"id"`
		Version     int       `json:"version"`
		PublishedAt time.Time `json:"publishedAt"`
		Bundle      string    `json:"bundle"`
		Mode        string    `json:"mode"`
		agentReview bool      // dry run: publishing lets an agent leaf enforce and needs a review
	}
	VersionView struct {
		VersionSummary
		Document json.RawMessage `json:"document"`
	}
)

// Service is the transport-neutral Studio service (ADR-016 decision 1).
type Service struct {
	Store        Store
	Engines      engine.Resolver
	Evaluators   evaluator.Resolver // nil: evaluator leaves are not answered here
	Profiles     []config.Profile
	Environments []string // in promotion order; empty means one, "default"
	Namespaces   []Namespace
	// ReviewRequired: every publish and promotion waits for the approval
	// of a second person (FR-2.15). A namespace can require it for itself.
	ReviewRequired bool
	// PeopleKnown: Studio can tell people apart (auth.mode oidc), so the
	// approval of a second person means something.
	PeopleKnown    bool
	MaxPolicyBytes int
	MaxRules       int
	// The decision store (ADR-026): whether records are taken and shown,
	// and how long one is kept.
	DecisionsEnabled  bool
	DecisionRetention time.Duration
	Now               func() time.Time
	// Announce, when set, is told the new bundle of an environment after
	// the change that built it is stored (FR-3.4).
	Announce func(environment, hash string)
	// Nudge, when set, is told that more runtimes of an environment are
	// now meant to have its bundle, which itself did not change.
	Nudge func(environment, hash string)
	// RolloutShares: the environments that take a change in steps, and
	// the percent of their runtimes that get it first (ADR-027).
	RolloutShares map[string]int
}

func (s *Service) announce(environment, hash string) {
	if s.Announce != nil {
		s.Announce(environment, hash)
	}
}

// The actions of the audit log (FR-2.13).
const (
	ActionCreate   = "policy.create"
	ActionSave     = "draft.save"
	ActionDiscard  = "draft.discard"
	ActionPublish  = "policy.publish"
	ActionRollback = "policy.rollback"
	ActionTests    = "tests.replace"
)

type actorKey struct{}

// WithActor names who is making the changes carried out with ctx. The
// transport adapter sets it from the credentials of the request.
func WithActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

func actorOf(ctx context.Context) string {
	if a, _ := ctx.Value(actorKey{}).(string); a != "" {
		return a
	}
	return "unknown"
}

// audit records a change in the transaction that makes it.
func (s *Service) audit(ctx context.Context, tx Tx, action, id string, details map[string]any) error {
	return tx.AddAudit(AuditEntry{Time: s.now(), Actor: actorOf(ctx), Action: action, PolicyID: id, Details: details})
}

// ListAudit returns the audit log, newest first: of one policy, or of
// every policy when id is empty. before continues a listing from the seq of
// its last entry.
func (s *Service) ListAudit(ctx context.Context, id string, before int64, limit int) ([]AuditEntry, *Error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var out []AuditEntry
	err := s.Store.View(ctx, func(tx Tx) (err error) {
		out, err = tx.Audit(id, before, limit)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

var policyID = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

func validID(id string) bool { return len(id) <= maxPolicyIDChars && policyID.MatchString(id) }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC().Truncate(time.Millisecond)
	}
	return time.Now().UTC().Truncate(time.Millisecond)
}

func internal(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: CodeInternal, Message: "internal error; the Studio log has the detail", cause: err}
}

// decodeDocument checks that raw is a JSON object within the size limit.
func (s *Service) decodeDocument(raw json.RawMessage) (map[string]any, *Error) {
	if s.MaxPolicyBytes > 0 && len(raw) > s.MaxPolicyBytes {
		return nil, errf(CodeTooLarge, "the policy document is larger than %d bytes", s.MaxPolicyBytes)
	}
	doc, err := core.ParseDocument("document.json", raw)
	if err != nil {
		return nil, errf(CodeMalformed, "document must be a JSON object")
	}
	return doc, nil
}

// Validate runs the schema, the semantic rules and the compilation of
// every expression, with the Core that Verdict runs (FR-2.4).
func (s *Service) Validate(ctx context.Context, raw json.RawMessage) (Validation, *Error) {
	doc, e := s.decodeDocument(raw)
	if e != nil {
		return Validation{}, e
	}
	_, v := s.compile(ctx, doc)
	return v, nil
}

func quotedOrNone(namespace string) string {
	if namespace == "" {
		return "absent"
	}
	return "'" + namespace + "'"
}

func invalid(v Validation, what string) *Error {
	n := 0
	for _, i := range v.Issues {
		if i.Severity == "error" {
			n++
		}
	}
	plural := "s"
	if n == 1 {
		plural = ""
	}
	return &Error{Code: CodeInvalid, Message: fmt.Sprintf("%s has %d error%s", what, n, plural), Details: map[string]any{"issues": v.Issues}}
}

// TestRun evaluates a document, saved or not, against a sample input
// (FR-2.5). Nothing is stored.
func (s *Service) TestRun(ctx context.Context, raw json.RawMessage, input map[string]any) (core.Output, *Error) {
	doc, e := s.decodeDocument(raw)
	if e != nil {
		return core.Output{}, e
	}
	p, v := s.compile(ctx, doc)
	if !v.Valid {
		return core.Output{}, invalid(v, "the document")
	}
	return p.Evaluate(input), nil
}

func stringField(doc map[string]any, key string) string {
	s, _ := doc[key].(string)
	return s
}

func summarize(id string, draft *Draft, latest *Version) PolicySummary {
	sum := PolicySummary{ID: id, HasDraft: draft != nil}
	var raw json.RawMessage
	var updated time.Time
	if latest != nil {
		sum.LatestVersion, raw, updated = latest.Version, latest.Document, latest.PublishedAt
	}
	if draft != nil {
		valid := draft.Valid
		sum.DraftValid, raw = &valid, draft.Document
		if draft.UpdatedAt.After(updated) {
			updated = draft.UpdatedAt
		}
	}
	var doc map[string]any
	json.Unmarshal(raw, &doc)
	sum.Description, sum.Owner, sum.Namespace = stringField(doc, "description"), stringField(doc, "owner"), stringField(doc, "namespace")
	if scope, ok := doc["scope"].(map[string]any); ok {
		sum.ScopeKind = stringField(scope, "kind")
	}
	if !updated.IsZero() {
		sum.UpdatedAt = &updated
	}
	return sum
}

func latestOf(tx Tx, id string) (*Version, error) {
	vs, err := tx.Versions(id)
	if err != nil || len(vs) == 0 {
		return nil, err
	}
	return &vs[0], nil
}

// ListPolicies returns the policies whose id, description, owner or scope
// kind contains q, sorted by id.
func (s *Service) ListPolicies(ctx context.Context, q string) ([]PolicySummary, *Error) {
	out := []PolicySummary{}
	q = strings.ToLower(strings.TrimSpace(q))
	err := s.Store.View(ctx, func(tx Tx) error {
		ids, err := tx.PolicyIDs()
		if err != nil {
			return err
		}
		for _, id := range ids {
			sum, err := s.summary(tx, id)
			if err != nil {
				return err
			}
			hay := strings.ToLower(sum.ID + "\n" + sum.Description + "\n" + sum.Owner + "\n" + sum.ScopeKind)
			if q == "" || strings.Contains(hay, q) {
				out = append(out, *sum)
			}
		}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

func (s *Service) summary(tx Tx, id string) (*PolicySummary, error) {
	draft, err := tx.Draft(id)
	if err != nil {
		return nil, err
	}
	latest, err := latestOf(tx, id)
	if err != nil {
		return nil, err
	}
	if draft == nil && latest == nil {
		return nil, errf(CodeNotFound, "policy '%s' does not exist", id)
	}
	sum := summarize(id, draft, latest)
	if sum.Deployed, err = s.deployedIn(tx, id); err != nil {
		return nil, err
	}
	return &sum, nil
}

// GetPolicy returns one policy.
func (s *Service) GetPolicy(ctx context.Context, id string) (*PolicySummary, *Error) {
	var sum *PolicySummary
	err := s.Store.View(ctx, func(tx Tx) (err error) {
		sum, err = s.summary(tx, id)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return sum, nil
}

func (s *Service) draftView(ctx context.Context, d *Draft, doc map[string]any) *DraftView {
	_, v := s.compile(ctx, doc)
	view := &DraftView{ID: d.PolicyID, Revision: d.Revision, BasedOnVersion: d.BasedOnVersion, Document: d.Document, Validation: v}
	if !d.UpdatedAt.IsZero() {
		t := d.UpdatedAt
		view.UpdatedAt = &t
	}
	return view
}

// CreatePolicy creates a policy as a draft. Only the id must be valid and
// unused; the rest may be incomplete.
func (s *Service) CreatePolicy(ctx context.Context, raw json.RawMessage) (*DraftView, *Error) {
	doc, e := s.decodeDocument(raw)
	if e != nil {
		return nil, e
	}
	id, _ := doc["id"].(string)
	if !validID(id) {
		return nil, errf(CodeMalformed, "document.id must be lower-case letters, digits and single hyphens, starting with a letter, at most %d characters", maxPolicyIDChars)
	}
	_, v := s.compile(ctx, doc)
	d := Draft{PolicyID: id, Revision: 1, Document: raw, Valid: v.Valid, UpdatedAt: s.now()}
	err := s.Store.Update(ctx, func(tx Tx) error {
		if existing, err := s.summary(tx, id); err == nil && existing != nil {
			return errf(CodeConflict, "policy '%s' already exists", id)
		} else if e := internal(err); e.Code != CodeNotFound {
			return err
		}
		if err := tx.PutDraft(d); err != nil {
			return err
		}
		return s.audit(ctx, tx, ActionCreate, id, map[string]any{"revision": d.Revision, "valid": d.Valid})
	})
	if err != nil {
		return nil, internal(err)
	}
	return s.draftView(ctx, &d, doc), nil
}

// GetDraft returns the stored draft, or a draft prepared from the latest
// version with revision 0 when there is none.
func (s *Service) GetDraft(ctx context.Context, id string) (*DraftView, *Error) {
	var d *Draft
	err := s.Store.View(ctx, func(tx Tx) (err error) {
		if d, err = tx.Draft(id); err != nil || d != nil {
			return err
		}
		latest, err := latestOf(tx, id)
		if err != nil {
			return err
		}
		if latest == nil {
			return errf(CodeNotFound, "policy '%s' does not exist", id)
		}
		doc, err := draftOf(latest.Document)
		if err != nil {
			return err
		}
		d = &Draft{PolicyID: id, BasedOnVersion: latest.Version, Document: doc}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	doc, e := s.decodeDocument(d.Document)
	if e != nil {
		return nil, internal(e)
	}
	return s.draftView(ctx, d, doc), nil
}

// SaveDraft replaces the draft. revision is the revision the caller last
// read: nil or 0 when no draft is stored yet. A stale revision is a
// conflict, so two editors cannot overwrite each other silently.
func (s *Service) SaveDraft(ctx context.Context, id string, raw json.RawMessage, revision *int) (*DraftView, *Error) {
	doc, e := s.decodeDocument(raw)
	if e != nil {
		return nil, e
	}
	if docID, _ := doc["id"].(string); docID != id {
		return nil, errf(CodeMalformed, "document.id must be '%s', the id in the path", id)
	}
	_, v := s.compile(ctx, doc)
	var d Draft
	err := s.Store.Update(ctx, func(tx Tx) error {
		cur, err := tx.Draft(id)
		if err != nil {
			return err
		}
		latest, err := latestOf(tx, id)
		if err != nil {
			return err
		}
		if cur == nil && latest == nil {
			return errf(CodeNotFound, "policy '%s' does not exist", id)
		}
		// The namespace is fixed when the policy is created: access and
		// constraints follow it.
		if fixed, _, err := policyNamespace(tx, id); err != nil {
			return err
		} else if got := stringField(doc, "namespace"); got != fixed {
			return errf(CodeMalformed, "document.namespace must stay %s: the namespace of a policy is set when it is created", quotedOrNone(fixed))
		}
		current := 0
		if cur != nil {
			current = cur.Revision
			if revision == nil {
				return errf(CodeMalformed, "revision is required: the draft is at revision %d", current)
			}
		}
		based := 0
		if revision != nil {
			based = *revision
		}
		if based != current {
			return errf(CodeConflict, "the draft is at revision %d, the request was based on revision %d", current, based)
		}
		d = Draft{PolicyID: id, Revision: current + 1, Document: raw, Valid: v.Valid, UpdatedAt: s.now()}
		if cur != nil {
			d.BasedOnVersion = cur.BasedOnVersion
		} else {
			d.BasedOnVersion = latest.Version
		}
		if err := tx.PutDraft(d); err != nil {
			return err
		}
		if err := s.outdateReviews(ctx, tx, id, 0, "the draft was changed after the request"); err != nil {
			return err
		}
		action, details := ActionSave, map[string]any{"revision": d.Revision, "valid": d.Valid}
		if from, ok := ctx.Value(rollbackKey{}).(int); ok {
			action, details["fromVersion"] = ActionRollback, from
		}
		return s.audit(ctx, tx, action, id, details)
	})
	if err != nil {
		return nil, internal(err)
	}
	return s.draftView(ctx, &d, doc), nil
}

// DeleteDraft discards the draft. Published versions are untouched.
func (s *Service) DeleteDraft(ctx context.Context, id string) *Error {
	err := s.Store.Update(ctx, func(tx Tx) error {
		cur, err := tx.Draft(id)
		if err != nil {
			return err
		}
		if cur == nil {
			return errf(CodeNotFound, "policy '%s' has no draft", id)
		}
		if err := tx.DeleteDraft(id); err != nil {
			return err
		}
		if err := s.outdateReviews(ctx, tx, id, 0, "the draft was discarded after the request"); err != nil {
			return err
		}
		return s.audit(ctx, tx, ActionDiscard, id, map[string]any{"revision": cur.Revision})
	})
	if err != nil {
		return internal(err)
	}
	return nil
}

// Publish turns the draft into the next immutable version and rebuilds
// the bundle from the latest version of every policy (FR-2.7, FR-3.1). An
// invalid draft is refused and nothing changes. The whole step is one
// transaction.
func (s *Service) Publish(ctx context.Context, id string, revision *int) (*VersionSummary, *Error) {
	var out *VersionSummary
	err := s.Store.Update(ctx, func(tx Tx) (err error) {
		out, err = s.publishTx(ctx, tx, id, revision, false, nil)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	s.announce(s.firstEnvironment(), out.Bundle)
	return out, nil
}

// publishTx is Publish inside a transaction. With dryRun it makes every
// check and writes nothing: the answer then says which version the draft
// would become. extra is added to the audit entry.
func (s *Service) publishTx(ctx context.Context, tx Tx, id string, revision *int, dryRun bool, extra map[string]any) (*VersionSummary, error) {
	draft, err := tx.Draft(id)
	if err != nil {
		return nil, err
	}
	if draft == nil {
		if latest, err := latestOf(tx, id); err != nil {
			return nil, err
		} else if latest == nil {
			return nil, errf(CodeNotFound, "policy '%s' does not exist", id)
		}
		return nil, errf(CodeNotFound, "policy '%s' has no draft to publish", id)
	}
	if revision != nil && *revision != draft.Revision {
		return nil, errf(CodeConflict, "the draft is at revision %d, the request was based on revision %d", draft.Revision, *revision)
	}
	latestAll, err := tx.LatestVersions()
	if err != nil {
		return nil, err
	}
	next := 1
	for _, v := range latestAll {
		if v.PolicyID == id {
			next = v.Version + 1
		}
	}
	// The draft is checked as a draft: a shared outcome type it names
	// must exist now. The version then carries the definition (ADR-028).
	draftDoc, e := s.decodeDocument(draft.Document)
	if e != nil {
		return nil, e
	}
	if _, has := draftDoc["agentEnforcement"]; has {
		return nil, invalid(Validation{Issues: core.Issues{{Severity: "error", Code: "AGENT_APPROVAL", Path: "/agentEnforcement",
			Message: "agentEnforcement is added by Studio when a review approves the publish; remove it from the draft"}}}, "the draft")
	}
	compiledDraft, v := s.compileTx(tx, draftDoc)
	if !v.Valid {
		return nil, invalid(v, "the draft")
	}
	raw, err := s.pinOutcomeType(tx, draft.Document)
	if err != nil {
		return nil, err
	}
	// An agent leaf enforces only after a second person approved exactly
	// this publish (FR-6.4, ADR-033). The version carries the record.
	agentReview := compiledDraft.NeedsAgentReview()
	if agentReview {
		approvedBy, _ := extra["approvedBy"].(string)
		requestedBy, _ := extra["requestedBy"].(string)
		switch {
		case dryRun:
			// What is checked is what an approval would publish.
			requestedBy, approvedBy = actorOf(ctx), "(a reviewer)"
		case approvedBy == "":
			return nil, errAgentReview
		}
		record := map[string]any{"requestedBy": requestedBy, "approvedBy": approvedBy}
		if review, ok := extra["review"].(int64); ok {
			record["review"] = review
		}
		if raw, err = setTopLevel(raw, "agentEnforcement", record); err != nil {
			return nil, err
		}
	}
	if raw, err = setTopLevel(raw, "version", next); err != nil {
		return nil, err
	}
	doc, e := s.decodeDocument(raw)
	if e != nil {
		return nil, e
	}
	compiled, v := s.compileTx(tx, doc)
	if !v.Valid {
		return nil, invalid(v, "the draft")
	}
	// Saved test cases are a gate: a draft that fails one is not
	// published (FR-2.7).
	cases, err := s.savedTests(tx, id)
	if err != nil {
		return nil, err
	}
	if rep := compiled.RunTests(cases); !rep.Passed {
		return nil, testsFailed(rep)
	}
	// The new version becomes active in the first environment; the
	// others keep what they have until a promotion (ADR-020).
	env := s.firstEnvironment()
	active, err := tx.Active(env)
	if err != nil {
		return nil, err
	}
	before := maps.Clone(active)
	active[id] = next
	bundleRaw, hash, err := s.buildBundle(tx, env, active, map[string]map[string]any{id: doc})
	if err != nil {
		return nil, err
	}
	if dryRun {
		return &VersionSummary{ID: id, Version: next, Mode: fmt.Sprint(doc["mode"]), agentReview: agentReview}, nil
	}
	stable, err := tx.CurrentBundle(env)
	if err != nil {
		return nil, err
	}
	now := s.now()
	if err := tx.AddVersion(Version{PolicyID: id, Version: next, Document: raw, PublishedAt: now, BundleHash: hash}); err != nil {
		return nil, err
	}
	if err := tx.AddDeployment(Deployment{Environment: env, PolicyID: id, Version: next, At: now}); err != nil {
		return nil, err
	}
	if err := tx.PutBundle(Bundle{Environment: env, Hash: hash, Raw: bundleRaw, CreatedAt: now}); err != nil {
		return nil, err
	}
	if err := tx.DeleteDraft(id); err != nil {
		return nil, err
	}
	// A request to publish this draft that is not the one being approved
	// has nothing left to approve.
	approving, _ := extra["review"].(int64)
	if err := s.outdateReviews(ctx, tx, id, approving, "the draft was published without this review"); err != nil {
		return nil, err
	}
	share, err := s.stage(ctx, tx, env, stable, before, hash)
	if err != nil {
		return nil, err
	}
	details := map[string]any{"version": next, "environment": env, "bundle": hash, "revision": draft.Revision, "testCases": len(cases), "mode": doc["mode"]}
	if share < 100 {
		details["rolloutShare"] = share
	}
	for k, v := range extra {
		details[k] = v
	}
	if agentReview {
		details["agentEnforcement"] = true
	}
	if err := s.audit(ctx, tx, ActionPublish, id, details); err != nil {
		return nil, err
	}
	return &VersionSummary{ID: id, Version: next, PublishedAt: now, Bundle: hash, Mode: fmt.Sprint(doc["mode"])}, nil
}

// errAgentReview: the draft has an agent leaf and mode enforce, and the
// publish was not approved by a review.
var errAgentReview = errf(CodeConflict, "this draft has an agent leaf and mode enforce: it is published only when a second person approves it")

func testsFailed(rep core.TestReport) *Error {
	plural := "s"
	if rep.Failed == 1 {
		plural = ""
	}
	return &Error{Code: CodeTestsFailed, Message: fmt.Sprintf("%d of %d saved test case%s failed: %s", rep.Failed, rep.Total, plural, strings.ReplaceAll(rep.Summary(), "\n", "; ")),
		Details: map[string]any{"report": rep}}
}

func (s *Service) savedTests(tx Tx, id string) ([]core.TestCase, error) {
	raw, err := tx.Tests(id)
	if err != nil || raw == nil {
		return nil, err
	}
	cases, err := core.ParseTestCases("tests.json", raw)
	if err != nil {
		return nil, fmt.Errorf("stored test cases of %s: %w", id, err)
	}
	return cases, nil
}

// TestsView is the saved test cases of a policy.
type TestsView struct {
	ID    string            `json:"id"`
	Tests []json.RawMessage `json:"tests"`
}

func testsView(id string, raw json.RawMessage) (*TestsView, error) {
	out := &TestsView{ID: id, Tests: []json.RawMessage{}}
	if raw == nil {
		return out, nil
	}
	var doc struct {
		Tests []json.RawMessage `json:"tests"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc.Tests != nil {
		out.Tests = doc.Tests
	}
	return out, nil
}

// GetTests returns the saved test cases of a policy (FR-2.7).
func (s *Service) GetTests(ctx context.Context, id string) (*TestsView, *Error) {
	var out *TestsView
	err := s.Store.View(ctx, func(tx Tx) error {
		if _, err := s.summary(tx, id); err != nil {
			return err
		}
		raw, err := tx.Tests(id)
		if err != nil {
			return err
		}
		out, err = testsView(id, raw)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// PutTests replaces the saved test cases of a policy. The cases are
// checked for shape only: whether they pass is the question of RunTests and
// of publish.
func (s *Service) PutTests(ctx context.Context, id string, raw json.RawMessage) (*TestsView, *Error) {
	if s.MaxPolicyBytes > 0 && len(raw) > s.MaxPolicyBytes {
		return nil, errf(CodeTooLarge, "the test cases are larger than %d bytes", s.MaxPolicyBytes)
	}
	if _, err := core.ParseTestCases("tests.json", raw); err != nil {
		return nil, errf(CodeMalformed, "%s", strings.TrimPrefix(err.Error(), "tests.json: "))
	}
	var out *TestsView
	err := s.Store.Update(ctx, func(tx Tx) error {
		if _, err := s.summary(tx, id); err != nil {
			return err
		}
		if err := tx.PutTests(id, raw); err != nil {
			return err
		}
		var err error
		if out, err = testsView(id, raw); err != nil {
			return err
		}
		return s.audit(ctx, tx, ActionTests, id, map[string]any{"testCases": len(out.Tests)})
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// RunTests runs the saved test cases against the draft, or against the
// latest version when there is no draft. Nothing is stored.
func (s *Service) RunTests(ctx context.Context, id string) (*core.TestReport, *Error) {
	d, e := s.GetDraft(ctx, id)
	if e != nil {
		return nil, e
	}
	doc, e := s.decodeDocument(d.Document)
	if e != nil {
		return nil, internal(e)
	}
	p, v := s.compile(ctx, doc)
	if !v.Valid {
		return nil, invalid(v, "the draft")
	}
	var cases []core.TestCase
	if err := s.Store.View(ctx, func(tx Tx) (err error) {
		cases, err = s.savedTests(tx, id)
		return err
	}); err != nil {
		return nil, internal(err)
	}
	rep := p.RunTests(cases)
	return &rep, nil
}

// DiffView is the differences between two states of a policy.
type DiffView struct {
	ID      string        `json:"id"`
	From    string        `json:"from"`
	To      string        `json:"to"`
	Changes []core.Change `json:"changes"`
}

// Diff compares two states of a policy (FR-2.8). from and to are version
// numbers, or "draft" for the current draft. The version field itself is
// left out of the comparison.
func (s *Service) Diff(ctx context.Context, id, from, to string) (*DiffView, *Error) {
	load := func(tx Tx, ref string) (map[string]any, error) {
		var raw json.RawMessage
		if ref == "draft" {
			d, err := tx.Draft(id)
			if err != nil {
				return nil, err
			}
			if d == nil {
				return nil, errf(CodeNotFound, "policy '%s' has no draft", id)
			}
			raw = d.Document
		} else {
			n, err := strconv.Atoi(ref)
			if err != nil || n < 1 {
				return nil, errf(CodeMalformed, "'%s' is not a version number or 'draft'", ref)
			}
			v, err := tx.Version(id, n)
			if err != nil {
				return nil, err
			}
			if v == nil {
				return nil, errf(CodeNotFound, "policy '%s' has no version %d", id, n)
			}
			raw = v.Document
		}
		doc, err := core.ParseDocument("document.json", raw)
		if err != nil {
			return nil, err
		}
		delete(doc, "version")
		return doc, nil
	}
	out := &DiffView{ID: id, From: from, To: to}
	err := s.Store.View(ctx, func(tx Tx) error {
		if _, err := s.summary(tx, id); err != nil {
			return err
		}
		a, err := load(tx, from)
		if err != nil {
			return err
		}
		b, err := load(tx, to)
		if err != nil {
			return err
		}
		out.Changes = core.Diff(a, b)
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// Rollback makes an earlier version the draft (FR-2.8). Versions are
// immutable, so going back is a new version with the old content:
// publishing this draft runs the same validation and the same saved test
// cases as any other publish. revision is the revision of the current
// draft, as for SaveDraft, so a draft in progress is never lost silently.
func (s *Service) Rollback(ctx context.Context, id string, version int, revision *int) (*DraftView, *Error) {
	var raw json.RawMessage
	err := s.Store.View(ctx, func(tx Tx) error {
		if _, err := s.summary(tx, id); err != nil {
			return err
		}
		v, err := tx.Version(id, version)
		if err != nil {
			return err
		}
		if v == nil {
			return errf(CodeNotFound, "policy '%s' has no version %d", id, version)
		}
		raw, err = draftOf(v.Document)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return s.SaveDraft(context.WithValue(ctx, rollbackKey{}, version), id, raw, revision)
}

type rollbackKey struct{}

// ListVersions returns the history of a policy, newest first.
func (s *Service) ListVersions(ctx context.Context, id string) ([]VersionSummary, *Error) {
	out := []VersionSummary{}
	err := s.Store.View(ctx, func(tx Tx) error {
		if _, err := s.summary(tx, id); err != nil {
			return err
		}
		vs, err := tx.Versions(id)
		for _, v := range vs {
			out = append(out, VersionSummary{ID: v.PolicyID, Version: v.Version, PublishedAt: v.PublishedAt, Bundle: v.BundleHash, Mode: modeOf(v.Document)})
		}
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// GetVersion returns one published version with its document.
func (s *Service) GetVersion(ctx context.Context, id string, version int) (*VersionView, *Error) {
	var out *VersionView
	err := s.Store.View(ctx, func(tx Tx) error {
		v, err := tx.Version(id, version)
		if err != nil {
			return err
		}
		if v == nil {
			return errf(CodeNotFound, "policy '%s' has no version %d", id, version)
		}
		out = &VersionView{VersionSummary{ID: id, Version: v.Version, PublishedAt: v.PublishedAt, Bundle: v.BundleHash, Mode: modeOf(v.Document)}, v.Document}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// topLevel reads a JSON object as ordered key/value pairs, so a document
// keeps the order its author gave it.
func topLevel(raw json.RawMessage) (keys []string, values []json.RawMessage, err error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, nil, errors.New("not a JSON object")
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, nil, err
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, nil, err
		}
		keys, values = append(keys, tok.(string)), append(values, v)
	}
	return keys, values, nil
}

func writeTopLevel(keys []string, values []json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		b.Write(kb)
		b.WriteByte(':')
		b.Write(values[i])
	}
	b.WriteByte('}')
	return b.Bytes()
}

// setTopLevel sets one key of a JSON object. A new key goes right after
// "id", where a reader expects the version.
func setTopLevel(raw json.RawMessage, key string, value any) (json.RawMessage, error) {
	keys, values, err := topLevel(raw)
	if err != nil {
		return nil, err
	}
	vb, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	at := 0
	for i, k := range keys {
		if k == key {
			values[i] = vb
			return writeTopLevel(keys, values), nil
		}
		if k == "id" {
			at = i + 1
		}
	}
	keys = append(keys[:at], append([]string{key}, keys[at:]...)...)
	values = append(values[:at], append([]json.RawMessage{vb}, values[at:]...)...)
	return writeTopLevel(keys, values), nil
}

// draftOf is the document of a version as a draft starts from it: without
// what a publish adds. The record that a review let an agent enforce
// belongs to the version it was given for (FR-6.4).
func draftOf(version json.RawMessage) (json.RawMessage, error) {
	raw, err := dropTopLevel(version, "version")
	if err != nil {
		return nil, err
	}
	return dropTopLevel(raw, "agentEnforcement")
}

func dropTopLevel(raw json.RawMessage, key string) (json.RawMessage, error) {
	keys, values, err := topLevel(raw)
	if err != nil {
		return nil, err
	}
	for i, k := range keys {
		if k == key {
			keys, values = append(keys[:i], keys[i+1:]...), append(values[:i], values[i+1:]...)
			break
		}
	}
	return writeTopLevel(keys, values), nil
}
