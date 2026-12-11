package verdict

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/sign"
)

// BundleSource is the port bundles arrive through (ADR-005, ADR-015). The
// built-in adapter pulls over HTTP with conditional requests; MemorySource
// is the in-memory adapter.
type BundleSource interface {
	// Fetch returns the current bundle. etag is what the caller already
	// has, or empty. A Fetch that finds the caller's bundle current
	// returns Unchanged; one that finds nothing published returns
	// ErrNoBundle.
	Fetch(ctx context.Context, etag string) (Fetched, error)
}

// Fetched is the answer of a BundleSource.
type Fetched struct {
	Unchanged bool
	Raw       []byte
	ETag      string
	Hash      string // the hash the source announces, or empty
	Signature string // the detached signature of Raw (ADR-018), or empty
}

// ErrNoBundle means the source has no bundle yet.
var ErrNoBundle = errors.New("no bundle has been published yet")

// HTTPSource pulls from the Studio bundle endpoint (spec/studio-api.openapi.yaml).
type HTTPSource struct {
	URL         string
	Environment string // asked for with the query parameter "environment"; empty asks for none
	APIKey      string
	MaxBytes    int64
	Client      *http.Client
	// Describe, when set, returns headers that tell Studio about this
	// instance, for the fleet view (FR-2.12).
	Describe func() map[string]string
}

func (s *HTTPSource) Fetch(ctx context.Context, etag string) (Fetched, error) {
	target := s.URL
	if s.Environment != "" {
		u, err := url.Parse(s.URL)
		if err != nil {
			return Fetched{}, err
		}
		q := u.Query()
		q.Set("environment", s.Environment)
		u.RawQuery = q.Encode()
		target = u.String()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Fetched{}, err
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if s.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.APIKey)
	}
	if s.Describe != nil {
		for k, v := range s.Describe() {
			req.Header.Set(k, v)
		}
	}
	client := s.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return Fetched{}, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotModified:
		return Fetched{Unchanged: true}, nil
	case http.StatusOK:
		raw, err := io.ReadAll(io.LimitReader(resp.Body, s.MaxBytes+1))
		if err != nil {
			return Fetched{}, fmt.Errorf("reading the bundle: %w", err)
		}
		if int64(len(raw)) > s.MaxBytes {
			return Fetched{}, &rejected{fmt.Errorf("the bundle is larger than the limit of %d bytes", s.MaxBytes)}
		}
		return Fetched{Raw: raw, ETag: resp.Header.Get("ETag"), Hash: resp.Header.Get("X-Bundle-Hash"), Signature: resp.Header.Get(sign.Header)}, nil
	case http.StatusNotFound:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if strings.Contains(string(body), "ENDPOINT_DISABLED") {
			return Fetched{}, errors.New("the bundle endpoint is switched off")
		}
		return Fetched{}, ErrNoBundle
	case http.StatusUnauthorized:
		return Fetched{}, errors.New("the bundle endpoint refused the API key (401)")
	}
	return Fetched{}, fmt.Errorf("the bundle endpoint answered %d", resp.StatusCode)
}

// MemorySource serves whatever was Set; it is the in-memory adapter of the
// port, for tests.
type MemorySource struct {
	mu  sync.Mutex
	raw []byte
	sig string
	err error
}

// SetSigned makes raw the current bundle, served with a signature.
func (m *MemorySource) SetSigned(raw []byte, signature string) {
	m.mu.Lock()
	m.raw, m.sig, m.err = raw, signature, nil
	m.mu.Unlock()
}

// Set makes raw the current bundle. nil means nothing is published.
func (m *MemorySource) Set(raw []byte) { m.SetSigned(raw, "") }

// Fail makes every Fetch return err until the next Set or Fail(nil).
func (m *MemorySource) Fail(err error) { m.mu.Lock(); m.err = err; m.mu.Unlock() }

func (m *MemorySource) Fetch(_ context.Context, etag string) (Fetched, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return Fetched{}, m.err
	}
	if m.raw == nil {
		return Fetched{}, ErrNoBundle
	}
	tag := `"` + bundle.Hash(m.raw) + `"`
	if tag == etag {
		return Fetched{Unchanged: true}, nil
	}
	return Fetched{Raw: m.raw, ETag: tag, Signature: m.sig}, nil
}

