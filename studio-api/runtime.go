package studio

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/authn"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/evaluator"
	"github.com/bassemZohdy/policy-manager/core/registry"
	"github.com/bassemZohdy/policy-manager/core/sign"
	"github.com/bassemZohdy/policy-manager/evaluators"
)

// Options are the ports of Studio (ADR-015). Zero values select the real
// adapters named by the configuration.
type Options struct {
	Store   Store           // default: registry.store
	Engines engine.Resolver // default: the built-in registry
	// Evaluators answer evaluator leaves when a policy is tried in Studio
	// (FR-1.11). Default: none; a leaf is then INDETERMINATE in a test run,
	// and policies are checked for form only.
	Evaluators evaluator.Resolver
	UIFiles    fs.FS     // default: interfaces.ui.dir, else none
	Log        io.Writer // default: stderr
	Now        func() time.Time
}

// Runtime is one Studio instance.
type Runtime struct {
	authNote   string
	signingKey string // the public key bundles are signed with, or empty
	cfg        *config.Config
	svc        *Service
	log        *slog.Logger
	handler    http.Handler
	srv        *http.Server
	push       *Notifier
	listener   net.Listener
	serveErr   chan error
	ownStore   bool
	stopPurge  chan struct{} // closed at shutdown; nil without a decision store
	purgeDone  chan struct{}
}

// purgeDecisions removes decision records older than the retention, now
// and then at intervals, until Shutdown.
func (r *Runtime) purgeDecisions() {
	defer close(r.purgeDone)
	tick := time.NewTicker(purgeInterval(r.svc.DecisionRetention))
	defer tick.Stop()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		n, err := r.svc.PurgeDecisions(ctx)
		cancel()
		switch {
		case err != nil:
			r.log.Warn("removing old decision records failed; it is tried again", "error", err.Error())
		case n > 0:
			r.log.Info("removed decision records older than the retention", "records", n, "retention", r.svc.DecisionRetention.String())
		}
		select {
		case <-tick.C:
		case <-r.stopPurge:
			return
		}
	}
}

