package studio

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/spec"
)

const bundleKey = "bundle-key-0123456789abcdef"

const hashA, hashB = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

// The fleet part of the store port, on every adapter.
func TestFleetStoreContract(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		ctx := context.Background()
		t0 := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
		for _, r := range []RuntimeStatus{
			{ID: "b", Environment: "prod", Bundle: hashA, PollSeconds: 10, LastSeen: t0, StartedAt: t0.Add(-time.Hour), Push: "connected"},
			{ID: "a", Environment: "dev", LastSeen: t0.Add(time.Minute)},
			{ID: "b", Environment: "prod", Bundle: hashB, LastError: "boom", PollSeconds: 20, LastSeen: t0.Add(2 * time.Minute)},
		} {
			if err := s.ReportRuntime(ctx, r); err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.Runtimes(ctx)
		if err != nil || len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
			t.Fatalf("runtimes: %+v %v", got, err)
		}
		if b := got[1]; b.Bundle != hashB || b.LastError != "boom" || b.PollSeconds != 20 || !b.LastSeen.Equal(t0.Add(2*time.Minute)) || b.Push != "" || !b.StartedAt.IsZero() {
			t.Errorf("a report replaces the one before it completely: %+v", b)
		}
		if a := got[0]; !a.StartedAt.IsZero() || a.Bundle != "" {
			t.Errorf("an instance with no bundle and no start time: %+v", a)
		}
		if err := s.ForgetRuntimes(ctx, t0.Add(90*time.Second)); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Runtimes(ctx); len(got) != 1 || got[0].ID != "b" {
			t.Errorf("after forgetting: %+v", got)
		}
		// The number of instances is bounded. A full fleet gives up its
		// oldest record, so invented instances cannot keep a real one out.
		for i := 0; i < MaxRuntimes+5; i++ {
			if err := s.ReportRuntime(ctx, RuntimeStatus{ID: fmt.Sprintf("n%05d", i), Environment: "dev", LastSeen: t0.Add(3*time.Minute + time.Duration(i)*time.Millisecond)}); err != nil {
				t.Fatal(err)
			}
		}
		got, _ = s.Runtimes(ctx)
		if len(got) != MaxRuntimes {
			t.Errorf("%d instances are kept, the bound is %d", len(got), MaxRuntimes)
		}
		if got[0].ID != "n00005" {
			t.Errorf("the oldest records go first: the first one kept is %s", got[0].ID)
		}
		s.ReportRuntime(ctx, RuntimeStatus{ID: "n00010", Environment: "prod", Bundle: hashA, LastSeen: t0.Add(4 * time.Minute)})
		if got, _ = s.Runtimes(ctx); len(got) != MaxRuntimes || got[5].ID != "n00010" || got[5].Bundle != hashA {
			t.Errorf("a known instance reports in place when the fleet is full: %d records, %+v", len(got), got[5])
		}
		s.ReportRuntime(ctx, RuntimeStatus{ID: "b", Environment: "prod", Bundle: hashA, LastSeen: t0.Add(5 * time.Minute)})
		if got, _ = s.Runtimes(ctx); len(got) != MaxRuntimes || got[0].ID != "b" || got[1].ID != "n00006" {
			t.Errorf("a new instance is taken in when the fleet is full: %d records, first %s then %s", len(got), got[0].ID, got[1].ID)
		}
		s.ForgetRuntimes(ctx, t0.Add(time.Hour))
	})
}

