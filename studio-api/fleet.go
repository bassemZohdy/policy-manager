package studio

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

// ---- the fleet (FR-2.12, ADR-021) -----------------------------------------

// The request headers a runtime describes itself with on the bundle
// endpoint. All are optional; a request without HeaderInstance reports
// nothing.
const (
	HeaderInstance = "X-Verdict-Instance" // the instance id
	HeaderBundle   = "X-Verdict-Bundle"   // the hash of the active bundle
	HeaderStarted  = "X-Verdict-Started"  // start time, RFC 3339
	HeaderInterval = "X-Verdict-Interval" // poll interval in seconds
	HeaderError    = "X-Verdict-Error"    // the last synchronization error
	HeaderPush     = "X-Verdict-Push"     // connected or disconnected
)

// Runtime states in the fleet view.
const (
	RuntimeHealthy = "healthy" // seen lately, no error, on the environment's current bundle
	RuntimeBehind  = "behind"  // seen lately, but on another bundle than the current one
	RuntimeFailing = "failing" // its last synchronization failed
	RuntimeSilent  = "silent"  // not seen for three poll intervals
)

const (
	// fleetRetention is how long an instance that stopped reporting
	// stays in the fleet view.
	fleetRetention = 24 * time.Hour
	maxErrorChars  = 300
)

var (
	instanceID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	bundleHash = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// RuntimeView is one runtime instance in the fleet view. Everything but
// lastSeen, expectedBundle and status is what the instance said itself.
type RuntimeView struct {
	ID             string     `json:"id"`
	Environment    string     `json:"environment"`
	Status         string     `json:"status"`
	Bundle         string     `json:"bundle,omitempty"`
	ExpectedBundle string     `json:"expectedBundle,omitempty"`
	LastSeen       time.Time  `json:"lastSeen"`
	StartedAt      *time.Time `json:"startedAt,omitempty"`
	PollSeconds    int        `json:"pollSeconds,omitempty"`
	Push           string     `json:"push,omitempty"`
	LastError      string     `json:"lastError,omitempty"`
	// Rollout: during a rollout in its environment, whether the instance
	// is meant to have the new bundle or the stable one.
	Rollout string `json:"rollout,omitempty"`
}

// RecordRuntime keeps what a runtime said about itself with a bundle
// request. The values come from whoever holds the bundle key, so they are
// checked and bounded; a report that is not well formed is dropped. It
// never fails the request it came with.
func (s *Service) RecordRuntime(ctx context.Context, r RuntimeStatus) {
	if !instanceID.MatchString(r.ID) {
		return
	}
	if !bundleHash.MatchString(r.Bundle) {
		r.Bundle = ""
	}
	if r.Push != "connected" && r.Push != "disconnected" {
		r.Push = ""
	}
	if r.PollSeconds < 0 || r.PollSeconds > 86400 {
		r.PollSeconds = 0
	}
	r.LastError = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return ' '
		}
		return c
	}, r.LastError)
	if chars := []rune(r.LastError); len(chars) > maxErrorChars {
		r.LastError = string(chars[:maxErrorChars]) + "…"
	}
	now := s.now()
	if r.StartedAt.After(now.Add(time.Minute)) || r.StartedAt.Year() < 2000 {
		r.StartedAt = time.Time{}
	}
	r.LastSeen = now
	s.Store.ReportRuntime(ctx, r)
}

