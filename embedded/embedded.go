// Package embedded is Policy Manager as a library (FR-4.11): a Go program
// loads a bundle and asks for decisions with function calls, without a
// Verdict process and without a listener.
//
// It is the decision service every interface of Verdict is built on
// (ADR-016), with the checks Verdict makes before a bundle may decide.
// The same bundle and the same input give the same output as Verdict
// gives, including the trace.
//
//	pm, err := embedded.New(embedded.Options{TrustedKeys: keys, Environment: "prod"})
//	if err != nil { ... }
//	if err := pm.LoadFile("/var/lib/app/bundle.tar.gz"); err != nil { ... }
//	d, err := pm.Decide(embedded.Request{Policy: "refund-approval", Input: input})
//	if err != nil { ... }      // could not be answered: never treat as yes
//	if d.Allowed() { ... }
//
// What the embedding program does itself, and Verdict would do for it:
// getting a new bundle and calling Load, writing the decision log (the
// Decisions hook hands over each record), metrics, and authentication of
// whoever causes a decision. docs/embedding.md describes each.
//
// A Manager is safe for concurrent use. Load replaces the bundle in one
// step; a decision is made entirely by one bundle.
package embedded

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/evaluator"
	"github.com/bassemZohdy/policy-manager/core/registry"
	"github.com/bassemZohdy/policy-manager/core/service"
	"github.com/bassemZohdy/policy-manager/core/sign"
)

// Options configure a Manager. The zero value works: it checks no
// signature, takes a bundle of any environment and has no evaluators.
type Options struct {
	// TrustedKeys are the public keys a bundle signature must verify
	// against, in the form of Verdict's sync.trustedKeys. Empty: signatures
	// are not checked, which is for development only (ADR-018).
	TrustedKeys string
	// Environment, when set, is the only environment whose bundles are
	// taken (ADR-020).
	Environment string
	// AcceptOlderBundles turns off the refusal of a signed bundle that is
	// not newer than the active one (ADR-022).
	AcceptOlderBundles bool
	// MaxBundleBytes bounds the unpacked bundle. 0 means 64 MiB.
	MaxBundleBytes int64
	// MaxRulesPerPolicy bounds the rules of one policy. 0 means the
	// default of Core.
	MaxRulesPerPolicy int
	// Evaluators answer evaluator leaves (ADR-030). They can be in-process
	// implementations of evaluator.Evaluator or come from an evaluators
	// file (package evaluators). A bundle that names one that is not here
	// is refused when it is loaded.
	Evaluators *evaluator.Registry
	// Engines are the condition engines. Nil means the ones built in.
	Engines engine.Resolver
	// Decisions, when set, is called with the record of every evaluation,
	// after the decision is made and on the goroutine that asked for it.
	// It is the decision log of an embedding program: what it does with a
	// record, and how fast, is up to it.
	Decisions func(Record)
}

// Request is one question: a policy, optionally one of its versions, and
// the input.
type Request = service.Request

// Error is a request that could not be answered. It is never a decision
// and must never be read as a yes. Code is one of the codes of the
// decision scope of the error model: MALFORMED_REQUEST, POLICY_NOT_FOUND,
// VERSION_NOT_FOUND, NO_BUNDLE, INTERNAL.
type Error = service.Error

// Decision is the answer to a request.
type Decision struct {
	// Output is the output contract (spec/output.schema.json): status,
	// outcome, reason, obligations and the trace.
	core.Output
	binding, advice, advisory bool
}

// Allowed reads the decision as yes or no, by the rule of Verdict's
// adapters (ADR-034): yes when the policy fired with the open decision of
// its outcome type or with the value true. No answer, a failure, an
// escalation and a policy that has only a shadow version are a no. An
// advisory policy does not bind, so it is always a yes; Advice says what
// it would have answered.
func (d Decision) Allowed() bool { return d.binding }

// Advisory reports whether an advisory policy answered. said is then what
// the policy said, which Allowed does not follow.
func (d Decision) Advisory() (said, advisory bool) { return d.advice, d.advisory }

// Record is one evaluation for a decision log, with what the policy
// redacts already removed (log.redact).
type Record struct {
	Time    time.Time
	Policy  string
	Version int
	Bundle  string
	Input   map[string]any
	Output  core.Output
	Took    time.Duration
	// Shadow: the record of a shadow version (ADR-023). The caller did not
	// receive this output.
	Shadow bool
}

// BundleInfo describes the active bundle.
type BundleInfo struct {
	Hash        string
	Environment string
	Sequence    int64
	Policies    int // policy versions
}

// Manager holds a bundle and answers requests from it.
type Manager struct {
	svc      *service.Service
	engines  engine.Resolver
	verifier *sign.Verifier
	opts     Options
	load     bundle.LoadOptions
}