// rejected marks a bundle that arrived but was refused.
type rejected struct{ err error }

func (r *rejected) Error() string { return r.err.Error() }
func (r *rejected) Unwrap() error { return r.err }

// syncState is what readiness reports about synchronization.
type syncState struct {
	mu        sync.Mutex
	etag      string
	lastError string
}

// SyncOnce polls the source once. A new bundle is checked completely and
// then activated in one step; anything wrong with it leaves the bundle in
// use untouched (last-known-good, NFR-3, NFR-5). It returns the result
// label used in metrics: updated, unchanged, none, failed or rejected.
func (r *Runtime) SyncOnce(ctx context.Context) (string, error) {
	if r.source == nil {
		return "none", nil
	}
	ctx, cancel := context.WithTimeout(ctx, r.syncTimeout)
	defer cancel()
	r.sync.mu.Lock()
	etag := r.sync.etag
	r.sync.mu.Unlock()

	result, err := r.syncOnce(ctx, etag)
	r.metrics.inc("verdict_bundle_sync_total", labels("result", result))
	r.sync.mu.Lock()
	if err != nil {
		r.sync.lastError = err.Error()
	} else {
		r.sync.lastError = ""
	}
	r.sync.mu.Unlock()
	switch {
	case err == nil && result != "none":
		r.metrics.set("verdict_bundle_last_success_timestamp_seconds", "", float64(r.now().Unix()))
	case err != nil:
		active := "none"
		if b := r.svc.Bundle(); b != nil {
			active = b.Hash
		}
		r.log.Warn("bundle sync failed; the active bundle is unchanged", "result", result, "error", err.Error(), "activeBundle", active)
	}
	return result, err
}

func (r *Runtime) syncOnce(ctx context.Context, etag string) (string, error) {
	f, err := r.source.Fetch(ctx, etag)
	var rej *rejected
	switch {
	case errors.Is(err, ErrNoBundle):
		return "none", nil
	case errors.As(err, &rej):
		return "rejected", err
	case err != nil:
		return "failed", err
	case f.Unchanged:
		return "unchanged", nil
	}
	hash := bundle.Hash(f.Raw)
	if f.Hash != "" && f.Hash != hash {
		return "rejected", fmt.Errorf("the bundle does not match its announced hash: announced %s, received %s", f.Hash, hash)
	}
	if err := r.activate(f.Raw, f.Signature, f.ETag, "endpoint"); err != nil {
		return "rejected", err
	}
	if r.saveBundle {
		// The bundle is already active; failing to keep a copy only
		// affects the next start, so it is reported and not fatal.
		// The signature is written first: a bundle file without its
		// signature would be refused at the next start.
		err := error(nil)
		if f.Signature != "" {
			err = writeFileAtomic(r.bundleFile+sign.FileSuffix, []byte(f.Signature+"\n"))
		}
		if err == nil {
			err = writeFileAtomic(r.bundleFile, f.Raw)
		}
		if err != nil {
			r.log.Warn("the active bundle could not be saved for the next start", "file", r.bundleFile, "error", err.Error())
		}
	}
	return "updated", nil
}

