// Package studio is the control plane (ADR-002): the Registry of policies,
// drafts and immutable versions, the authoring operations, and the bundle
// endpoint Verdict pulls from. Like Verdict it is a transport-neutral
// service with thin adapters, and it validates and test-runs with the same
// Core that Verdict runs.
package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Draft is the editable state of a policy.
type Draft struct {
	PolicyID       string
	Revision       int
	BasedOnVersion int // 0 when the policy was never published
	Document       json.RawMessage
	Valid          bool
	UpdatedAt      time.Time
}

// Version is one published, immutable version of a policy.
type Version struct {
	PolicyID    string
	Version     int
	Document    json.RawMessage // carries the assigned version
	PublishedAt time.Time
	BundleHash  string
}

// Bundle is a built bundle. Each environment has its own (ADR-020).
type Bundle struct {
	Environment string
	Hash        string
	Raw         []byte
	CreatedAt   time.Time
}

// Deployment records that a version of a policy became the active one in
// an environment: by a publish, into the first environment, or by a
// promotion. Deployments are only added; the newest one of a policy in an
// environment is its active version there.
type Deployment struct {
	Environment string
	PolicyID    string
	Version     int
	At          time.Time
	// Removed: the policy stopped being active in the environment, which
	// only a rollback does (ADR-027). Version is the one that was active.
	Removed bool
}

// Rollout is the gradual rollout in progress in an environment
// (FR-3.6, ADR-027): the current bundle goes to a share of the runtimes,
// and the others keep the stable bundle from before the rollout.
type Rollout struct {
	Environment string `json:"environment"`
	Share       int    `json:"share"` // percent of the runtimes that get the current bundle, 1 to 99
	// StableBundle is the hash of the bundle the other runtimes keep, and
	// StableActive the versions that were active when it was built.
	StableBundle string         `json:"stableBundle"`
	StableActive map[string]int `json:"stableActive"`
	StartedAt    time.Time      `json:"startedAt"`
	StartedBy    string         `json:"startedBy"`
}

// Review is a request to publish a draft or to promote a version that
// waits for, or got, the decision of a second person (FR-2.15, ADR-025).
type Review struct {
	ID          int64     `json:"id"` // assigned by the store, ascending
	Kind        string    `json:"kind"`
	PolicyID    string    `json:"policy"`
	Namespace   string    `json:"namespace,omitempty"`
	Revision    int       `json:"revision,omitempty"`    // publish: the draft revision asked to be published
	Version     int       `json:"version,omitempty"`     // promote: the version; publish: the version it became, once approved
	Environment string    `json:"environment,omitempty"` // promote: where to
	Status      string    `json:"status"`
	RequestedBy string    `json:"requestedBy"`
	RequestedAt time.Time `json:"requestedAt"`
	Comment     string    `json:"comment,omitempty"` // what the requester wrote
	// Authors are the people who wrote what is to be published; none of
	// them may approve it.
	Authors []string `json:"authors,omitempty"`
	// AgentEnforcement: approving this publish lets an agent leaf enforce
	// (FR-6.4). The reviewer is told, and the version records who approved.
	AgentEnforcement bool       `json:"agentEnforcement,omitempty"`
	DecidedBy        string     `json:"decidedBy,omitempty"`
	DecidedAt        *time.Time `json:"decidedAt,omitempty"`
	Reason           string     `json:"reason,omitempty"` // what the decider wrote, or why the request lapsed
}

// AuditEntry records one change made through Studio: who, what and when
// (FR-2.13). Entries are written in the transaction of the change they
// describe, so there is no change without its entry and no entry without
// its change. They are never updated or removed.
type AuditEntry struct {
	Seq      int64          `json:"seq"` // assigned by the store, ascending
	Time     time.Time      `json:"time"`
	Actor    string         `json:"actor"`
	Action   string         `json:"action"`
	PolicyID string         `json:"policy"`
	Details  map[string]any `json:"details,omitempty"`
}

