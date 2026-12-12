// Package verdict is the decision runtime (data plane, ADR-002): it pulls
// immutable bundles, keeps the last good one, and answers decide requests
// from memory. Its interfaces are thin adapters over core/service, each
// switched on or off by configuration (ADR-016).
package verdict

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/evaluator"
	"github.com/bassemZohdy/policy-manager/core/registry"
	"github.com/bassemZohdy/policy-manager/core/service"
	"github.com/bassemZohdy/policy-manager/core/sign"
	"github.com/bassemZohdy/policy-manager/evaluators"
)

// Interface names, as they appear in metrics and decision records (FR-8.9).
const (
	InterfaceHTTP       = "http"
	InterfaceGRPC       = "grpc"
	InterfaceManagement = "management"
)

// Options are the ports of the runtime (ADR-015). Zero values select the
// real adapters named by the configuration.
type Options struct {
	Engines engine.Resolver // default: the built-in registry with the configured implementations
	// Evaluators answer the evaluator leaves of policies (FR-1.11).
	// Default: none, and a bundle with a leaf is refused.
	Evaluators evaluator.Resolver
	Source     BundleSource // default: HTTP pull from sync.url
	Decisions  DecisionSink // default: decisionLog.sink
	Log        io.Writer    // default: stderr
	Now        func() time.Time
}

// Runtime is one Verdict instance.
type Runtime struct {
	cfg         *config.Config
	svc         *service.Service
	engines     engine.Resolver
	source      BundleSource
	log         *slog.Logger
	metrics     *metrics
	dlog        *decisionLog
	shipper     *shipper       // nil unless decisionLog.ship.enabled
	environment string         // the environment whose bundles are accepted; empty accepts any
	acceptOlder bool           // accept a bundle that is not newer than the active one (ADR-022)
	verifier    *sign.Verifier // nil: bundle signatures are not checked
	now         func() time.Time

	loadOptions  bundle.LoadOptions
	bundleFile   string // sync.bundleFile: the bundle to start from, "" for none
	saveBundle   bool   // sync.saveBundle: keep bundleFile up to date
	syncInterval time.Duration
	syncTimeout  time.Duration
	sync         syncState
	syncDone     chan struct{}
	wake         chan struct{} // a notification asks for a poll now
	instance     string        // the name of this instance in Studio's fleet view
	reports      bool          // bundle requests describe this instance (sync.report.enabled)
	started      time.Time
	pushURL      string // the notification stream; "" when sync.push is off
	pushIdle     time.Duration
	pushClient   *http.Client
	pushState    atomic.Int32
	pushDone     chan struct{}
	cancel       context.CancelFunc

	mu        sync.Mutex
	listeners map[string]net.Listener
	httpSrvs  []*http.Server
	grpcSrv   *grpc.Server
	serveErr  chan error
}