// activate checks a bundle completely and, only if everything is right,
// makes it the active bundle in one step. origin says where it came from
// (endpoint or file) for the log.
func (r *Runtime) activate(raw []byte, signature, etag, origin string) error {
	// The signature is checked before the archive is opened, so bytes that
	// nobody vouched for are never parsed (ADR-018).
	if r.verifier != nil {
		if err := r.verifier.Verify(raw, signature); err != nil {
			return err
		}
	}
	loaded, err := bundle.Load(raw, r.engines, r.loadOptions)
	if err != nil {
		return err
	}
	// A bundle says which environment it was built for, and the signature
	// covers that. A Verdict that knows its environment takes no other
	// (ADR-020): a bundle of dev must not start deciding in prod because
	// a URL or a file was mixed up.
	if r.environment != "" && loaded.Environment != r.environment {
		return fmt.Errorf("the bundle was built for environment %q, this Verdict belongs to %q (sync.environment)", loaded.Environment, r.environment)
	}
	// A bundle older than the active one is a replay: its signature is
	// still good, and it would bring back what was changed since
	// (ADR-022). Only a signed sequence means anything, so this is checked
	// where signatures are.
	if cur := r.svc.Bundle(); r.verifier != nil && !r.acceptOlder && cur != nil && cur.Sequence > 0 &&
		cur.Environment == loaded.Environment && cur.Hash != loaded.Hash && loaded.Sequence <= cur.Sequence {
		if loaded.Sequence == 0 {
			return fmt.Errorf("the bundle has no sequence and the active bundle has sequence %d: it was built before the active one (sync.acceptOlderBundles accepts it)", cur.Sequence)
		}
		return fmt.Errorf("the bundle has sequence %d and the active bundle has sequence %d: it is not newer. If the Registry was restored or replaced, set sync.acceptOlderBundles until this Verdict has its bundle", loaded.Sequence, cur.Sequence)
	}
	prev := r.svc.Swap(loaded)
	r.sync.mu.Lock()
	r.sync.etag = etag
	if r.sync.etag == "" {
		r.sync.etag = `"` + bundle.Hash(raw) + `"`
	}
	r.sync.mu.Unlock()
	r.metrics.setOnly("verdict_bundle_info", labels("hash", loaded.Hash, "environment", loaded.Environment), 1)
	r.metrics.set("verdict_bundle_policies", "", float64(loaded.Count()))
	r.metrics.set("verdict_bundle_activated_timestamp_seconds", "", float64(r.now().Unix()))
	r.metrics.set("verdict_ready", "", 1)
	from := "none"
	if prev != nil {
		from = prev.Hash
	}
	r.metrics.set("verdict_bundle_sequence", "", float64(loaded.Sequence))
	r.log.Info("bundle activated", "bundle", loaded.Hash, "sequence", loaded.Sequence, "previous", from, "policies", loaded.Count(), "environment", loaded.Environment, "origin", origin)
	return nil
}

// loadBundleFile starts from the local bundle file (FR-3.5). The file goes
// through the same checks as a downloaded bundle. It returns an error only
// when Verdict has no bundle endpoint to fall back on; otherwise a missing
// or invalid file is logged and the first poll decides.
func (r *Runtime) loadBundleFile() error {
	if r.bundleFile == "" {
		return nil
	}
	raw, err := readFileLimited(r.bundleFile, r.loadOptions.MaxBytes)
	if err == nil {
		signature := ""
		if r.verifier != nil {
			// A missing signature file is an unsigned bundle, which the
			// verifier refuses with a message that says so.
			if sig, serr := readFileLimited(r.bundleFile+sign.FileSuffix, 4096); serr == nil {
				signature = string(sig)
			} else if !errors.Is(serr, os.ErrNotExist) {
				err = serr
			}
		}
		if err == nil {
			err = r.activate(raw, signature, "", "file")
		}
	}
	if err == nil {
		return nil
	}
	if r.source == nil {
		return fmt.Errorf("sync.bundleFile: %w (and no sync.url is set to get a bundle from)", err)
	}
	if errors.Is(err, os.ErrNotExist) {
		r.log.Info("no bundle file yet; waiting for the bundle endpoint", "file", r.bundleFile)
	} else {
		r.log.Warn("the bundle file was not loaded; waiting for the bundle endpoint", "file", r.bundleFile, "error", err.Error())
	}
	return nil
}

func readFileLimited(name string, max int64) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if max <= 0 {
		max = 64 << 20
	}
	raw, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > max {
		return nil, fmt.Errorf("%s is larger than the limit of %d bytes", name, max)
	}
	return raw, nil
}

// writeFileAtomic replaces name with data so that a reader, or a crash,
// never sees a partly written bundle.
func writeFileAtomic(name string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(name), ".bundle-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), name)
}

func (r *Runtime) syncLoop(ctx context.Context) {
	defer close(r.syncDone)
	if r.source == nil {
		return // file only: there is no endpoint to poll
	}
	t := time.NewTicker(r.syncInterval)
	defer t.Stop()
	for {
		if result, _ := r.SyncOnce(ctx); result == "updated" && r.reports {
			// Tell Studio at once what is active now, and not only with
			// the next poll: the fleet view (FR-2.12) would show this
			// instance as behind until then. The answer is a 304.
			r.SyncOnce(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-r.wake:
			// A notification (FR-3.4). A short random delay keeps a
			// whole fleet from pulling in the same instant.
			select {
			case <-ctx.Done():
				return
			case <-time.After(rand.N(250 * time.Millisecond)):
			}
		}
	}
}