// FR-2.12: the fleet view, from what runtimes say with their bundle
// requests.
func TestFleetView(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "PM_STUDIO_ENVIRONMENTS=dev,prod", "PM_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey)
		id := publishExample(t, c, "guardrail-agent-tool.yaml")
		bc := client{t: t, h: c.h, token: bundleKey}
		dev := bundleOf(t, bc, "dev").hash
		poll := func(env string, headers ...string) int {
			b := client{t: t, h: c.h, token: bundleKey}
			s, _, _, _ := b.do("GET", "/v1/bundles/latest?environment="+env, nil, headers...)
			return s
		}
		list := func() map[string]map[string]any {
			s, m, _, raw := c.do("GET", "/v1/runtimes", nil)
			if s != 200 {
				t.Fatalf("runtimes: %d %s", s, raw)
			}
			conforms(t, "the fleet view", api+"RuntimeList", raw)
			out := map[string]map[string]any{}
			for _, r := range m["runtimes"].([]any) {
				out[r.(map[string]any)["id"].(string)] = r.(map[string]any)
			}
			return out
		}
		if got := list(); len(got) != 0 {
			t.Fatalf("no runtime has asked yet: %v", got)
		}

		// One instance per state. The test clock moves a second with
		// every reading, so "lately" holds for all of them.
		poll("dev", HeaderInstance, "current", HeaderBundle, dev, HeaderInterval, "600", HeaderPush, "connected", HeaderStarted, "2026-12-11T08:00:00Z")
		poll("dev", HeaderInstance, "old-bundle", HeaderBundle, hashA, HeaderInterval, "600")
		poll("dev", HeaderInstance, "broken", HeaderBundle, dev, HeaderInterval, "600", HeaderError, "the bundle is not signed\r\nby a trusted key "+strings.Repeat("x", 400))
		// prod has no bundle yet: the instance is known all the same.
		if s := poll("prod", HeaderInstance, "waiting", HeaderInterval, "600"); s != 404 {
			t.Fatalf("prod has no bundle: %d", s)
		}
		// Reports that are not well formed are dropped or cleaned.
		poll("dev", HeaderInstance, "bad id!", HeaderBundle, dev)
		poll("dev", HeaderInstance, "odd", HeaderBundle, "not-a-hash", HeaderInterval, "-5", HeaderPush, "maybe", HeaderStarted, "yesterday")
		// A request without the instance header reports nothing, and one
		// without the key is refused before anything is recorded.
		poll("dev")
		(client{t: t, h: c.h}).do("GET", "/v1/bundles/latest?environment=dev", nil, HeaderInstance, "intruder")

		got := list()
		if len(got) != 5 {
			t.Fatalf("instances: %v", got)
		}
		for name, want := range map[string]string{"current": RuntimeHealthy, "old-bundle": RuntimeBehind, "broken": RuntimeFailing, "waiting": RuntimeHealthy, "odd": RuntimeBehind} {
			if got[name]["status"] != want {
				t.Errorf("%s is %v, want %s: %v", name, got[name]["status"], want, got[name])
			}
		}
		cur := got["current"]
		if cur["environment"] != "dev" || cur["bundle"] != dev || cur["expectedBundle"] != dev || cur["push"] != "connected" || cur["startedAt"] != "2026-12-11T08:00:00Z" || cur["pollSeconds"] != float64(600) {
			t.Errorf("current: %v", cur)
		}
		if e := got["broken"]["lastError"].(string); strings.ContainsAny(e, "\r\n") || len([]rune(e)) > maxErrorChars+1 || !strings.HasPrefix(e, "the bundle is not signed") {
			t.Errorf("the reported error is bounded and one line: %q", e)
		}
		odd := got["odd"]
		if odd["bundle"] != nil || odd["push"] != nil || odd["startedAt"] != nil || odd["pollSeconds"] != nil {
			t.Errorf("values that are not well formed are left out: %v", odd)
		}
		if w := got["waiting"]; w["environment"] != "prod" || w["expectedBundle"] != nil {
			t.Errorf("waiting: %v", w)
		}

		// A promotion changes what prod expects; a publish what dev does.
		c.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": 1, "environment": "prod"})
		change(t, c, id, "second")
		got = list()
		if got["current"]["status"] != RuntimeBehind || got["waiting"]["status"] != RuntimeBehind {
			t.Errorf("after a publish and a promotion: current %v, waiting %v", got["current"]["status"], got["waiting"]["status"])
		}

		// An instance with a short interval that stops asking is silent,
		// and after a day it is forgotten.
		poll("dev", HeaderInstance, "gone", HeaderBundle, bundleOf(t, bc, "dev").hash, HeaderInterval, "5")
		if got := list(); got["gone"]["status"] != RuntimeHealthy {
			t.Fatalf("gone, just seen: %v", got["gone"])
		}
		for i := 0; i < 40; i++ {
			c.do("GET", "/v1/runtimes", nil) // each reading moves the test clock
		}
		if got := list(); got["gone"]["status"] != RuntimeSilent || got["current"]["status"] != RuntimeBehind {
			t.Errorf("after 40 seconds: gone %v, current %v", got["gone"]["status"], got["current"]["status"])
		}

		// The fleet view needs the read permission like the rest of the API.
		if s, _, _, _ := (client{t: t, h: c.h}).do("GET", "/v1/runtimes", nil); s != 401 {
			t.Errorf("the fleet view without credentials: %d", s)
		}
	})
}