// Store is the Registry repository port (ADR-012, ADR-015). The adapters
// are PostgreSQL and memory. All access goes through a transaction, so an
// operation such as publish is applied completely or not at all.
type Store interface {
	// View runs fn in a read-only transaction.
	View(ctx context.Context, fn func(Tx) error) error
	// Update runs fn in a read-write transaction. Updates are serialized:
	// two publishes can never both take the same version number.
	Update(ctx context.Context, fn func(Tx) error) error
	// The fleet (FR-2.12, ADR-021): what runtimes last said about
	// themselves. It is not Registry content: it is overwritten with every
	// report, forgotten when old, and written outside Update so that many
	// polling runtimes never wait for, or delay, a publish.
	// ReportRuntime keeps the latest status of an instance. Once
	// MaxRuntimes are known, a new instance takes the place of the one
	// that reported longest ago.
	ReportRuntime(ctx context.Context, r RuntimeStatus) error
	Runtimes(ctx context.Context) ([]RuntimeStatus, error) // sorted by id
	ForgetRuntimes(ctx context.Context, before time.Time) error
	// The decision store (ADR-026). Like the fleet, it is not Registry
	// content and is written outside Update, so that runtimes sending
	// records never wait for, or delay, a publish.
	// AddDecisions stores the records whose id is new and returns how many
	// those were.
	AddDecisions(ctx context.Context, records []StoredDecision) (int, error)
	// Decisions returns matching records newest first, at most f.Limit.
	Decisions(ctx context.Context, f DecisionFilter) ([]DecisionSummary, error)
	// DecisionRecords is Decisions with the record of each.
	DecisionRecords(ctx context.Context, f DecisionFilter) ([]StoredDecision, error)
	Decision(ctx context.Context, id string) (*StoredDecision, error) // nil when there is none
	// PurgeDecisions removes the records of decisions made before the
	// given time and returns how many.
	PurgeDecisions(ctx context.Context, before time.Time) (int, error)
	// Overrides (FR-5.6): the record that a person decided otherwise than
	// a stored decision says. One per decision; PutOverride replaces.
	// PurgeDecisions removes the overrides of the decisions it removes.
	PutOverride(ctx context.Context, o Override) error
	DeleteOverride(ctx context.Context, decision string) (bool, error)
	Override(ctx context.Context, decision string) (*Override, error) // nil when there is none
	// Overrides returns matching overrides, of the newest decisions first.
	Overrides(ctx context.Context, f OverrideFilter) ([]Override, error)
	Close() error
}

// MaxMemoryDecisions bounds the decision records the in-memory store
// keeps; the oldest go first.
const MaxMemoryDecisions = 100000

// RuntimeStatus is what one runtime instance last reported with a bundle
// request, and when.
type RuntimeStatus struct {
	ID          string
	Environment string
	Bundle      string // the hash of its active bundle; empty when it has none
	LastError   string // its last synchronization error; empty when the last one went well
	Push        string // connected, disconnected, or empty when it does not listen for notifications
	StartedAt   time.Time
	PollSeconds int
	LastSeen    time.Time
}

// MaxRuntimes bounds the fleet records, so that whoever holds the bundle
// key cannot fill the store with invented instances. A full fleet drops
// its oldest record for a new instance: invented instances cannot keep the
// real ones out, because a real one reports again at its next poll.
const MaxRuntimes = 2000

