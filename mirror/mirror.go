// Package mirror is the bundle mirror (FR-3.7, ADR-036): a relay that
// serves the bundle endpoint of an upstream Studio to the runtimes of a
// region, and keeps serving the last bundles when the upstream cannot be
// reached.
//
// A mirror passes on: every request of a runtime is asked upstream with
// what the runtime said about itself, so the upstream still decides which
// bundle an instance gets (a gradual rollout works through a mirror) and
// still sees the fleet. What comes back is kept and handed on unchanged,
// signature included. A mirror evaluates nothing, signs nothing and holds
// no signing key: a runtime that verifies signatures accepts through a
// mirror exactly what it would accept from Studio.
package mirror

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/sign"
)

const (
	pathLatest    = "/v1/bundles/latest"
	pathEvents    = "/v1/bundles/events"
	pathDecisions = "/v1/decisions"

	// HeaderStale marks an answer the mirror gave from what it had kept,
	// because the upstream could not be asked.
	HeaderStale = "X-Bundle-Mirror"

	headerInstance = "X-Verdict-Instance"
	maxInstances   = 10000 // instances remembered per environment
)

// Options are the parts of a mirror a test replaces.
type Options struct {
	Log    io.Writer    // nil: standard error
	Client *http.Client // nil: a client with the configured timeout
}

type kept struct {
	raw       []byte
	hash      string
	signature string
}

func (k *kept) etag() string { return `"` + k.hash + `"` }

// environment is what the mirror knows about one environment.
type environment struct {
	name string // "" for an upstream that has only one

	mu         sync.Mutex
	stable     *kept             // what an instance nobody knows gets: the answer to the mirror's own poll
	bundles    map[string]*kept  // by hash
	order      []string          // hashes, oldest first
	byInstance map[string]string // the hash each instance was last given
	reachable  bool              // the last request to the upstream was answered
	lastError  string
	subs       map[chan string]struct{}

	wake chan struct{}
}

// Runtime is a running mirror.
type Runtime struct {
	cfg      *config.Config
	log      *slog.Logger
	client   *http.Client // requests with a deadline
	stream   *http.Client // the notification stream: no deadline
	upstream string
	verifier *sign.Verifier
	maxBytes int64
	keep     int
	dir      string

	envs         map[string]*environment
	upstreamKeys map[string]string   // per environment
	keys         map[string][]string // downstream, per environment
	key          string              // downstream, general

	streams   chan struct{} // one token per open notification stream
	listener  net.Listener
	server    *http.Server
	serveErr  chan error
	cancel    context.CancelFunc
	loops     sync.WaitGroup
	closeOnce sync.Once
	closed    chan struct{}
}