// New returns a Manager without a bundle. Until Load succeeds every
// request is answered with the error NO_BUNDLE.
func New(opts Options) (*Manager, error) {
	m := &Manager{svc: service.New(), engines: opts.Engines, opts: opts}
	if m.engines == nil {
		reg, err := registry.Default()
		if err != nil {
			return nil, fmt.Errorf("embedded: %w", err)
		}
		m.engines = reg
	}
	if opts.TrustedKeys != "" {
		v, err := sign.ParseTrustedKeys(opts.TrustedKeys)
		if err != nil {
			return nil, fmt.Errorf("embedded: TrustedKeys: %w", err)
		}
		m.verifier = v
	}
	// A registry is always given to Core, so that a bundle with a leaf
	// nothing here can answer is refused when it is loaded.
	evaluators := opts.Evaluators
	if evaluators == nil {
		evaluators = evaluator.NewRegistry()
	}
	m.load = bundle.LoadOptions{MaxBytes: opts.MaxBundleBytes, Compile: core.Options{MaxRules: opts.MaxRulesPerPolicy, Evaluators: evaluators}}
	return m, nil
}

// Load checks a bundle completely and, only if everything is right, makes
// it the active bundle in one step. signature is the content of the
// bundle's signature file, or "" for an unsigned bundle, which is refused
// when TrustedKeys is set. When Load fails the active bundle stays.
func (m *Manager) Load(raw []byte, signature string) error {
	// The signature is checked before the archive is opened, so bytes
	// nobody vouched for are never parsed.
	if m.verifier != nil {
		if err := m.verifier.Verify(raw, signature); err != nil {
			return err
		}
	}
	loaded, err := bundle.Load(raw, m.engines, m.load)
	if err != nil {
		return err
	}
	if m.opts.Environment != "" && loaded.Environment != m.opts.Environment {
		return fmt.Errorf("the bundle was built for environment %q, this program takes bundles of %q", loaded.Environment, m.opts.Environment)
	}
	// A bundle that is not newer than the active one is a replay: its
	// signature is still good. Only a signed sequence means anything.
	if cur := m.svc.Bundle(); m.verifier != nil && !m.opts.AcceptOlderBundles && cur != nil && cur.Sequence > 0 &&
		cur.Environment == loaded.Environment && cur.Hash != loaded.Hash && loaded.Sequence <= cur.Sequence {
		return fmt.Errorf("the bundle has sequence %d and the active bundle has sequence %d: it is not newer (AcceptOlderBundles accepts it)", loaded.Sequence, cur.Sequence)
	}
	m.svc.Swap(loaded)
	return nil
}

// LoadFile loads a bundle file. Its signature is read from the file next
// to it with the suffix ".sig", when there is one.
func (m *Manager) LoadFile(path string) error {
	max := m.load.MaxBytes
	if max <= 0 {
		max = 64 << 20
	}
	// The packed file cannot usefully be larger than the unpacked limit.
	if info, err := os.Stat(path); err != nil {
		return err
	} else if info.Size() > max {
		return fmt.Errorf("%s is larger than the bundle limit of %d bytes", path, max)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	signature := ""
	sig, err := os.ReadFile(path + sign.FileSuffix)
	switch {
	case err == nil:
		signature = string(sig)
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	return m.Load(raw, signature)
}

// Bundle describes the active bundle. ok is false when there is none.
func (m *Manager) Bundle() (info BundleInfo, ok bool) {
	b := m.svc.Bundle()
	if b == nil {
		return BundleInfo{}, false
	}
	return BundleInfo{Hash: b.Hash, Environment: b.Environment, Sequence: b.Sequence, Policies: b.Count()}, true
}

// Decide answers one request. A decision of any status is a success. An
// error, always an *Error, means the request could not be answered.
func (m *Manager) Decide(req Request) (Decision, error) {
	start := time.Now()
	d, perr := m.svc.DecideAll(req)
	if perr != nil {
		return Decision{}, perr
	}
	out := Decision{Output: d.Output}
	out.binding, out.advice, out.advisory = service.Verdict(d)
	if m.opts.Decisions != nil {
		took, now := time.Since(start), time.Now()
		record := func(o core.Output, p *core.Policy, shadow bool) {
			input, o := p.Redaction().Apply(req.Input, o)
			m.opts.Decisions(Record{Time: now, Policy: o.Trace.Policy, Version: o.Trace.Version, Bundle: o.Trace.Bundle, Input: input, Output: o, Took: took, Shadow: shadow})
		}
		// The answer of a policy that is only in shadow mode is a
		// placeholder: its shadow record is the decision.
		if !d.NoVerdict {
			record(d.Output, d.Policy, false)
		}
		for _, s := range d.Shadows {
			record(s.Output, s.Policy, true)
		}
	}
	return out, nil
}

// DecideJSON answers a request in the JSON form of the HTTP interface
// (spec/decide-request.schema.json), for a program that passes requests
// on without building them.
func (m *Manager) DecideJSON(body []byte) (Decision, error) {
	req, perr := service.ParseRequest(body)
	if perr != nil {
		return Decision{}, perr
	}
	return m.Decide(req)
}

// Unload drops the active bundle. Every request is then answered with the
// error NO_BUNDLE until Load succeeds.
func (m *Manager) Unload() { m.svc.Swap(nil) }