func TestFleetForgetsAfterADay(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	s := &Service{Store: NewMemoryStore(), Now: func() time.Time { return now }}
	s.RecordRuntime(context.Background(), RuntimeStatus{ID: "v1", Environment: "default"})
	now = now.Add(23 * time.Hour)
	if got, _ := s.ListRuntimes(context.Background()); len(got) != 1 || got[0].Status != RuntimeSilent {
		t.Fatalf("after 23 hours: %+v", got)
	}
	now = now.Add(2 * time.Hour)
	if got, _ := s.ListRuntimes(context.Background()); len(got) != 0 {
		t.Fatalf("after 25 hours: %+v", got)
	}
}

// sse reads a notification stream.
type sse struct {
	t      *testing.T
	resp   *http.Response
	events chan map[string]string
	mu     sync.Mutex
	other  []string // comment lines
}

func openStream(t *testing.T, rt *Runtime, query, key string) (*sse, int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", "http://"+rt.Addr()+"/v1/bundles/events"+query, nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var m map[string]any
		json.Unmarshal(body, &m)
		return nil, resp.StatusCode, code(m)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("content type %q", ct)
	}
	s := &sse{t: t, resp: resp, events: make(chan map[string]string, 16)}
	t.Cleanup(func() { resp.Body.Close() })
	go func() {
		defer close(s.events)
		lines := bufio.NewScanner(resp.Body)
		event := ""
		for lines.Scan() {
			line := lines.Text()
			switch {
			case strings.HasPrefix(line, ":"):
				s.mu.Lock()
				s.other = append(s.other, line)
				s.mu.Unlock()
			case strings.HasPrefix(line, "event: "):
				event = line[len("event: "):]
			case strings.HasPrefix(line, "data: "):
				m := map[string]string{}
				json.Unmarshal([]byte(line[len("data: "):]), &m)
				m["event"] = event
				s.events <- m
			}
		}
	}()
	return s, 200, ""
}

func (s *sse) next(what string) map[string]string {
	s.t.Helper()
	select {
	case e, ok := <-s.events:
		if !ok {
			s.t.Fatalf("%s: the stream ended", what)
		}
		return e
	case <-time.After(5 * time.Second):
		s.t.Fatalf("%s: no event within 5 s", what)
	}
	return nil
}

func (s *sse) none(what string) {
	s.t.Helper()
	select {
	case e, ok := <-s.events:
		if ok {
			s.t.Fatalf("%s: unexpected event %v", what, e)
		}
	case <-time.After(300 * time.Millisecond):
	}
}

func (s *sse) comments() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.other) }

func startStudio(t *testing.T, store Store, env ...string) (*Runtime, client) {
	t.Helper()
	rt, c := newStudio(t, store, env...)
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rt.Shutdown(ctx)
	})
	return rt, c
}

