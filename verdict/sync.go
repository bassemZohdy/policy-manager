package verdict

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/bassemZohdy/policy-manager/core/bundle"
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
}

// ErrNoBundle means the source has no bundle yet.
var ErrNoBundle = errors.New("no bundle has been published yet")

// HTTPSource pulls from the Studio bundle endpoint (spec/studio-api.openapi.yaml).
type HTTPSource struct {
	URL      string
	APIKey   string
	MaxBytes int64
	Client   *http.Client
}

func (s *HTTPSource) Fetch(ctx context.Context, etag string) (Fetched, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
	if err != nil {
		return Fetched{}, err
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if s.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.APIKey)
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
		return Fetched{Raw: raw, ETag: resp.Header.Get("ETag"), Hash: resp.Header.Get("X-Bundle-Hash")}, nil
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
	err error
}

// Set makes raw the current bundle. nil means nothing is published.
func (m *MemorySource) Set(raw []byte) { m.mu.Lock(); m.raw, m.err = raw, nil; m.mu.Unlock() }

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
	return Fetched{Raw: m.raw, ETag: tag}, nil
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
	loaded, err := bundle.Load(f.Raw, r.engines, r.loadOptions)
	if err != nil {
		return "rejected", err
	}
	prev := r.svc.Swap(loaded)
	r.sync.mu.Lock()
	r.sync.etag = f.ETag
	if r.sync.etag == "" {
		r.sync.etag = `"` + hash + `"`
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
	r.log.Info("bundle activated", "bundle", loaded.Hash, "previous", from, "policies", loaded.Count(), "environment", loaded.Environment)
	return "updated", nil
}

func (r *Runtime) syncLoop(ctx context.Context) {
	defer close(r.syncDone)
	t := time.NewTicker(r.syncInterval)
	defer t.Stop()
	for {
		r.SyncOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