// New builds a mirror from a validated configuration. It binds nothing
// and asks nothing; what the cache directory holds is loaded.
func New(cfg *config.Config, opts Options) (*Runtime, error) {
	w := opts.Log
	if w == nil {
		w = os.Stderr
	}
	var h slog.Handler = slog.NewJSONHandler(w, &slog.HandlerOptions{Level: cfg.LogLevel()})
	if cfg.String("log.format") == "text" {
		h = slog.NewTextHandler(w, &slog.HandlerOptions{Level: cfg.LogLevel()})
	}
	r := &Runtime{
		cfg: cfg, log: slog.New(h).With("component", "mirror"), upstream: strings.TrimRight(cfg.String("upstream.url"), "/"),
		maxBytes: cfg.Int("limits.maxBundleBytes"), keep: int(cfg.Int("cache.maxBundles")), dir: cfg.String("cache.dir"),
		envs: map[string]*environment{}, key: cfg.String("interfaces.apiKey"),
		streams: make(chan struct{}, cfg.Int("interfaces.events.maxStreams")), serveErr: make(chan error, 1), closed: make(chan struct{}),
	}
	if _, err := url.Parse(r.upstream); err != nil {
		return nil, fmt.Errorf("upstream.url: %w", err)
	}
	// Redirects are not followed: the upstream key must not travel to
	// wherever an answer points.
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r.client = opts.Client
	if r.client == nil {
		r.client = &http.Client{Timeout: cfg.Duration("upstream.timeout"), CheckRedirect: noRedirect}
	}
	r.stream = &http.Client{Transport: r.client.Transport, CheckRedirect: noRedirect}
	if list := cfg.String("upstream.trustedKeys"); list != "" {
		v, err := sign.ParseTrustedKeys(list)
		if err != nil {
			return nil, fmt.Errorf("upstream.trustedKeys: %w", err)
		}
		r.verifier = v
	}
	names := []string{""}
	if list := cfg.String("environments"); list != "" {
		names = strings.Split(list, ",")
	}
	for _, name := range names {
		r.envs[name] = &environment{name: name, bundles: map[string]*kept{}, byInstance: map[string]string{}, subs: map[chan string]struct{}{}, wake: make(chan struct{}, 1)}
	}
	up, err := r.environmentKeys(cfg.String("upstream.environmentKeys"), 1)
	if err != nil {
		return nil, fmt.Errorf("upstream.environmentKeys: %w", err)
	}
	r.upstreamKeys = map[string]string{}
	for name := range r.envs {
		r.upstreamKeys[name] = cfg.String("upstream.apiKey")
		if keys := up[name]; len(keys) > 0 {
			r.upstreamKeys[name] = keys[len(keys)-1]
		}
	}
	if r.keys, err = r.environmentKeys(cfg.String("interfaces.environmentKeys"), 16); err != nil {
		return nil, fmt.Errorf("interfaces.environmentKeys: %w", err)
	}
	if len(r.keys) > 0 && r.key == "" {
		for name := range r.envs {
			if len(r.keys[name]) == 0 {
				return nil, fmt.Errorf("interfaces.environmentKeys: '%s' has no key, and there is no interfaces.apiKey for it to fall back on", name)
			}
		}
	}
	if r.dir != "" {
		if err := os.MkdirAll(r.dir, 0o700); err != nil {
			return nil, fmt.Errorf("cache.dir: %w", err)
		}
		for _, e := range r.envs {
			r.loadKept(e)
		}
	}
	return r, nil
}

// environmentKeys reads environment=key entries for the environments of
// this mirror.
func (r *Runtime) environmentKeys(setting string, minLength int) (map[string][]string, error) {
	out := map[string][]string{}
	for _, entry := range strings.FieldsFunc(setting, func(c rune) bool { return c == ',' || unicode.IsSpace(c) }) {
		name, key, ok := strings.Cut(entry, "=")
		switch {
		case !ok || name == "":
			return nil, errors.New("every entry has the form environment=key")
		case r.envs[name] == nil:
			return nil, fmt.Errorf("'%s' is not an environment of this mirror (mirror.environments)", name)
		case len(key) < minLength:
			return nil, fmt.Errorf("the key of '%s' needs at least %d characters", name, minLength)
		}
		out[name] = append(out[name], key)
	}
	return out, nil
}

// Log is the mirror's logger.
func (r *Runtime) Log() *slog.Logger { return r.log }

// Addr is the address the mirror listens on, once started.
func (r *Runtime) Addr() string {
	if r.listener == nil {
		return ""
	}
	return r.listener.Addr().String()
}

// Errors reports a listener that stopped by itself.
func (r *Runtime) Errors() <-chan error { return r.serveErr }