// FR-3.4, FR-8.13: the notification stream says which bundle an
// environment has now, and nothing else.
func TestBundleNotificationStream(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		push := []string{"PM_STUDIO_DISTRIBUTION_PUSH_SSE_ENABLED=true", "PM_STUDIO_DISTRIBUTION_PUSH_SSE_KEEP_ALIVE=1s",
			"PM_STUDIO_ENVIRONMENTS=dev,prod", "PM_STUDIO_INTERFACES_BUNDLES_API_KEY=" + bundleKey, "PM_STUDIO_INTERFACES_REQUEST_TIMEOUT=1s"}
		rt, c := startStudio(t, store, push...)

		// The same switch, key and environment rules as the bundle endpoint.
		for name, tc := range map[string]struct {
			query, key string
			status     int
			code       string
		}{
			"no key":              {"?environment=dev", "", 401, "UNAUTHENTICATED"},
			"wrong key":           {"?environment=dev", testToken, 401, "UNAUTHENTICATED"},
			"no environment":      {"", bundleKey, 400, "MALFORMED_REQUEST"},
			"unknown environment": {"?environment=qa", bundleKey, 404, "NOT_FOUND"},
		} {
			if _, s, code := openStream(t, rt, tc.query, tc.key); s != tc.status || code != tc.code {
				t.Errorf("%s: %d %s", name, s, code)
			}
		}

		dev, _, _ := openStream(t, rt, "?environment=dev", bundleKey)
		prod, _, _ := openStream(t, rt, "?environment=prod", bundleKey)
		dev.none("nothing is published")

		id := publishExample(t, c, "guardrail-agent-tool.yaml")
		v1 := bundleOf(t, client{t: t, h: c.h, token: bundleKey}, "dev").hash
		if e := dev.next("the first publish"); e["event"] != "bundle" || e["environment"] != "dev" || e["hash"] != v1 || len(e) != 3 {
			t.Fatalf("the event of the first publish: %v", e)
		}
		prod.none("a publish reaches dev only")

		// A stream opened later starts with the current bundle, so a
		// runtime that was away misses nothing.
		late, _, _ := openStream(t, rt, "?environment=dev", bundleKey)
		if e := late.next("the current bundle on a new stream"); e["hash"] != v1 {
			t.Fatalf("a new stream starts with %v", e)
		}

		c.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": 1, "environment": "prod"})
		p1 := bundleOf(t, client{t: t, h: c.h, token: bundleKey}, "prod").hash
		if e := prod.next("the promotion"); e["environment"] != "prod" || e["hash"] != p1 {
			t.Fatalf("the event of the promotion: %v", e)
		}
		dev.none("a promotion to prod leaves dev alone")
		late.none("a promotion to prod leaves dev alone")

		// A change made through another Studio instance on the same
		// Registry is found by looking at the store.
		_, other := newStudio(t, store, "PM_STUDIO_ENVIRONMENTS=dev,prod")
		change(t, other, id, "published through the other instance")
		v2 := bundleOf(t, client{t: t, h: c.h, token: bundleKey}, "dev").hash
		if e := dev.next("a publish through another instance"); e["hash"] != v2 || v2 == v1 {
			t.Fatalf("the event of the other instance's publish: %v", e)
		}
		if e := late.next("a publish through another instance"); e["hash"] != v2 {
			t.Fatalf("the second stream: %v", e)
		}
		dev.none("each bundle is announced once")

		// Keep-alives pass while nothing happens, and the stream outlives
		// the request timeout of one second.
		time.Sleep(2500 * time.Millisecond)
		if dev.comments() < 2 {
			t.Errorf("keep-alive comments on an idle stream: %d", dev.comments())
		}
		change(t, c, id, "after the request timeout")
		if e := dev.next("a publish after the request timeout"); e["environment"] != "dev" {
			t.Fatalf("the stream after the request timeout: %v", e)
		}
		if got := rt.push.Streams(); got != 3 {
			t.Errorf("open streams: %d", got)
		}

		// Shutdown ends the streams and does not wait for them.
		began := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := rt.Shutdown(ctx); err != nil || time.Since(began) > 2*time.Second {
			t.Errorf("shutdown with open streams: %v after %s", err, time.Since(began))
		}
		if _, ok := <-dev.events; ok {
			t.Error("the stream is still open after shutdown")
		}
	})
}

// A limit on open streams: one more is refused, and a closed stream frees
// its place. Without it, anyone who may open a stream could hold as many
// connections and goroutines as they like.
func TestNotificationStreamLimit(t *testing.T) {
	rt, _ := startStudio(t, NewMemoryStore(), "PM_STUDIO_DISTRIBUTION_PUSH_SSE_ENABLED=true", "PM_STUDIO_DISTRIBUTION_PUSH_SSE_MAX_STREAMS=2")
	first, _, _ := openStream(t, rt, "", "")
	if _, s, _ := openStream(t, rt, "", ""); s != 200 {
		t.Fatalf("the second stream: %d", s)
	}
	req, _ := http.NewRequest("GET", "http://"+rt.Addr()+"/v1/bundles/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var m map[string]any
	json.Unmarshal(body, &m)
	if resp.StatusCode != 503 || code(m) != "OVERLOADED" || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("the third stream: %d %s", resp.StatusCode, body)
	}
	conforms(t, "stream refusal", spec.ErrorSchema, body)
	first.resp.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if s, status, _ := openStream(t, rt, "", ""); status == 200 {
			_ = s
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("closing a stream must free its place")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestBundleNotificationIsOffByDefault(t *testing.T) {
	rt, _ := startStudio(t, NewMemoryStore())
	if _, s, code := openStream(t, rt, "", ""); s != 404 || code != "ENDPOINT_DISABLED" {
		t.Errorf("the stream without the switch: %d %s", s, code)
	}
	off, _ := startStudio(t, NewMemoryStore(), "PM_STUDIO_INTERFACES_BUNDLES_ENABLED=false")
	if _, s, code := openStream(t, off, "", ""); s != 404 || code != "ENDPOINT_DISABLED" {
		t.Errorf("the stream with the bundle endpoint off: %d %s", s, code)
	}
}