// New builds a runtime from a validated configuration. It binds nothing.
func New(cfg *config.Config, opts Options) (*Runtime, error) {
	// A runtime always knows which evaluators it has, so that a bundle
	// with a leaf it cannot answer is refused when it arrives and not
	// found out one decision at a time.
	leafEvaluators := opts.Evaluators
	if leafEvaluators == nil {
		// Where the evaluators are is operational; an empty path is none.
		reg, err := evaluators.Load(cfg.String("evaluators.file"), nil)
		if err != nil {
			return nil, fmt.Errorf("evaluators.file: %w", err)
		}
		leafEvaluators = reg
	}
	r := &Runtime{
		cfg: cfg, svc: service.New(), metrics: newMetrics(), now: opts.Now,
		listeners: map[string]net.Listener{}, serveErr: make(chan error, 4), syncDone: make(chan struct{}),
		wake: make(chan struct{}, 1), pushDone: make(chan struct{}), instance: instanceName(cfg.String("sync.report.instanceId")),
		syncInterval: cfg.Duration("sync.interval"), syncTimeout: cfg.Duration("sync.timeout"),
		loadOptions: bundle.LoadOptions{
			MaxBytes: cfg.Int("limits.maxBundleBytes"),
			Compile:  core.Options{MaxRules: int(cfg.Int("limits.maxRulesPerPolicy")), Evaluators: leafEvaluators},
		},
	}
	if r.now == nil {
		r.now = time.Now
	}
	r.started = r.now()
	w := opts.Log
	if w == nil {
		w = os.Stderr
	}
	ho := &slog.HandlerOptions{Level: cfg.LogLevel()}
	if cfg.String("log.format") == "text" {
		r.log = slog.New(slog.NewTextHandler(w, ho))
	} else {
		r.log = slog.New(slog.NewJSONHandler(w, ho))
	}
	r.log = r.log.With("component", "verdict")

	r.engines = opts.Engines
	if r.engines == nil {
		reg, err := registry.Default()
		if err != nil {
			return nil, fmt.Errorf("the built-in engines failed the conformance gate: %w", err)
		}
		// Choosing an implementation is operational: only implementations
		// that passed the gate can be named (FR-6.12).
		if err := reg.Select("cel@1", cfg.String("engines.cel.implementation")); err != nil {
			return nil, fmt.Errorf("engines.cel.implementation: %w", err)
		}
		r.engines = reg
	}
	r.bundleFile, r.saveBundle = cfg.String("sync.bundleFile"), cfg.Bool("sync.saveBundle")
	verifier, err := sign.ParseTrustedKeys(cfg.String("sync.trustedKeys"))
	if err != nil {
		return nil, fmt.Errorf("sync.trustedKeys: %w", err)
	}
	r.verifier = verifier
	r.environment = cfg.String("sync.environment")
	r.acceptOlder = cfg.Bool("sync.acceptOlderBundles")
	r.source = opts.Source
	if r.source == nil && cfg.String("sync.url") != "" {
		src := &HTTPSource{
			URL: cfg.String("sync.url"), Environment: cfg.String("sync.environment"), APIKey: cfg.String("sync.apiKey"), MaxBytes: cfg.Int("limits.maxBundleBytes"),
			Client: &http.Client{Timeout: r.syncTimeout},
		}
		if cfg.Bool("sync.report.enabled") {
			src.Describe = r.describe
			r.reports = true
		}
		r.source = src
	}
	if cfg.Bool("sync.push.enabled") {
		if r.pushURL = cfg.String("sync.push.url"); r.pushURL == "" {
			r.pushURL = config.PushURL(cfg.String("sync.url"))
		}
		r.pushIdle = cfg.Duration("sync.push.idleTimeout")
		// No overall timeout: the stream stays open. Only the wait for
		// the response headers is bounded.
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.ResponseHeaderTimeout = r.syncTimeout
		r.pushClient = &http.Client{Transport: transport}
		r.pushState.Store(pushDisconnected)
		r.metrics.set("verdict_bundle_push_connected", "", 0)
	}
	sink := opts.Decisions
	if sink == nil {
		if cfg.String("decisionLog.sink") == "discard" {
			sink = Discard{}
		} else {
			sink = &JSONLines{W: os.Stdout}
		}
	}
	if cfg.Bool("decisionLog.ship.enabled") {
		target := cfg.String("decisionLog.ship.url")
		if target == "" {
			target = config.DecisionsURL(cfg.String("sync.url"))
		}
		r.shipper, err = newShipper(target, r.environment, cfg.String("sync.apiKey"), r.instance, &http.Client{Timeout: r.syncTimeout},
			int(cfg.Int("decisionLog.ship.batchSize")), cfg.Duration("decisionLog.ship.interval"), r.log, r.metrics)
		if err != nil {
			return nil, fmt.Errorf("decisionLog.ship.url: %w", err)
		}
		sink = sinks{sink, r.shipper}
	}
	r.dlog = newDecisionLog(sink, cfg.Bool("decisionLog.includeInput"), func() { r.metrics.inc("verdict_decision_log_dropped_total", "") })
	r.metrics.set("verdict_ready", "", 0)
	return r, nil
}

// Service is the transport-neutral decision service the interfaces adapt.
func (r *Runtime) Service() *service.Service { return r.svc }

// Addr is the address an interface is bound to, or empty when it is
// disabled. It reports the real port when the configuration asked for 0.
func (r *Runtime) Addr(iface string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.listeners[iface]; l != nil {
		return l.Addr().String()
	}
	return ""
}