// New builds Studio from a validated configuration: it opens the Registry
// store and loads the profiles. It binds nothing.
func New(ctx context.Context, cfg *config.Config, opts Options) (*Runtime, error) {
	w := opts.Log
	if w == nil {
		w = os.Stderr
	}
	var h slog.Handler = slog.NewJSONHandler(w, &slog.HandlerOptions{Level: cfg.LogLevel()})
	if cfg.String("log.format") == "text" {
		h = slog.NewTextHandler(w, &slog.HandlerOptions{Level: cfg.LogLevel()})
	}
	r := &Runtime{cfg: cfg, log: slog.New(h).With("component", "studio"), serveErr: make(chan error, 1)}

	engines := opts.Engines
	if engines == nil {
		reg, err := registry.Default()
		if err != nil {
			return nil, fmt.Errorf("the built-in engines failed the conformance gate: %w", err)
		}
		if err := reg.Select("cel@1", cfg.String("engines.cel.implementation")); err != nil {
			return nil, fmt.Errorf("engines.cel.implementation: %w", err)
		}
		engines = reg
	}
	// With an evaluators file Studio knows the evaluators and is as
	// strict about leaves as a Verdict; without one it checks their form.
	leafEvaluators := opts.Evaluators
	if file := cfg.String("evaluators.file"); leafEvaluators == nil && file != "" {
		reg, err := evaluators.Load(file, nil)
		if err != nil {
			return nil, fmt.Errorf("evaluators.file: %w", err)
		}
		leafEvaluators = reg
	}
	profiles, err := config.LoadProfiles(cfg.String("profiles.dir"))
	if err != nil {
		return nil, fmt.Errorf("profiles: %w", err)
	}
	store := opts.Store
	if store == nil {
		r.ownStore = true
		switch cfg.String("registry.store") {
		case "memory":
			store = NewMemoryStore()
		default:
			store, err = OpenPostgres(ctx, cfg.String("registry.databaseUrl"), int(cfg.Int("registry.maxConnections")))
			if err != nil {
				return nil, err
			}
		}
	}
	environments, err := ParseEnvironments(cfg.String("environments"))
	if err != nil {
		return nil, fmt.Errorf("environments: %w", err)
	}
	namespaces, err := LoadNamespaces(cfg.String("namespaces.file"))
	if err != nil {
		return nil, fmt.Errorf("namespaces.file: %w", err)
	}
	shares, err := ParseRolloutShares(cfg.String("distribution.rollout.initialShare"), environments)
	if err != nil {
		return nil, fmt.Errorf("distribution.rollout.initialShare: %w", err)
	}
	r.svc = &Service{
		Store: store, Engines: engines, Evaluators: leafEvaluators, Profiles: profiles, Environments: environments, Namespaces: namespaces, ReviewRequired: cfg.Bool("review.required"),
		RolloutShares:    shares,
		DecisionsEnabled: cfg.Bool("decisions.enabled"), DecisionRetention: cfg.Duration("decisions.retention"),
		MaxPolicyBytes: int(cfg.Int("limits.maxPolicyBytes")), MaxRules: int(cfg.Int("limits.maxRulesPerPolicy")), Now: opts.Now,
	}
	r.svc.PeopleKnown = cfg.String("auth.mode") == "oidc"
	if r.svc.ReviewRequiredAnywhere() && cfg.String("auth.mode") != "oidc" {
		return nil, errors.New("review is required (studio.review.required, or review: required of a namespace) and needs studio.auth.mode oidc: a review is the approval of a second person, and with a shared token or without authentication Studio cannot tell people apart")
	}
	if err := r.svc.Initialize(ctx); err != nil {
		return nil, fmt.Errorf("registry: preparing the first environment: %w", err)
	}
	ui := opts.UIFiles
	if dir := cfg.String("interfaces.ui.dir"); dir != "" {
		ui = os.DirFS(dir)
	}
	token := ""
	if cfg.String("auth.mode") == "token" {
		token = cfg.String("auth.token")
	}
	var oidc *OIDC
	if cfg.String("auth.mode") == "oidc" {
		v, err := authn.New(authn.Config{
			Issuer: cfg.String("auth.oidc.issuer"), Audience: cfg.String("auth.oidc.audience"),
			JWKSURL: cfg.String("auth.oidc.jwksUrl"), JWKSFile: cfg.String("auth.oidc.jwksFile"),
		})
		if err != nil {
			return nil, fmt.Errorf("auth.oidc: %w", err)
		}
		oidc = &OIDC{
			Verifier: v, Issuer: cfg.String("auth.oidc.issuer"), Log: r.log,
			RolesClaim: cfg.String("auth.oidc.rolesClaim"), ActorClaim: cfg.String("auth.oidc.actorClaim"),
			ClientID: cfg.String("auth.oidc.clientId"), ClientSecret: cfg.String("auth.oidc.clientSecret"), Scopes: cfg.String("auth.oidc.scopes"),
		}
		r.authNote = "oidc, keys from " + v.Source()
	}
	var signer *sign.Signer
	if key := cfg.String("signing.privateKey"); key != "" {
		var err error
		if signer, err = sign.ParsePrivateKey(key); err != nil {
			return nil, fmt.Errorf("signing.privateKey: %w", err)
		}
		r.signingKey = sign.PublicKeyText(signer.Public())
	}
	if cfg.Bool("distribution.push.sse.enabled") {
		r.push = NewNotifier(r.svc, cfg.Duration("distribution.push.sse.keepAlive"))
		r.push.Max = int(cfg.Int("distribution.push.sse.maxStreams"))
	}
	environmentKeys, err := ParseEnvironmentKeys(cfg.String("interfaces.bundles.environmentKeys"), r.svc.environments(), cfg.String("interfaces.bundles.apiKey") != "")
	if err != nil {
		return nil, fmt.Errorf("interfaces.bundles.environmentKeys: %w", err)
	}
	r.handler = Handler(r.svc, HandlerOptions{
		EnvironmentKeys: environmentKeys,
		Signer:          signer, Push: r.push, Log: r.log, LocalOnly: token == "" && oidc == nil && localTCP(cfg.String("interfaces.listen")),
		API: cfg.Bool("interfaces.api.enabled"), UI: cfg.Bool("interfaces.ui.enabled"), Bundles: cfg.Bool("interfaces.bundles.enabled"),
		Token: token, OIDC: oidc, BundleKey: cfg.String("interfaces.bundles.apiKey"), MaxRequestBytes: cfg.Int("interfaces.maxRequestBytes"), UIFiles: ui,
	})
	return r, nil
}

