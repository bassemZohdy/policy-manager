package mirror

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/sign"
)

const (
	upstreamKey = "upstream-key-0123456789abcdef"
	regionKey   = "region-key-0123456789abcdef"
)

// fakeUpstream is a bundle endpoint a test steers: which bundle each
// instance gets, the signature, and whether it answers at all.
type fakeUpstream struct {
	mu        sync.Mutex
	stable    []byte
	forSome   map[string][]byte // by instance
	signature func(raw []byte) string
	down      bool
	asked     []http.Header
	decisions [][]byte
	srv       *httptest.Server
}

func newUpstream(t *testing.T) *fakeUpstream {
	u := &fakeUpstream{forSome: map[string][]byte{}, signature: func([]byte) string { return "" }}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+upstreamKey {
			http.Error(w, `{"error":{"code":"UNAUTHENTICATED"}}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case pathLatest:
			u.asked = append(u.asked, r.Header.Clone())
			raw := u.stable
			if other, ok := u.forSome[r.Header.Get(headerInstance)]; ok {
				raw = other
			}
			if raw == nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, `{"error":{"code":"NOT_FOUND","message":"nothing has been deployed to prod yet"}}`)
				return
			}
			etag := `"` + bundle.Hash(raw) + `"`
			w.Header().Set("ETag", etag)
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			if s := u.signature(raw); s != "" {
				w.Header().Set(sign.Header, s)
			}
			w.Header().Set("X-Bundle-Hash", bundle.Hash(raw))
			w.Write(raw)
		case pathDecisions:
			body, _ := io.ReadAll(r.Body)
			u.decisions = append(u.decisions, body)
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"accepted":1}`)
		default:
			http.NotFound(w, r) // no notification stream: the mirror polls
		}
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *fakeUpstream) set(f func()) { u.mu.Lock(); f(); u.mu.Unlock() }

func testBundle(t *testing.T, n int) []byte {
	t.Helper()
	raw, _, err := bundle.BuildSequenced("prod", int64(n), nil)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func start(t *testing.T, upstream string, env ...string) (*Runtime, string) {
	t.Helper()
	cfg, err := config.Load(config.Mirror, config.Source{Env: append([]string{
		"PM_MIRROR_UPSTREAM_URL=" + upstream, "PM_MIRROR_UPSTREAM_API_KEY=" + upstreamKey, "PM_MIRROR_UPSTREAM_INTERVAL=100ms", "PM_MIRROR_UPSTREAM_TIMEOUT=1s",
		"PM_MIRROR_INTERFACES_LISTEN=127.0.0.1:0", "PM_MIRROR_INTERFACES_API_KEY=" + regionKey, "PM_MIRROR_ENVIRONMENTS=prod", "PM_MIRROR_INTERFACES_EVENTS_KEEP_ALIVE=1s",
	}, env...)})
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(cfg, Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		m.Shutdown(ctx)
	})
	return m, "http://" + m.Addr()
}