func (r *Runtime) tlsConfig(prefix string) (*tls.Config, error) {
	if !r.cfg.Bool(prefix + ".tls.enabled") {
		return nil, nil
	}
	cert, err := tls.LoadX509KeyPair(r.cfg.String(prefix+".tls.certFile"), r.cfg.String(prefix+".tls.keyFile"))
	if err != nil {
		return nil, fmt.Errorf("%s.tls: %w", prefix, err)
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, nil
}

// Start binds every enabled interface and starts synchronization. A
// disabled interface is not bound: it has no port and no route (FR-8.3).
// Any interface that cannot be bound fails the start and releases the
// others.
func (r *Runtime) Start(ctx context.Context) (err error) {
	defer func() {
		if err != nil {
			r.closeListeners()
		}
	}()
	r.log.Info("effective configuration", "config", r.cfg.Masked())
	if r.verifier != nil {
		r.log.Info("only signed bundles are accepted", "trustedKeyIds", strings.Join(r.verifier.KeyIDs(), ","))
	} else {
		r.log.Warn("bundle signatures are not checked; set sync.trustedKeys to accept only signed bundles (FR-3.3)")
	}
	for _, w := range r.cfg.Warnings() {
		r.log.Warn(w)
	}
	// The local bundle, if any, is active before the first port opens.
	if err := r.loadBundleFile(); err != nil {
		return err
	}
	bind := func(name, prefix string) (net.Listener, error) {
		l, err := config.Listen(r.cfg.String(prefix+".listen"), r.cfg.String("interfaces.socketMode"))
		if err != nil {
			return nil, fmt.Errorf("%s.listen: %w", prefix, err)
		}
		r.mu.Lock()
		r.listeners[name] = l
		r.mu.Unlock()
		return l, nil
	}

	type pending struct {
		name  string
		serve func() error
	}
	var start []pending
	if r.cfg.Bool("interfaces.http.enabled") {
		tc, err := r.tlsConfig("interfaces.http")
		if err != nil {
			return err
		}
		auth, err := r.newAuthenticator("interfaces.http")
		if err != nil {
			return err
		}
		auth.applyTLS(tc)
		r.log.Info("authentication", "interface", InterfaceHTTP, "mode", auth.describe())
		l, err := bind(InterfaceHTTP, "interfaces.http")
		if err != nil {
			return err
		}
		if tc != nil {
			l = tls.NewListener(l, tc)
		}
		// A connection is never held open for nothing: a request has to
		// arrive, be answered and be followed by another within bounds.
		budget := r.cfg.Duration("interfaces.http.requestTimeout")
		srv := &http.Server{Handler: r.decideHandler(auth), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5*time.Second + budget, WriteTimeout: 10*time.Second + budget, IdleTimeout: idleTimeout, ErrorLog: slog.NewLogLogger(r.log.Handler(), slog.LevelDebug)}
		r.httpSrvs = append(r.httpSrvs, srv)
		start = append(start, pending{InterfaceHTTP, func() error { return srv.Serve(l) }})
	}
	if r.cfg.Bool("interfaces.grpc.enabled") {
		tc, err := r.tlsConfig("interfaces.grpc")
		if err != nil {
			return err
		}
		auth, err := r.newAuthenticator("interfaces.grpc")
		if err != nil {
			return err
		}
		auth.applyTLS(tc)
		r.log.Info("authentication", "interface", InterfaceGRPC, "mode", auth.describe())
		l, err := bind(InterfaceGRPC, "interfaces.grpc")
		if err != nil {
			return err
		}
		r.grpcSrv = r.newGRPCServer(tc, auth)
		start = append(start, pending{InterfaceGRPC, func() error { return r.grpcSrv.Serve(l) }})
	}
	if r.cfg.Bool("interfaces.management.enabled") {
		l, err := bind(InterfaceManagement, "interfaces.management")
		if err != nil {
			return err
		}
		srv := &http.Server{Handler: r.managementHandler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: idleTimeout}
		r.httpSrvs = append(r.httpSrvs, srv)
		start = append(start, pending{InterfaceManagement, func() error { return srv.Serve(l) }})
	}
	for _, p := range start {
		r.log.Info("interface listening", "interface", p.name, "address", r.Addr(p.name))
		go func(p pending) {
			if err := p.serve(); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, grpc.ErrServerStopped) {
				r.serveErr <- fmt.Errorf("%s interface: %w", p.name, err)
			}
		}(p)
	}
	sctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go r.syncLoop(sctx)
	if r.pushURL != "" && r.source != nil {
		go r.pushLoop(sctx)
	} else {
		close(r.pushDone)
	}
	return nil
}

func (r *Runtime) closeListeners() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for n, l := range r.listeners {
		l.Close()
		delete(r.listeners, n)
	}
}

// Errors reports an interface that stopped serving unexpectedly.
func (r *Runtime) Errors() <-chan error { return r.serveErr }

// Log is the logger of the runtime, for what the process around it has
// to say, such as a reload of the configuration.
func (r *Runtime) Log() *slog.Logger { return r.log }