// Tx is the set of primitive operations on the Registry. Versions and
// bundles can only be added; nothing changes or removes them.
type Tx interface {
	PolicyIDs() ([]string, error)
	Draft(id string) (*Draft, error) // nil when there is none
	PutDraft(d Draft) error
	DeleteDraft(id string) error
	Versions(id string) ([]Version, error) // newest first
	Version(id string, version int) (*Version, error)
	LatestVersions() ([]Version, error) // the latest version of every policy, sorted by id
	AddVersion(v Version) error
	PutBundle(b Bundle) error
	Tests(id string) (json.RawMessage, error) // the saved test cases of a policy; nil when there are none
	PutTests(id string, doc json.RawMessage) error
	AddAudit(e AuditEntry) error
	// Audit returns entries newest first: of one policy, or of all when
	// policyID is empty; only those with seq below before when it is
	// positive; at most limit.
	Audit(policyID string, before int64, limit int) ([]AuditEntry, error)
	// CurrentBundle is the newest bundle of an environment; nil while
	// nothing was deployed there.
	CurrentBundle(environment string) (*Bundle, error)
	// BundleHash is the hash of CurrentBundle, or empty.
	BundleHash(environment string) (string, error)
	AddDeployment(d Deployment) error
	// Active returns the active version of every policy deployed in an
	// environment. A policy whose newest deployment removed it is left out.
	Active(environment string) (map[string]int, error)
	// Deployed reports whether this version was ever active in the
	// environment.
	Deployed(environment, id string, version int) (bool, error)
	// History returns the versions of a policy that were made active in
	// the environment since it was last removed from it, newest first; the
	// first one is the active version.
	History(environment, id string) ([]int, error)
	// LastDeployment is the newest deployment of an environment, nil when
	// there is none.
	LastDeployment(environment string) (*Deployment, error)
	// Bundle is a bundle that was built for the environment, by its hash;
	// nil when there is none.
	Bundle(environment, hash string) (*Bundle, error)
	// The rollout in progress in an environment (ADR-027); nil when there
	// is none.
	Rollout(environment string) (*Rollout, error)
	PutRollout(r Rollout) error
	DeleteRollout(environment string) error
	// AnyDeployment reports whether the Registry holds any deployment.
	AnyDeployment() (bool, error)
	// Reviews (ADR-025). AddReview assigns and returns the id.
	AddReview(r Review) (int64, error)
	Review(id int64) (*Review, error) // nil when there is none
	UpdateReview(r Review) error
	// Reviews returns reviews newest first: of one policy, or of all when
	// policyID is empty; with one status, or any when status is empty; at
	// most limit.
	Reviews(policyID, status string, limit int) ([]Review, error)
	// Custom profiles (FR-7.7), by id.
	Profiles() (map[string]json.RawMessage, error)
	PutProfile(id string, doc json.RawMessage) error
	DeleteProfile(id string) error
	// Shared outcome types (FR-1.9), by name.
	OutcomeTypes() (map[string]json.RawMessage, error)
	PutOutcomeType(name string, doc json.RawMessage) error
	DeleteOutcomeType(name string) error
}

// ErrImmutable is returned when a version would be overwritten.
var ErrImmutable = errors.New("a published version cannot be changed")

// MemoryStore is the in-memory adapter of the Registry port. It keeps
// nothing across restarts and is for tests and demos.
type MemoryStore struct {
	mu   sync.RWMutex
	data memData

	fleetMu sync.Mutex
	fleet   map[string]RuntimeStatus

	decisionMu sync.RWMutex
	decisions  []StoredDecision // sorted oldest first
	decisionID map[string]bool
	overrides  map[string]Override // by decision id
}

// newer orders decisions for listing: by time, then by id.
func newer(a, b *DecisionSummary) int {
	if c := b.Time.Compare(a.Time); c != 0 {
		return c
	}
	return strings.Compare(b.ID, a.ID)
}