// Start binds the listener and starts following the upstream.
func (r *Runtime) Start(ctx context.Context) error {
	l, err := net.Listen("tcp", r.cfg.String("interfaces.listen"))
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
	for _, w := range r.cfg.Warnings() {
		r.log.Warn(w)
	}
	if r.key == "" && len(r.keys) == 0 {
		r.log.Warn("bundles are served without a key (interfaces.apiKey)")
	}
	r.log.Info("mirror starting", "listen", r.Addr(), "upstream", r.upstream, "environments", r.cfg.String("environments"), "config", json.RawMessage(r.cfg.MaskedJSON()))

	mux := http.NewServeMux()
	mux.HandleFunc("GET "+pathLatest, r.serveLatest)
	if r.cfg.Bool("interfaces.events.enabled") {
		mux.HandleFunc("GET "+pathEvents, r.serveEvents)
	}
	if r.cfg.Bool("interfaces.decisions.forward") {
		mux.HandleFunc("POST "+pathDecisions, r.forwardDecisions)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", r.serveReady)
	r.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute, ErrorLog: slog.NewLogLogger(r.log.Handler(), slog.LevelWarn)}
	go func() {
		if err := r.server.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			r.serveErr <- err
		}
	}()

	ctx, r.cancel = context.WithCancel(ctx)
	for _, e := range r.envs {
		r.loops.Add(1)
		go func() { defer r.loops.Done(); r.follow(ctx, e) }()
		if r.cfg.Bool("upstream.events") {
			r.loops.Add(1)
			go func() { defer r.loops.Done(); r.listen(ctx, e) }()
		}
	}
	return nil
}

// Shutdown stops the mirror.
func (r *Runtime) Shutdown(ctx context.Context) error {
	r.closeOnce.Do(func() { close(r.closed) })
	if r.cancel != nil {
		r.cancel()
	}
	var err error
	if r.server != nil {
		err = r.server.Shutdown(ctx)
	}
	r.loops.Wait()
	return err
}

// ---- the upstream ---------------------------------------------------------

func (r *Runtime) upstreamURL(path string, e *environment) string {
	if e.name == "" {
		return r.upstream + path
	}
	return r.upstream + path + "?environment=" + url.QueryEscape(e.name)
}

// answer is what the upstream said to one request for a bundle.
type answer struct {
	status int
	bundle *kept  // with 200
	body   []byte // with anything else that is passed on
	ctype  string
}

// errUpstream means the upstream gave nothing the mirror can pass on.
type errUpstream struct{ why string }

func (e *errUpstream) Error() string { return e.why }

// ask asks the upstream for a bundle. describe are the headers the asking
// runtime described itself with, etag what it has.
func (r *Runtime) ask(ctx context.Context, e *environment, describe http.Header, etag string) (*answer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.upstreamURL(pathLatest, e), nil)
	if err != nil {
		return nil, err
	}
	for name, values := range describe {
		if strings.HasPrefix(name, "X-Verdict-") && len(values) > 0 {
			req.Header.Set(name, values[0])
		}
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if key := r.upstreamKeys[e.name]; key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, &errUpstream{"the upstream cannot be reached: " + cause(err)}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotModified:
		return &answer{status: http.StatusNotModified}, nil
	case http.StatusOK:
		raw, err := io.ReadAll(io.LimitReader(resp.Body, r.maxBytes+1))
		if err != nil {
			return nil, &errUpstream{"the bundle could not be read from the upstream: " + cause(err)}
		}
		if int64(len(raw)) > r.maxBytes {
			return nil, &errUpstream{fmt.Sprintf("the upstream sent a bundle larger than the limit of %d bytes (limits.maxBundleBytes)", r.maxBytes)}
		}
		k := &kept{raw: raw, hash: bundle.Hash(raw), signature: resp.Header.Get(sign.Header)}
		if announced := resp.Header.Get("X-Bundle-Hash"); announced != "" && announced != k.hash {
			return nil, &errUpstream{fmt.Sprintf("the upstream sent a bundle that does not match its announced hash: announced %s, received %s", announced, k.hash)}
		}
		if r.verifier != nil {
			if err := r.verifier.Verify(raw, k.signature); err != nil {
				return nil, &errUpstream{"the upstream sent a bundle the mirror does not accept: " + err.Error()}
			}
		}
		return &answer{status: http.StatusOK, bundle: k}, nil
	case http.StatusNotFound:
		// Nothing deployed yet, or an environment the upstream does not
		// have: the runtime is told what the upstream says.
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &answer{status: http.StatusNotFound, body: body, ctype: resp.Header.Get("Content-Type")}, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, &errUpstream{fmt.Sprintf("the upstream refused the mirror's key (%d); check mirror.upstream.apiKey", resp.StatusCode)}
	}
	return nil, &errUpstream{fmt.Sprintf("the upstream answered %d", resp.StatusCode)}
}