func get(t *testing.T, url, key string, headers ...string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func ready(t *testing.T, base string) func() bool {
	return func() bool { resp, _ := get(t, base+"/readyz", ""); return resp.StatusCode == 200 }
}

// What a runtime gets while the upstream answers, and while it does not.
func TestPassThroughAndFallback(t *testing.T) {
	up := newUpstream(t)
	_, base := start(t, up.srv.URL)
	latest := base + pathLatest + "?environment=prod"

	// Nothing deployed: the runtime hears what the upstream says.
	resp, body := get(t, latest, regionKey)
	if resp.StatusCode != 404 || !strings.Contains(string(body), "nothing has been deployed") {
		t.Fatalf("nothing deployed: %d %s", resp.StatusCode, body)
	}
	if resp, _ := get(t, base+"/readyz", ""); resp.StatusCode != 503 {
		t.Errorf("a mirror without a bundle is not ready: %d", resp.StatusCode)
	}

	stable, canary := testBundle(t, 1), testBundle(t, 2)
	up.set(func() { up.stable = stable; up.forSome["canary-1"] = canary })
	eventually(t, "the mirror to have the stable bundle", ready(t, base))
	etag := func(raw []byte) string { return `"` + bundle.Hash(raw) + `"` }

	// What the runtime says about itself reaches the upstream, with the
	// mirror's key and not the runtime's.
	resp, body = get(t, latest, regionKey, headerInstance, "canary-1", "X-Verdict-Bundle", "sha256:old", "X-Other", "no")
	if resp.StatusCode != 200 || string(body) != string(canary) || resp.Header.Get("ETag") != etag(canary) || resp.Header.Get("X-Bundle-Hash") != bundle.Hash(canary) || resp.Header.Get(HeaderStale) != "" {
		t.Fatalf("the instance gets what the upstream chose for it: %d %v", resp.StatusCode, resp.Header)
	}
	up.set(func() {
		last := up.asked[len(up.asked)-1]
		if last.Get(headerInstance) != "canary-1" || last.Get("X-Verdict-Bundle") != "sha256:old" || last.Get("X-Other") != "" || last.Get("Authorization") != "Bearer "+upstreamKey {
			t.Errorf("what the upstream was asked: %v", last)
		}
	})
	if resp, body := get(t, latest, regionKey, headerInstance, "plain-1"); resp.StatusCode != 200 || string(body) != string(stable) {
		t.Fatalf("another instance gets the stable bundle: %d", resp.StatusCode)
	}
	if resp, body := get(t, latest, regionKey, headerInstance, "plain-1", "If-None-Match", etag(stable)); resp.StatusCode != 304 || len(body) != 0 || resp.Header.Get("ETag") != etag(stable) {
		t.Fatalf("not modified is passed on: %d", resp.StatusCode)
	}

	up.set(func() { up.down = true })
	for name, c := range map[string]struct {
		instance, have string
		status         int
		want           []byte
	}{
		"an instance that lost its bundle gets it again":     {"canary-1", "", 200, canary},
		"an instance that has its bundle keeps it":           {"canary-1", etag(canary), 304, nil},
		"an instance on another bundle gets its own back":    {"canary-1", etag(stable), 200, canary},
		"an unknown instance that has a bundle keeps it":     {"unknown-1", `"sha256:whatever"`, 304, nil},
		"an unknown instance with nothing gets the stable":   {"unknown-2", "", 200, stable},
		"a request without an instance gets the stable":      {"", "", 200, stable},
		"an instance last told it was current keeps current": {"plain-1", "", 200, stable},
	} {
		resp, body := get(t, latest, regionKey, headerInstance, c.instance, "If-None-Match", c.have)
		if resp.StatusCode != c.status || resp.Header.Get(HeaderStale) != "stale" || (c.want != nil && string(body) != string(c.want)) {
			t.Errorf("%s: %d, stale %q", name, resp.StatusCode, resp.Header.Get(HeaderStale))
		}
	}
	if resp, body := get(t, base+"/readyz", ""); resp.StatusCode != 200 || !strings.Contains(string(body), `"unreachable"`) || strings.Contains(string(body), up.srv.URL) {
		t.Errorf("readyz while the upstream is away: %d %s", resp.StatusCode, body)
	}

	// Back again: the answers are the upstream's.
	up.set(func() { up.down = false; delete(up.forSome, "canary-1") })
	if resp, body := get(t, latest, regionKey, headerInstance, "canary-1", "If-None-Match", etag(canary)); resp.StatusCode != 200 || string(body) != string(stable) || resp.Header.Get(HeaderStale) != "" {
		t.Errorf("after the rollback upstream the instance gets the stable bundle: %d", resp.StatusCode)
	}
}

// With trusted keys the mirror keeps only what is signed, and keeps
// serving the last good bundle when the upstream sends something else.
func TestKeepsOnlyWhatIsSigned(t *testing.T) {
	private, public, _ := sign.GenerateKey()
	signer, _ := sign.ParsePrivateKey(private)
	up := newUpstream(t)
	good, bad := testBundle(t, 1), testBundle(t, 2)
	up.set(func() { up.stable = good; up.signature = signer.Sign })
	dir := t.TempDir()
	_, base := start(t, up.srv.URL, "PM_MIRROR_UPSTREAM_TRUSTED_KEYS="+public, "PM_MIRROR_CACHE_DIR="+dir)
	latest := base + pathLatest + "?environment=prod"
	eventually(t, "the signed bundle", ready(t, base))
	resp, body := get(t, latest, regionKey)
	if resp.StatusCode != 200 || string(body) != string(good) || resp.Header.Get(sign.Header) != signer.Sign(good) {
		t.Fatalf("the signature is handed on: %d %v", resp.StatusCode, resp.Header)
	}

	// The upstream starts sending a bundle with the signature of another.
	up.set(func() { up.stable = bad; up.signature = func([]byte) string { return signer.Sign(good) } })
	time.Sleep(300 * time.Millisecond)
	resp, body = get(t, latest, regionKey)
	if resp.StatusCode != 200 || string(body) != string(good) || resp.Header.Get(HeaderStale) != "stale" {
		t.Fatalf("the mirror serves the last bundle it accepted: %d stale %q", resp.StatusCode, resp.Header.Get(HeaderStale))
	}

	// A second mirror starts from the directory while the upstream is
	// away, and does not use a file that was changed.
	up.set(func() { up.down = true })
	_, second := start(t, up.srv.URL, "PM_MIRROR_UPSTREAM_TRUSTED_KEYS="+public, "PM_MIRROR_CACHE_DIR="+dir)
	if resp, body := get(t, second+pathLatest+"?environment=prod", regionKey); resp.StatusCode != 200 || string(body) != string(good) || resp.Header.Get(sign.Header) != signer.Sign(good) {
		t.Fatalf("the saved bundle after a restart: %d", resp.StatusCode)
	}
	other := t.TempDir()
	mustWrite(t, other+"/prod.bundle.tar.gz", bad)
	mustWrite(t, other+"/prod.bundle.tar.gz.sig", []byte(signer.Sign(good)))
	_, third := start(t, up.srv.URL, "PM_MIRROR_UPSTREAM_TRUSTED_KEYS="+public, "PM_MIRROR_CACHE_DIR="+other)
	if resp, _ := get(t, third+pathLatest+"?environment=prod", regionKey); resp.StatusCode != 503 {
		t.Fatalf("a saved bundle with a wrong signature is not served: %d", resp.StatusCode)
	}
}

func mustWrite(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := writeFileAtomic(name, data); err != nil {
		t.Fatal(err)
	}
}

// Without a stream upstream the mirror finds a change at its poll and
// tells the runtimes that listen. Streams are limited.
func TestEventsAndDecisions(t *testing.T) {
	up := newUpstream(t)
	first, second := testBundle(t, 1), testBundle(t, 2)
	up.set(func() { up.stable = first })
	_, base := start(t, up.srv.URL, "PM_MIRROR_INTERFACES_EVENTS_MAX_STREAMS=1")
	eventually(t, "the first bundle", ready(t, base))

	req, _ := http.NewRequest("GET", base+pathEvents+"?environment=prod", nil)
	req.Header.Set("Authorization", "Bearer "+regionKey)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil || resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream: %v %v", resp, err)
	}
	defer resp.Body.Close()
	hashes := make(chan string, 8)
	var keepAlives atomic.Int64
	go func() {
		lines := bufio.NewScanner(resp.Body)
		for lines.Scan() {
			line := lines.Text()
			if strings.HasPrefix(line, ": keep-alive") {
				keepAlives.Add(1)
			}
			if strings.HasPrefix(line, "data:") {
				var msg struct{ Environment, Hash string }
				json.Unmarshal([]byte(line[5:]), &msg)
				hashes <- msg.Environment + " " + msg.Hash
			}
		}
	}()
	expect := func(raw []byte) {
		t.Helper()
		select {
		case got := <-hashes:
			if got != "prod "+bundle.Hash(raw) {
				t.Fatalf("event: %s", got)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("no event")
		}
	}
	expect(first) // what there is, on connect
	if resp, body := get(t, base+pathEvents+"?environment=prod", regionKey); resp.StatusCode != 503 || !strings.Contains(string(body), "OVERLOADED") || resp.Header.Get("Retry-After") == "" {
		t.Errorf("one stream more than the limit: %d %s", resp.StatusCode, body)
	}
	up.set(func() { up.stable = second })
	expect(second)
	eventually(t, "a keep-alive", func() bool { return keepAlives.Load() > 0 })

	// Decision records are passed on with the mirror's key, and an
	// upstream that is away is an error the runtime retries on.
	post := func(key string) (*http.Response, string) {
		req, _ := http.NewRequest("POST", base+pathDecisions+"?environment=prod", strings.NewReader(`{"records":[{"id":"a-1"}]}`))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set(headerInstance, "verdict-7")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, string(body)
	}
	if resp, body := post(regionKey); resp.StatusCode != 200 || body != `{"accepted":1}` {
		t.Fatalf("forwarded: %d %s", resp.StatusCode, body)
	}
	up.set(func() {
		if len(up.decisions) != 1 || string(up.decisions[0]) != `{"records":[{"id":"a-1"}]}` {
			t.Errorf("what the upstream got: %q", up.decisions)
		}
	})
	if resp, _ := post("wrong-key-0123456789abcdef"); resp.StatusCode != 401 {
		t.Errorf("a wrong key: %d", resp.StatusCode)
	}
	up.set(func() { up.down = true })
	if resp, body := post(regionKey); resp.StatusCode != 502 {
		t.Errorf("upstream away: %d %s", resp.StatusCode, body)
	}
}

// Keys per environment, and what New refuses.
func TestKeysAndConfiguration(t *testing.T) {
	up := newUpstream(t)
	up.set(func() { up.stable = testBundle(t, 1) })
	prodKey, stagingKey := "prod-key-0123456789abcdef", "staging-key-0123456789abcd"
	_, base := start(t, up.srv.URL, "PM_MIRROR_ENVIRONMENTS=prod,staging", "PM_MIRROR_INTERFACES_API_KEY=",
		"PM_MIRROR_INTERFACES_ENVIRONMENT_KEYS=prod="+prodKey+",staging="+stagingKey)
	for name, c := range map[string]struct {
		environment, key string
		status           int
	}{
		"its own key":                         {"prod", prodKey, 200},
		"the key of another environment":      {"prod", stagingKey, 401},
		"no key":                              {"prod", "", 401},
		"an unknown environment, with a key":  {"dev", prodKey, 404},
		"an unknown environment, without one": {"dev", "", 401},
	} {
		if resp, body := get(t, base+pathLatest+"?environment="+c.environment, c.key); resp.StatusCode != c.status {
			t.Errorf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
	for name, env := range map[string][]string{
		"a key for an environment the mirror does not serve": {"PM_MIRROR_INTERFACES_ENVIRONMENT_KEYS=dev=" + prodKey},
		"a short environment key":                            {"PM_MIRROR_INTERFACES_ENVIRONMENT_KEYS=prod=short"},
		"an environment without any key":                     {"PM_MIRROR_ENVIRONMENTS=prod,staging", "PM_MIRROR_INTERFACES_API_KEY=", "PM_MIRROR_INTERFACES_ENVIRONMENT_KEYS=prod=" + prodKey},
		"trusted keys that are not keys":                     {"PM_MIRROR_UPSTREAM_TRUSTED_KEYS=nonsense"},
	} {
		cfg, err := config.Load(config.Mirror, config.Source{Env: append([]string{"PM_MIRROR_UPSTREAM_URL=" + up.srv.URL, "PM_MIRROR_ENVIRONMENTS=prod", "PM_MIRROR_INTERFACES_API_KEY=" + regionKey}, env...)})
		if err != nil {
			t.Errorf("%s: the configuration itself is valid: %v", name, err)
			continue
		}
		if _, err := New(cfg, Options{Log: io.Discard}); err == nil {
			t.Errorf("%s: New must refuse", name)
		}
	}
}

// The mirror keeps a bounded number of bundles and never forgets the
// stable one.
func TestKeepIsBounded(t *testing.T) {
	e := &environment{bundles: map[string]*kept{}}
	stable := &kept{hash: "stable"}
	e.stable = e.keepBundle(stable, 3)
	for i := 0; i < 10; i++ {
		e.keepBundle(&kept{hash: fmt.Sprint("b", i)}, 3)
	}
	if len(e.bundles) != 3 || e.bundles["stable"] == nil || e.bundles["b9"] == nil || e.bundles["b8"] == nil || len(e.order) != 3 {
		t.Errorf("kept: %v", e.order)
	}
	e.byInstance = map[string]string{}
	for i := 0; i < maxInstances+50; i++ {
		e.gave(fmt.Sprint("i", i), "stable")
	}
	if len(e.byInstance) != maxInstances {
		t.Errorf("instances remembered: %d", len(e.byInstance))
	}
}