// Shutdown stops synchronization, drains the interfaces and flushes the
// decision log.
func (r *Runtime) Shutdown(ctx context.Context) error {
	if r.cancel != nil {
		r.cancel()
		<-r.syncDone
		<-r.pushDone
	}
	var errs []string
	for _, s := range r.httpSrvs {
		if err := s.Shutdown(ctx); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if r.grpcSrv != nil {
		done := make(chan struct{})
		go func() { r.grpcSrv.GracefulStop(); close(done) }()
		select {
		case <-done:
		case <-ctx.Done():
			r.grpcSrv.Stop()
		}
	}
	r.closeListeners()
	r.dlog.close()
	if r.shipper != nil {
		r.shipper.close()
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// decide is the one path every decision interface takes: the service
// answers, and the result is measured and logged with the interface name.
func (r *Runtime) decide(iface, caller string, request func() (service.Request, *service.Error)) (core.Output, *service.Error) {
	start := time.Now()
	req, perr := request()
	var d service.Decision
	if perr == nil {
		d, perr = r.svc.DecideAll(req)
	}
	took := time.Since(start)
	r.metrics.observe("verdict_decision_duration_seconds", labels("interface", iface), took.Seconds())
	if perr != nil {
		r.requestError(iface, perr.Code)
		return d.Output, perr
	}
	r.record(iface, caller, req.Input, d.Output, d.Policy, d.NoVerdict, d.Shadows, took, r.now())
	return d.Output, nil
}

// decideFull is decide for an adapter that needs more than the output:
// the policy that answered, and whether the answer is a verdict at all.
func (r *Runtime) decideFull(iface, caller string, req service.Request) (service.Decision, *service.Error) {
	start := time.Now()
	d, perr := r.svc.DecideAll(req)
	took := time.Since(start)
	r.metrics.observe("verdict_decision_duration_seconds", labels("interface", iface), took.Seconds())
	if perr != nil {
		r.requestError(iface, perr.Code)
		return d, perr
	}
	r.record(iface, caller, req.Input, d.Output, d.Policy, d.NoVerdict, d.Shadows, took, r.now())
	return d, nil
}

// record counts and logs one answered request. The answer is logged as
// the decision it is; a shadow version is logged with what it said and
// what the caller received instead, and counted by whether the two agree
// (ADR-023). The answer of a policy that is only in shadow mode is a
// placeholder and is not logged: its shadow record is the decision.
func (r *Runtime) record(iface, caller string, input map[string]any, out core.Output, policy *core.Policy, noVerdict bool, shadows []service.Evaluation, took time.Duration, now time.Time) {
	r.metrics.inc("verdict_decisions_total", labels("interface", iface, "policy", out.Trace.Policy, "status", out.Status))
	if !noVerdict {
		r.dlog.log(iface, caller, input, out, policy.Redaction(), took, now)
	}
	for _, s := range shadows {
		result, answered := "no-verdict", (*core.Output)(nil)
		if !noVerdict {
			answered, result = &out, "same"
			if differs(s.Output, out) {
				result = "differs"
			}
		}
		r.metrics.inc("verdict_shadow_decisions_total", labels("policy", s.Output.Trace.Policy, "result", result))
		r.dlog.logShadow(iface, caller, input, s.Output, s.Policy.Redaction(), took, now, answered)
	}
}

// decideBatch is the path every batch takes. Each entry is counted and
// logged as the decision or the error it is, exactly as a single request
// would be, so a batch never hides what was decided.
func (r *Runtime) decideBatch(iface, caller string, parse func() ([]any, *service.Error)) ([]service.BatchResult, *service.Error) {
	start := time.Now()
	items, perr := parse()
	var results []service.BatchResult
	if perr != nil {
		r.requestError(iface, perr.Code)
		return nil, perr
	}
	results = r.svc.DecideBatch(items)
	took := time.Since(start)
	r.metrics.inc("verdict_batches_total", labels("interface", iface))
	each := took / time.Duration(len(results))
	now := r.now()
	for _, br := range results {
		r.metrics.observe("verdict_decision_duration_seconds", labels("interface", iface), each.Seconds())
		if br.Err != nil {
			r.requestError(iface, br.Err.Code)
			continue
		}
		r.record(iface, caller, br.Request.Input, br.Output, br.Policy, br.NoVerdict, br.Shadows, each, now)
	}
	return results, nil
}

func (r *Runtime) requestError(iface, code string) {
	r.metrics.inc("verdict_request_errors_total", labels("interface", iface, "code", code))
}

// withTimeout runs fn and gives up waiting after the interface's request
// timeout. Evaluation is bounded by the engine's cost limit, so an
// abandoned fn still ends.
func withTimeout[T any](ctx context.Context, d time.Duration, fn func() T) (T, bool) {
	ch := make(chan T, 1)
	go func() { ch <- fn() }()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case v := <-ch:
		return v, true
	case <-t.C:
	case <-ctx.Done():
	}
	var zero T
	return zero, false
}

// idleTimeout closes a kept-alive HTTP connection that carries no request.
const idleTimeout = 2 * time.Minute