func cause(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		// Without the address: it may carry a key in a query.
		if ue.Timeout() {
			return "timeout"
		}
		err = ue.Err
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Err != nil {
		return op.Err.Error()
	}
	return err.Error()
}

// keepBundle remembers a bundle of an environment, and forgets the oldest
// when there are too many. The stable bundle and the ones instances were
// last given are what the limit is for; the stable one is never forgotten.
func (e *environment) keepBundle(k *kept, max int) *kept {
	if have := e.bundles[k.hash]; have != nil {
		if k.signature != "" {
			have.signature = k.signature // the current key applies
		}
		return have
	}
	e.bundles[k.hash] = k
	e.order = append(e.order, k.hash)
	for i := 0; len(e.order) > max && i < len(e.order); {
		if h := e.order[i]; e.stable != nil && e.stable.hash == h || h == k.hash {
			i++
			continue
		}
		delete(e.bundles, e.order[i])
		e.order = append(e.order[:i], e.order[i+1:]...)
	}
	return k
}

func (e *environment) gave(instance, hash string) {
	if instance == "" || hash == "" {
		return
	}
	if _, known := e.byInstance[instance]; !known && len(e.byInstance) >= maxInstances {
		for other := range e.byInstance { // any one: the map is a hint
			delete(e.byInstance, other)
			break
		}
	}
	e.byInstance[instance] = hash
}

func (e *environment) upstreamState(err error) (changed bool) {
	was := e.reachable
	e.reachable, e.lastError = err == nil, ""
	if err != nil {
		e.lastError = err.Error()
	}
	return was != e.reachable
}

// follow keeps the stable bundle of an environment current: it asks the
// upstream as nobody in particular, at the poll interval and whenever the
// upstream announces a change.
func (r *Runtime) follow(ctx context.Context, e *environment) {
	interval := r.cfg.Duration("upstream.interval")
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-e.wake:
		}
		r.poll(ctx, e)
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(interval)
	}
}

func (r *Runtime) poll(ctx context.Context, e *environment) {
	e.mu.Lock()
	etag := ""
	if e.stable != nil {
		etag = e.stable.etag()
	}
	e.mu.Unlock()
	a, err := r.ask(ctx, e, nil, etag)
	if ctx.Err() != nil {
		return
	}
	e.mu.Lock()
	changed := e.upstreamState(err)
	var fresh *kept
	if err == nil && a.status == http.StatusOK && (e.stable == nil || e.stable.hash != a.bundle.hash) {
		fresh = e.keepBundle(a.bundle, r.keep)
		e.stable = fresh
	}
	e.mu.Unlock()
	switch {
	case err != nil && changed:
		r.log.Warn("the upstream cannot be asked; the mirror serves what it has", "environment", e.name, "error", err.Error())
	case err == nil && changed:
		r.log.Info("the upstream answers", "environment", e.name)
	}
	if fresh != nil {
		r.log.Info("new bundle", "environment", e.name, "hash", fresh.hash, "signed", fresh.signature != "")
		r.saveKept(e, fresh)
		e.announce(fresh.hash)
	}
}

// announce tells the open notification streams of an environment.
func (e *environment) announce(hash string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for ch := range e.subs {
		select {
		case ch <- hash:
		default: // a stream that is behind gets the next one
		}
	}
}