// ListRuntimes is the fleet view: every instance that reported within the
// last day, with the bundle its environment expects.
func (s *Service) ListRuntimes(ctx context.Context) ([]RuntimeView, *Error) {
	now := s.now()
	if err := s.Store.ForgetRuntimes(ctx, now.Add(-fleetRetention)); err != nil {
		return nil, internal(err)
	}
	all, err := s.Store.Runtimes(ctx)
	if err != nil {
		return nil, internal(err)
	}
	expected := map[string]string{}
	rollouts := map[string]*Rollout{}
	err = s.Store.View(ctx, func(tx Tx) error {
		for _, env := range s.environments() {
			hash, err := tx.BundleHash(env)
			if err != nil {
				return err
			}
			expected[env] = hash
			if rollouts[env], err = tx.Rollout(env); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	out := make([]RuntimeView, 0, len(all))
	for _, r := range all {
		v := RuntimeView{
			ID: r.ID, Environment: r.Environment, Bundle: r.Bundle, ExpectedBundle: expected[r.Environment],
			LastSeen: r.LastSeen, PollSeconds: r.PollSeconds, Push: r.Push, LastError: r.LastError,
		}
		if !r.StartedAt.IsZero() {
			started := r.StartedAt
			v.StartedAt = &started
		}
		// During a rollout a runtime is meant to have the new bundle or
		// the stable one, by its place in the share (ADR-027).
		if ro := rollouts[r.Environment]; ro != nil {
			v.Rollout = "new"
			if !inShare(r.ID, ro.Share) {
				v.Rollout, v.ExpectedBundle = "stable", ro.StableBundle
			}
		}
		quiet := 3 * time.Duration(r.PollSeconds) * time.Second
		if quiet < 30*time.Second {
			quiet = 30 * time.Second
		}
		switch {
		case now.Sub(r.LastSeen) > quiet:
			v.Status = RuntimeSilent
		case r.LastError != "":
			v.Status = RuntimeFailing
		case v.ExpectedBundle != "" && r.Bundle != v.ExpectedBundle:
			v.Status = RuntimeBehind
		default:
			v.Status = RuntimeHealthy
		}
		out = append(out, v)
	}
	return out, nil
}

// ---- bundle-change notification (FR-3.4, FR-8.13) -------------------------

// Notifier tells the open notification streams that an environment has a
// new bundle. It hears of a change in two ways: Announce, called by this
// instance's own publish or promotion, and a periodic look at the store,
// which finds the changes made through another Studio instance.
type Notifier struct {
	svc       *Service
	KeepAlive time.Duration // between keep-alive comments on an idle stream
	Check     time.Duration // between two looks at the store
	Max       int           // open streams allowed at once; 0 is no limit

	mu     sync.Mutex
	last   map[string]string
	subs   map[string]map[chan string]struct{}
	closed chan struct{}
	once   sync.Once
}

// NewNotifier returns a notifier and makes it the Announce of svc.
func NewNotifier(svc *Service, keepAlive time.Duration) *Notifier {
	n := &Notifier{svc: svc, KeepAlive: keepAlive, Check: time.Second, last: map[string]string{}, subs: map[string]map[chan string]struct{}{}, closed: make(chan struct{})}
	svc.Announce = n.Announce
	svc.Nudge = n.Nudge
	return n
}

// forced marks a hash that a stream sends although it sent it before.
const forced = "!"

// Nudge delivers the bundle hash of an environment to its streams again:
// the bundle is the same, and more runtimes are now meant to have it.
func (n *Notifier) Nudge(environment, hash string) {
	if hash == "" {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.last[environment] = hash
	for ch := range n.subs[environment] {
		select {
		case <-ch:
		default:
		}
		ch <- forced + hash
	}
}

// Announce delivers the current bundle hash of an environment to its
// streams, once per hash. A stream that has not taken the previous hash
// yet gets only the newest.
func (n *Notifier) Announce(environment, hash string) {
	if hash == "" {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.last[environment] == hash {
		return
	}
	n.last[environment] = hash
	for ch := range n.subs[environment] {
		select {
		case <-ch:
		default:
		}
		ch <- hash
	}
}

// subscribe opens a stream. ok is false when Max streams are open already.
func (n *Notifier) subscribe(environment string) (events <-chan string, cancel func(), ok bool) {
	ch := make(chan string, 1)
	n.mu.Lock()
	if n.Max > 0 {
		open := 0
		for _, s := range n.subs {
			open += len(s)
		}
		if open >= n.Max {
			n.mu.Unlock()
			return nil, nil, false
		}
	}
	if n.subs[environment] == nil {
		n.subs[environment] = map[chan string]struct{}{}
	}
	n.subs[environment][ch] = struct{}{}
	n.mu.Unlock()
	return ch, func() {
		n.mu.Lock()
		delete(n.subs[environment], ch)
		n.mu.Unlock()
	}, true
}

// Streams is the number of open notification streams.
func (n *Notifier) Streams() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	total := 0
	for _, s := range n.subs {
		total += len(s)
	}
	return total
}

// Run looks at the store until Close, for the environments that have a
// stream open.
func (n *Notifier) Run() {
	t := time.NewTicker(n.Check)
	defer t.Stop()
	for {
		select {
		case <-n.closed:
			return
		case <-t.C:
		}
		n.mu.Lock()
		var envs []string
		for env, s := range n.subs {
			if len(s) > 0 {
				envs = append(envs, env)
			}
		}
		n.mu.Unlock()
		if len(envs) == 0 {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		hashes := map[string]string{}
		n.svc.Store.View(ctx, func(tx Tx) error {
			for _, env := range envs {
				hash, err := tx.BundleHash(env)
				if err != nil {
					return err
				}
				hashes[env] = hash
			}
			return nil
		})
		cancel()
		for env, hash := range hashes {
			n.Announce(env, hash)
		}
	}
}

// Close ends Run and every open stream.
func (n *Notifier) Close() { n.once.Do(func() { close(n.closed) }) }