func (m *MemoryStore) AddDecisions(_ context.Context, records []StoredDecision) (int, error) {
	m.decisionMu.Lock()
	defer m.decisionMu.Unlock()
	if m.decisionID == nil {
		m.decisionID = map[string]bool{}
	}
	added := 0
	for _, r := range records {
		if m.decisionID[r.ID] {
			continue
		}
		m.decisionID[r.ID] = true
		m.decisions = append(m.decisions, r)
		added++
	}
	slices.SortStableFunc(m.decisions, func(a, b StoredDecision) int { return newer(&b.DecisionSummary, &a.DecisionSummary) })
	if over := len(m.decisions) - MaxMemoryDecisions; over > 0 {
		for _, r := range m.decisions[:over] {
			delete(m.decisionID, r.ID)
		}
		m.decisions = slices.Clone(m.decisions[over:])
	}
	return added, nil
}

func (m *MemoryStore) Decisions(ctx context.Context, f DecisionFilter) ([]DecisionSummary, error) {
	records, err := m.DecisionRecords(ctx, f)
	out := make([]DecisionSummary, len(records))
	for i := range records {
		out[i] = records[i].DecisionSummary
	}
	return out, err
}

func (m *MemoryStore) DecisionRecords(_ context.Context, f DecisionFilter) ([]StoredDecision, error) {
	m.decisionMu.RLock()
	defer m.decisionMu.RUnlock()
	var cursor *DecisionSummary
	if f.Before != "" {
		for i := range m.decisions {
			if m.decisions[i].ID == f.Before {
				cursor = &m.decisions[i].DecisionSummary
			}
		}
		if cursor == nil {
			return []StoredDecision{}, nil
		}
	}
	out := []StoredDecision{}
	for i := len(m.decisions) - 1; i >= 0 && len(out) < f.Limit; i-- {
		d := &m.decisions[i].DecisionSummary
		if f.matches(d) && (cursor == nil || newer(cursor, d) < 0) {
			out = append(out, m.decisions[i])
		}
	}
	return out, nil
}

func (m *MemoryStore) Decision(_ context.Context, id string) (*StoredDecision, error) {
	m.decisionMu.RLock()
	defer m.decisionMu.RUnlock()
	for i := range m.decisions {
		if m.decisions[i].ID == id {
			d := m.decisions[i]
			return &d, nil
		}
	}
	return nil, nil
}

func (m *MemoryStore) PurgeDecisions(_ context.Context, before time.Time) (int, error) {
	m.decisionMu.Lock()
	defer m.decisionMu.Unlock()
	n := 0
	for n < len(m.decisions) && m.decisions[n].Time.Before(before) {
		delete(m.decisionID, m.decisions[n].ID)
		n++
	}
	m.decisions = slices.Clone(m.decisions[n:])
	for id, o := range m.overrides {
		if o.DecisionTime.Before(before) {
			delete(m.overrides, id)
		}
	}
	return n, nil
}

func (m *MemoryStore) PutOverride(_ context.Context, o Override) error {
	m.decisionMu.Lock()
	defer m.decisionMu.Unlock()
	if m.overrides == nil {
		m.overrides = map[string]Override{}
	}
	m.overrides[o.Decision] = o
	return nil
}

func (m *MemoryStore) DeleteOverride(_ context.Context, decision string) (bool, error) {
	m.decisionMu.Lock()
	defer m.decisionMu.Unlock()
	_, had := m.overrides[decision]
	delete(m.overrides, decision)
	return had, nil
}

func (m *MemoryStore) Override(_ context.Context, decision string) (*Override, error) {
	m.decisionMu.RLock()
	defer m.decisionMu.RUnlock()
	if o, ok := m.overrides[decision]; ok {
		return &o, nil
	}
	return nil, nil
}