// listen reads the notification stream of the upstream and passes every
// event on. Without a stream the poll finds changes.
func (r *Runtime) listen(ctx context.Context, e *environment) {
	backoff := time.Second
	for ctx.Err() == nil {
		connected, err := r.listenOnce(ctx, e)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = time.Second
		}
		r.log.Debug("the notification stream of the upstream ended", "environment", e.name, "error", fmt.Sprint(err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

func (r *Runtime) listenOnce(ctx context.Context, e *environment) (connected bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.upstreamURL(pathEvents, e), nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "text/event-stream")
	if key := r.upstreamKeys[e.name]; key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := r.stream.Do(req)
	if err != nil {
		return false, errors.New(cause(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return false, fmt.Errorf("the notification stream answered %d", resp.StatusCode)
	}
	// A stream that goes quiet, with not even a keep-alive, is a broken
	// connection that nobody reported.
	const quiet = 45 * time.Second
	idle := time.AfterFunc(quiet, cancel)
	defer idle.Stop()
	r.log.Info("listening for bundle notifications from the upstream", "environment", e.name)
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(make([]byte, 0, 4096), 64<<10)
	event := ""
	for lines.Scan() {
		idle.Reset(quiet)
		line := lines.Text()
		switch {
		case line == "":
			event = ""
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(line[len("event:"):])
		case strings.HasPrefix(line, "data:") && event == "bundle":
			var msg struct {
				Hash string `json:"hash"`
			}
			if json.Unmarshal([]byte(strings.TrimSpace(line[len("data:"):])), &msg) == nil && msg.Hash != "" {
				// The event is a hint for the runtimes: each asks, and the
				// upstream says what that one gets. The mirror asks too.
				e.announce(msg.Hash)
				select {
				case e.wake <- struct{}{}:
				default:
				}
			}
		}
	}
	return true, lines.Err()
}

// ---- what is kept on disk -------------------------------------------------

func (r *Runtime) file(e *environment) string {
	name := e.name
	if name == "" {
		name = "_default"
	}
	return filepath.Join(r.dir, name+".bundle.tar.gz")
}

func (r *Runtime) saveKept(e *environment, k *kept) {
	if r.dir == "" {
		return
	}
	// The signature first: a bundle file without it would be refused at
	// the next start where signatures are checked.
	err := writeFileAtomic(r.file(e)+sign.FileSuffix, []byte(k.signature+"\n"))
	if err == nil {
		err = writeFileAtomic(r.file(e), k.raw)
	}
	if err != nil {
		r.log.Warn("the bundle could not be saved for the next start", "environment", e.name, "error", err.Error())
	}
}

func (r *Runtime) loadKept(e *environment) {
	info, err := os.Stat(r.file(e))
	if err != nil || info.Size() > r.maxBytes {
		return
	}
	raw, err := os.ReadFile(r.file(e))
	if err != nil {
		return
	}
	sig, _ := os.ReadFile(r.file(e) + sign.FileSuffix)
	k := &kept{raw: raw, hash: bundle.Hash(raw), signature: strings.TrimSpace(string(sig))}
	if r.verifier != nil {
		if err := r.verifier.Verify(raw, k.signature); err != nil {
			r.log.Warn("the saved bundle is not used", "environment", e.name, "error", err.Error())
			return
		}
	}
	e.stable = e.keepBundle(k, r.keep)
	r.log.Info("serving the saved bundle until the upstream answers", "environment", e.name, "hash", k.hash)
}

func writeFileAtomic(name string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(name), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), name)
}

// ---- what runtimes call ---------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": code, "message": message}})
}

func bearerOK(header, secret string) bool {
	const p = "Bearer "
	if len(header) < len(p) || !strings.EqualFold(header[:len(p)], p) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(header[len(p):]), []byte(secret)) == 1
}

// caller checks the key and finds the environment a request is about.
// Nothing about the environments is said to a caller without a key.
func (r *Runtime) caller(w http.ResponseWriter, req *http.Request) *environment {
	name := req.URL.Query().Get("environment")
	header := req.Header.Get("Authorization")
	ok := false
	switch keys := r.keys[name]; {
	case len(keys) > 0:
		for _, key := range keys {
			ok = ok || bearerOK(header, key)
		}
	case r.key != "":
		ok = bearerOK(header, r.key)
	case len(r.keys) > 0:
		// No general key, and none for this environment: the holder of
		// any key may be told that it is not served, and nobody else.
		for _, keys := range r.keys {
			for _, key := range keys {
				ok = ok || bearerOK(header, key)
			}
		}
	default:
		ok = true
	}
	if !ok {
		fail(w, http.StatusUnauthorized, "UNAUTHENTICATED", "missing or invalid credentials")
		return nil
	}
	e := r.envs[name]
	if e == nil {
		what := "'" + name + "'"
		if name == "" {
			what = "requests that name no environment"
		}
		fail(w, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("this mirror does not serve %s (mirror.environments)", what))
	}
	return e
}