// Service is the transport-neutral service behind the HTTP adapter.
func (r *Runtime) Service() *Service { return r.svc }

// Handler is the HTTP adapter, for tests that need no listener.
func (r *Runtime) Handler() http.Handler { return r.handler }

// Addr is the bound address, with the real port when 0 was configured.
func (r *Runtime) Addr() string {
	if r.listener == nil {
		return ""
	}
	return r.listener.Addr().String()
}

// Start binds the listener and serves.
func (r *Runtime) Start() error {
	r.log.Info("effective configuration", "config", r.cfg.Masked())
	if r.signingKey != "" {
		r.log.Info("bundles are signed; give this public key to verdict.sync.trustedKeys", "publicKey", r.signingKey)
	} else {
		r.log.Warn("bundles are served unsigned; set signing.privateKey so runtimes can verify them (FR-3.3)")
	}
	switch mode := r.cfg.String("auth.mode"); mode {
	case "oidc":
		r.log.Info("authentication", "mode", r.authNote, "uiSignIn", r.cfg.String("auth.oidc.clientId") != "")
	case "token":
		r.log.Warn("authentication mode token: every holder of the token is admin and the audit log cannot tell people apart; use auth.mode oidc in production (FR-2.14)")
	default:
		r.log.Warn("authentication mode none: anyone who can reach the API is admin")
	}
	for _, w := range r.cfg.Warnings() {
		r.log.Warn(w)
	}
	l, err := config.Listen(r.cfg.String("interfaces.listen"), r.cfg.String("interfaces.socketMode"))
	if err != nil {
		return fmt.Errorf("interfaces.listen: %w", err)
	}
	if r.cfg.Bool("interfaces.tls.enabled") {
		cert, err := tls.LoadX509KeyPair(r.cfg.String("interfaces.tls.certFile"), r.cfg.String("interfaces.tls.keyFile"))
		if err != nil {
			l.Close()
			return fmt.Errorf("interfaces.tls: %w", err)
		}
		l = tls.NewListener(l, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	}
	r.listener = l
	timeout := r.cfg.Duration("interfaces.requestTimeout")
	r.srv = &http.Server{Handler: r.handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: timeout, WriteTimeout: timeout + 5*time.Second}
	if r.push != nil {
		// Open streams never go idle, so Shutdown would wait for them.
		r.srv.RegisterOnShutdown(r.push.Close)
		go r.push.Run()
	}
	if r.svc.DecisionsEnabled {
		r.stopPurge, r.purgeDone = make(chan struct{}), make(chan struct{})
		go r.purgeDecisions()
	}
	r.log.Info("studio listening", "address", r.Addr(), "bundleNotification", r.push != nil,
		"api", r.cfg.Bool("interfaces.api.enabled"), "ui", r.cfg.Bool("interfaces.ui.enabled"), "bundles", r.cfg.Bool("interfaces.bundles.enabled"), "decisionStore", r.svc.DecisionsEnabled)
	go func() {
		if err := r.srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			r.serveErr <- err
		}
	}()
	return nil
}

// Errors reports a listener that stopped unexpectedly.
func (r *Runtime) Errors() <-chan error { return r.serveErr }

// Log is the logger of the runtime, for what the process around it has
// to say, such as a reload of the configuration.
func (r *Runtime) Log() *slog.Logger { return r.log }

// Shutdown drains requests and closes the store Studio opened itself.
func (r *Runtime) Shutdown(ctx context.Context) error {
	var err error
	if r.push != nil {
		r.push.Close()
	}
	if r.srv != nil {
		err = r.srv.Shutdown(ctx)
	}
	if r.stopPurge != nil {
		close(r.stopPurge)
		<-r.purgeDone
		r.stopPurge = nil
	}
	if r.ownStore {
		if cerr := r.svc.Store.Close(); err == nil {
			err = cerr
		}
	}
	return err
}

// localTCP reports a listen address that is a loopback TCP address.
func localTCP(listen string) bool {
	if _, socket := config.SocketPath(listen); socket {
		return false
	}
	return loopbackHost(listen)
}