func (m *MemoryStore) Overrides(_ context.Context, f OverrideFilter) ([]Override, error) {
	m.decisionMu.RLock()
	defer m.decisionMu.RUnlock()
	out := []Override{}
	for _, o := range m.overrides {
		if f.matches(&o) {
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(a, b Override) int {
		if c := b.DecisionTime.Compare(a.DecisionTime); c != 0 {
			return c
		}
		return strings.Compare(b.Decision, a.Decision)
	})
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (m *MemoryStore) ReportRuntime(_ context.Context, r RuntimeStatus) error {
	m.fleetMu.Lock()
	defer m.fleetMu.Unlock()
	if m.fleet == nil {
		m.fleet = map[string]RuntimeStatus{}
	}
	if _, known := m.fleet[r.ID]; !known && len(m.fleet) >= MaxRuntimes {
		oldest := ""
		for id, x := range m.fleet {
			if oldest == "" || x.LastSeen.Before(m.fleet[oldest].LastSeen) || (x.LastSeen.Equal(m.fleet[oldest].LastSeen) && id < oldest) {
				oldest = id
			}
		}
		delete(m.fleet, oldest)
	}
	m.fleet[r.ID] = r
	return nil
}

func (m *MemoryStore) Runtimes(context.Context) ([]RuntimeStatus, error) {
	m.fleetMu.Lock()
	defer m.fleetMu.Unlock()
	out := make([]RuntimeStatus, 0, len(m.fleet))
	for _, r := range m.fleet {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *MemoryStore) ForgetRuntimes(_ context.Context, before time.Time) error {
	m.fleetMu.Lock()
	defer m.fleetMu.Unlock()
	for id, r := range m.fleet {
		if r.LastSeen.Before(before) {
			delete(m.fleet, id)
		}
	}
	return nil
}

type memData struct {
	drafts   map[string]Draft
	versions map[string][]Version // ascending
	bundles  map[string]*Bundle   // by environment
	built    map[string]*Bundle   // every bundle, by environment and hash
	rollouts map[string]Rollout   // by environment
	deployed []Deployment         // ascending
	profiles map[string]json.RawMessage
	types    map[string]json.RawMessage // shared outcome types
	tests    map[string]json.RawMessage
	audit    []AuditEntry // ascending
	reviews  []Review     // ascending; the id is the position plus one
}

// NewMemoryStore returns an empty in-memory Registry.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{data: memData{drafts: map[string]Draft{}, versions: map[string][]Version{}, tests: map[string]json.RawMessage{}, bundles: map[string]*Bundle{}, built: map[string]*Bundle{}, rollouts: map[string]Rollout{}, profiles: map[string]json.RawMessage{}, types: map[string]json.RawMessage{}}}
}

func (d memData) clone() memData {
	c := memData{drafts: make(map[string]Draft, len(d.drafts)), versions: make(map[string][]Version, len(d.versions)), tests: make(map[string]json.RawMessage, len(d.tests)),
		bundles: make(map[string]*Bundle, len(d.bundles)), profiles: make(map[string]json.RawMessage, len(d.profiles))}
	for k, v := range d.bundles {
		c.bundles[k] = v
	}
	c.built, c.rollouts = make(map[string]*Bundle, len(d.built)), make(map[string]Rollout, len(d.rollouts))
	for k, v := range d.built {
		c.built[k] = v
	}
	for k, v := range d.rollouts {
		c.rollouts[k] = v
	}
	for k, v := range d.profiles {
		c.profiles[k] = v
	}
	c.types = maps.Clone(d.types)
	c.deployed = append([]Deployment(nil), d.deployed...)
	c.reviews = append([]Review(nil), d.reviews...)
	for k, v := range d.tests {
		c.tests[k] = v
	}
	c.audit = append([]AuditEntry(nil), d.audit...)
	for k, v := range d.drafts {
		c.drafts[k] = v
	}
	for k, v := range d.versions {
		c.versions[k] = append([]Version(nil), v...)
	}
	return c
}

func (m *MemoryStore) View(_ context.Context, fn func(Tx) error) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return fn(&memTx{d: &m.data, readOnly: true})
}

func (m *MemoryStore) Update(_ context.Context, fn func(Tx) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	work := m.data.clone()
	if err := fn(&memTx{d: &work}); err != nil {
		return err // work is dropped: nothing was applied
	}
	m.data = work
	return nil
}

func (m *MemoryStore) Close() error { return nil }

type memTx struct {
	d        *memData
	readOnly bool
}

var errReadOnly = errors.New("write in a read-only transaction")

func (t *memTx) PolicyIDs() ([]string, error) {
	seen := map[string]bool{}
	for id := range t.d.drafts {
		seen[id] = true
	}
	for id, v := range t.d.versions {
		if len(v) > 0 {
			seen[id] = true
		}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

func (t *memTx) Draft(id string) (*Draft, error) {
	if d, ok := t.d.drafts[id]; ok {
		return &d, nil
	}
	return nil, nil
}

func (t *memTx) PutDraft(d Draft) error {
	if t.readOnly {
		return errReadOnly
	}
	t.d.drafts[d.PolicyID] = d
	return nil
}

func (t *memTx) DeleteDraft(id string) error {
	if t.readOnly {
		return errReadOnly
	}
	delete(t.d.drafts, id)
	return nil
}

func (t *memTx) Versions(id string) ([]Version, error) {
	v := t.d.versions[id]
	out := make([]Version, len(v))
	for i := range v {
		out[len(v)-1-i] = v[i]
	}
	return out, nil
}

func (t *memTx) Version(id string, version int) (*Version, error) {
	for _, v := range t.d.versions[id] {
		if v.Version == version {
			return &v, nil
		}
	}
	return nil, nil
}

func (t *memTx) LatestVersions() ([]Version, error) {
	var out []Version
	for _, v := range t.d.versions {
		if len(v) > 0 {
			out = append(out, v[len(v)-1])
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PolicyID < out[j].PolicyID })
	return out, nil
}

func (t *memTx) AddVersion(v Version) error {
	if t.readOnly {
		return errReadOnly
	}
	for _, e := range t.d.versions[v.PolicyID] {
		if e.Version >= v.Version {
			return ErrImmutable
		}
	}
	t.d.versions[v.PolicyID] = append(t.d.versions[v.PolicyID], v)
	return nil
}

func (t *memTx) PutBundle(b Bundle) error {
	if t.readOnly {
		return errReadOnly
	}
	t.d.bundles[b.Environment] = &b
	t.d.built[b.Environment+"\x00"+b.Hash] = &b
	return nil
}

func (t *memTx) Bundle(environment, hash string) (*Bundle, error) {
	return t.d.built[environment+"\x00"+hash], nil
}

func (t *memTx) Rollout(environment string) (*Rollout, error) {
	if r, ok := t.d.rollouts[environment]; ok {
		return &r, nil
	}
	return nil, nil
}

func (t *memTx) PutRollout(r Rollout) error {
	if t.readOnly {
		return errReadOnly
	}
	t.d.rollouts[r.Environment] = r
	return nil
}

func (t *memTx) DeleteRollout(environment string) error {
	if t.readOnly {
		return errReadOnly
	}
	delete(t.d.rollouts, environment)
	return nil
}

func (t *memTx) LastDeployment(environment string) (*Deployment, error) {
	for i := len(t.d.deployed) - 1; i >= 0; i-- {
		if d := t.d.deployed[i]; d.Environment == environment {
			return &d, nil
		}
	}
	return nil, nil
}

func (t *memTx) Tests(id string) (json.RawMessage, error) { return t.d.tests[id], nil }

func (t *memTx) PutTests(id string, doc json.RawMessage) error {
	if t.readOnly {
		return errReadOnly
	}
	t.d.tests[id] = doc
	return nil
}

func (t *memTx) AddAudit(e AuditEntry) error {
	if t.readOnly {
		return errReadOnly
	}
	e.Seq = int64(len(t.d.audit)) + 1
	t.d.audit = append(t.d.audit, e)
	return nil
}

func (t *memTx) Audit(policyID string, before int64, limit int) ([]AuditEntry, error) {
	out := []AuditEntry{}
	for i := len(t.d.audit) - 1; i >= 0 && len(out) < limit; i-- {
		e := t.d.audit[i]
		if (policyID == "" || e.PolicyID == policyID) && (before <= 0 || e.Seq < before) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (t *memTx) CurrentBundle(environment string) (*Bundle, error) {
	return t.d.bundles[environment], nil
}

func (t *memTx) BundleHash(environment string) (string, error) {
	if b := t.d.bundles[environment]; b != nil {
		return b.Hash, nil
	}
	return "", nil
}

func (t *memTx) AddDeployment(d Deployment) error {
	if t.readOnly {
		return errReadOnly
	}
	t.d.deployed = append(t.d.deployed, d)
	return nil
}

func (t *memTx) Active(environment string) (map[string]int, error) {
	out := map[string]int{}
	for _, d := range t.d.deployed {
		if d.Environment != environment {
			continue
		}
		if d.Removed {
			delete(out, d.PolicyID)
		} else {
			out[d.PolicyID] = d.Version
		}
	}
	return out, nil
}

func (t *memTx) Deployed(environment, id string, version int) (bool, error) {
	for _, d := range t.d.deployed {
		if d.Environment == environment && d.PolicyID == id && d.Version == version && !d.Removed {
			return true, nil
		}
	}
	return false, nil
}

func (t *memTx) History(environment, id string) ([]int, error) {
	var out []int
	for i := len(t.d.deployed) - 1; i >= 0; i-- {
		if d := t.d.deployed[i]; d.Environment == environment && d.PolicyID == id {
			if d.Removed {
				break
			}
			out = append(out, d.Version)
		}
	}
	return out, nil
}

func (t *memTx) AddReview(r Review) (int64, error) {
	if t.readOnly {
		return 0, errReadOnly
	}
	r.ID = int64(len(t.d.reviews)) + 1
	t.d.reviews = append(t.d.reviews, r)
	return r.ID, nil
}

func (t *memTx) Review(id int64) (*Review, error) {
	if id < 1 || id > int64(len(t.d.reviews)) {
		return nil, nil
	}
	r := t.d.reviews[id-1]
	return &r, nil
}

func (t *memTx) UpdateReview(r Review) error {
	if t.readOnly {
		return errReadOnly
	}
	if r.ID < 1 || r.ID > int64(len(t.d.reviews)) {
		return fmt.Errorf("review %d does not exist", r.ID)
	}
	t.d.reviews[r.ID-1] = r
	return nil
}

func (t *memTx) Reviews(policyID, status string, limit int) ([]Review, error) {
	out := []Review{}
	for i := len(t.d.reviews) - 1; i >= 0 && len(out) < limit; i-- {
		if r := t.d.reviews[i]; (policyID == "" || r.PolicyID == policyID) && (status == "" || r.Status == status) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (t *memTx) AnyDeployment() (bool, error) { return len(t.d.deployed) > 0, nil }

func (t *memTx) Profiles() (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(t.d.profiles))
	for k, v := range t.d.profiles {
		out[k] = v
	}
	return out, nil
}

func (t *memTx) PutProfile(id string, doc json.RawMessage) error {
	if t.readOnly {
		return errReadOnly
	}
	t.d.profiles[id] = doc
	return nil
}

func (t *memTx) DeleteProfile(id string) error {
	if t.readOnly {
		return errReadOnly
	}
	delete(t.d.profiles, id)
	return nil
}

func (t *memTx) OutcomeTypes() (map[string]json.RawMessage, error) { return maps.Clone(t.d.types), nil }

func (t *memTx) PutOutcomeType(name string, doc json.RawMessage) error {
	if t.readOnly {
		return errReadOnly
	}
	t.d.types[name] = doc
	return nil
}

func (t *memTx) DeleteOutcomeType(name string) error {
	if t.readOnly {
		return errReadOnly
	}
	delete(t.d.types, name)
	return nil
}