func matches(ifNoneMatch, etag string) bool {
	for _, candidate := range strings.Split(ifNoneMatch, ",") {
		if c := strings.TrimSpace(candidate); c != "" && (c == etag || c == "W/"+etag || c == "*") {
			return true
		}
	}
	return false
}

func (r *Runtime) send(w http.ResponseWriter, k *kept, stale bool) {
	h := w.Header()
	h.Set("ETag", k.etag())
	if k.signature != "" {
		h.Set(sign.Header, k.signature)
	}
	if stale {
		h.Set(HeaderStale, "stale")
	}
	h.Set("X-Bundle-Hash", k.hash)
	h.Set("Content-Type", "application/vnd.policy-manager.bundle+gzip")
	h.Set("Content-Length", fmt.Sprint(len(k.raw)))
	h.Set("Cache-Control", "no-cache")
	w.Write(k.raw)
}

func (r *Runtime) serveLatest(w http.ResponseWriter, req *http.Request) {
	e := r.caller(w, req)
	if e == nil {
		return
	}
	instance, have := req.Header.Get(headerInstance), req.Header.Get("If-None-Match")
	a, err := r.ask(req.Context(), e, req.Header, have)
	if req.Context().Err() != nil {
		return
	}
	e.mu.Lock()
	changed := e.upstreamState(err)
	if err == nil {
		switch a.status {
		case http.StatusOK:
			a.bundle = e.keepBundle(a.bundle, r.keep)
			e.gave(instance, a.bundle.hash)
		case http.StatusNotModified:
			// The upstream agrees with what the instance has.
			e.gave(instance, strings.Trim(strings.TrimPrefix(strings.TrimSpace(strings.Split(have, ",")[0]), "W/"), `"`))
		}
		e.mu.Unlock()
		if changed {
			r.log.Info("the upstream answers", "environment", e.name)
		}
		switch a.status {
		case http.StatusOK:
			r.send(w, a.bundle, false)
		case http.StatusNotModified:
			w.Header().Set("ETag", strings.TrimSpace(strings.Split(have, ",")[0]))
			w.WriteHeader(http.StatusNotModified)
		default:
			if a.ctype != "" {
				w.Header().Set("Content-Type", a.ctype)
			}
			w.WriteHeader(a.status)
			w.Write(a.body)
		}
		return
	}
	// The upstream cannot be asked. An instance gets again what it was
	// last given; one the mirror does not know keeps what it has, and one
	// that has nothing gets the stable bundle. Nobody is moved to a bundle
	// the upstream did not choose for it.
	k := e.bundles[e.byInstance[instance]]
	if k == nil && have == "" {
		k = e.stable
	}
	e.mu.Unlock()
	if changed {
		r.log.Warn("the upstream cannot be asked; the mirror serves what it has", "environment", e.name, "error", err.Error())
	}
	switch {
	case k != nil && !matches(have, k.etag()):
		r.send(w, k, true)
	case k != nil || have != "":
		etag := strings.TrimSpace(strings.Split(have, ",")[0])
		if k != nil {
			etag = k.etag()
		}
		w.Header().Set("ETag", etag)
		w.Header().Set(HeaderStale, "stale")
		w.WriteHeader(http.StatusNotModified)
	default:
		w.Header().Set("Retry-After", "10")
		fail(w, http.StatusServiceUnavailable, "UPSTREAM_UNAVAILABLE", "the mirror has no bundle for this environment yet, and its upstream cannot be asked")
	}
}

func (r *Runtime) serveEvents(w http.ResponseWriter, req *http.Request) {
	e := r.caller(w, req)
	if e == nil {
		return
	}
	select {
	case r.streams <- struct{}{}:
		defer func() { <-r.streams }()
	default:
		w.Header().Set("Retry-After", "30")
		fail(w, http.StatusServiceUnavailable, "OVERLOADED", fmt.Sprintf("%d notification streams are open, which is the limit (mirror.interfaces.events.maxStreams); keep polling", cap(r.streams)))
		return
	}
	ch := make(chan string, 4)
	e.mu.Lock()
	e.subs[ch] = struct{}{}
	current := ""
	if e.stable != nil {
		current = e.stable.hash
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.subs, ch)
		e.mu.Unlock()
	}()
	rc := http.NewResponseController(w)
	rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	write := func(text string) error {
		if _, err := io.WriteString(w, text); err != nil {
			return err
		}
		return rc.Flush()
	}
	send := func(hash string) error {
		data, _ := json.Marshal(map[string]string{"environment": e.name, "hash": hash})
		return write("event: bundle\ndata: " + string(data) + "\n\n")
	}
	var err error
	if current != "" {
		err = send(current)
	} else {
		err = write(": no bundle yet\n\n")
	}
	keepAlive := time.NewTicker(r.cfg.Duration("interfaces.events.keepAlive"))
	defer keepAlive.Stop()
	for err == nil {
		select {
		case <-req.Context().Done():
			return
		case <-r.closed:
			return
		case hash := <-ch:
			err = send(hash)
		case <-keepAlive.C:
			err = write(": keep-alive\n\n")
		}
	}
}

// forwardDecisions passes a batch of decision records on to the upstream
// and its answer back. The mirror keeps nothing: when the upstream cannot
// be reached, the runtime is told, and it sends the batch again later.
func (r *Runtime) forwardDecisions(w http.ResponseWriter, req *http.Request) {
	e := r.caller(w, req)
	if e == nil {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, r.cfg.Int("interfaces.maxRequestBytes")))
	if err != nil {
		fail(w, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", "the request body is larger than the limit (mirror.interfaces.maxRequestBytes)")
		return
	}
	up, err := http.NewRequestWithContext(req.Context(), http.MethodPost, r.upstreamURL(pathDecisions, e), bytes.NewReader(body))
	if err != nil {
		fail(w, http.StatusInternalServerError, "INTERNAL", "internal error")
		return
	}
	up.Header.Set("Content-Type", "application/json")
	for name, values := range req.Header {
		if strings.HasPrefix(name, "X-Verdict-") && len(values) > 0 {
			up.Header.Set(name, values[0])
		}
	}
	if key := r.upstreamKeys[e.name]; key != "" {
		up.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := r.client.Do(up)
	if err != nil {
		w.Header().Set("Retry-After", "10")
		fail(w, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", "the upstream cannot be reached; send the records again later")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		// The runtime's key was right; the mirror's was not.
		r.log.Warn("the upstream refused the mirror's key for decision records", "environment", e.name, "status", resp.StatusCode)
		fail(w, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", "the upstream refused the mirror's key")
		return
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, io.LimitReader(resp.Body, 1<<20))
}

// serveReady says whether the mirror can give every environment a bundle,
// and how the upstream is doing. It names hashes and nothing else.
func (r *Runtime) serveReady(w http.ResponseWriter, _ *http.Request) {
	ready := true
	envs := map[string]any{}
	for name, e := range r.envs {
		e.mu.Lock()
		state := map[string]any{"upstream": "reachable", "bundles": len(e.bundles)}
		if !e.reachable {
			state["upstream"] = "unreachable"
		}
		if e.stable != nil {
			state["bundle"] = e.stable.hash
		} else {
			ready = false
		}
		e.mu.Unlock()
		if name == "" {
			name = "(default)"
		}
		envs[name] = state
	}
	status, text := http.StatusOK, "ready"
	if !ready {
		status, text = http.StatusServiceUnavailable, "no bundle"
	}
	writeJSON(w, status, map[string]any{"status": text, "environments": envs})
}
