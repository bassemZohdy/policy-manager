package verdict

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// decisionStore is a stand-in for Studio's decision endpoint.
type decisionStore struct {
	mu       sync.Mutex
	records  []map[string]any
	requests []*http.Request
	answer   func(n int) int // the status for the nth request, from 1; nil answers 200
	n        int
	srv      *httptest.Server
}

func newDecisionStore(t *testing.T) *decisionStore {
	d := &decisionStore{}
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Records []map[string]any `json:"records"`
		}
		body, _ := io.ReadAll(r.Body)
		d.mu.Lock()
		d.n++
		status := 200
		if d.answer != nil {
			status = d.answer(d.n)
		}
		if status == 200 {
			if err := json.Unmarshal(body, &in); err != nil {
				status = 400
			}
			d.records = append(d.records, in.Records...)
			d.requests = append(d.requests, r)
		}
		d.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(d.srv.Close)
	return d
}

func (d *decisionStore) wait(t *testing.T, n int) []map[string]any {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		d.mu.Lock()
		got := append([]map[string]any(nil), d.records...)
		d.mu.Unlock()
		if len(got) >= n {
			if len(got) != n {
				t.Fatalf("the store holds %d records, want %d", len(got), n)
			}
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d records in the store", n)
	return nil
}

func decideN(t *testing.T, rt *Runtime, n int) {
	t.Helper()
	url := "http://" + rt.Addr(InterfaceHTTP) + "/v1/decide"
	for i := 0; i < n; i++ {
		if s, m, _ := httpDo(t, "POST", url, "", map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}}); s != 200 || m["outcome"] != "DENY" {
			t.Fatalf("decide: %d %v", s, m)
		}
	}
}

// FR-5.4, ADR-026: with shipping on, every decision record reaches the
// store as well as the local sink, in batches, with the key and the
// environment of the bundle endpoint.
func TestDecisionRecordsAreShipped(t *testing.T) {
	store := newDecisionStore(t)
	rt, src, sink := start(t, "PM_VERDICT_DECISION_LOG_SHIP_ENABLED=true", "PM_VERDICT_DECISION_LOG_SHIP_URL="+store.srv.URL+"/v1/decisions",
		"PM_VERDICT_DECISION_LOG_SHIP_INTERVAL=100ms", "PM_VERDICT_DECISION_LOG_SHIP_BATCH_SIZE=4",
		"PM_VERDICT_SYNC_API_KEY="+testKey, "PM_VERDICT_SYNC_ENVIRONMENT=test", "PM_VERDICT_SYNC_REPORT_INSTANCE_ID=verdict-test")
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	if _, err := rt.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	decideN(t, rt, 10)
	got := store.wait(t, 10)
	local := exactRecords(t, sink, 10)
	ids := map[string]bool{}
	for i, r := range got {
		id, _ := r["id"].(string)
		if id == "" || ids[id] || id != local[i].ID {
			t.Fatalf("record %d: id %q, locally %q, seen before: %v", i, id, local[i].ID, ids[id])
		}
		ids[id] = true
		out := r["output"].(map[string]any)
		if r["policy"] != "agent-tool-guardrail" || out["outcome"] != "DENY" || len(out["trace"].(map[string]any)["evaluated"].([]any)) == 0 || r["input"].(map[string]any)["tool"] != "send_email" {
			t.Fatalf("record %d is not the whole decision record: %v", i, r)
		}
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.requests) < 3 {
		t.Errorf("10 records in batches of 4 take at least 3 requests, got %d", len(store.requests))
	}
	for _, r := range store.requests {
		if r.Header.Get("Authorization") != "Bearer "+testKey || r.URL.Query().Get("environment") != "test" || r.Header.Get(HeaderShipInstance) != "verdict-test" || r.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("request: %v %v", r.URL, r.Header)
		}
	}
	if _, text := mgmtRaw(t, rt, "/metrics"); !strings.Contains(text, "verdict_decision_shipped_total 10") {
		t.Errorf("the shipped records must be counted:\n%s", text)
	}
}

// The address of the store follows from the bundle URL of a Studio.
func TestShipURLFollowsTheBundleURL(t *testing.T) {
	store := newDecisionStore(t)
	rt, src, _ := start(t, "PM_VERDICT_SYNC_URL="+store.srv.URL+"/v1/bundles/latest", "PM_VERDICT_DECISION_LOG_SHIP_ENABLED=true", "PM_VERDICT_DECISION_LOG_SHIP_INTERVAL=100ms")
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	if _, err := rt.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	decideN(t, rt, 1)
	store.wait(t, 1)
	store.mu.Lock()
	defer store.mu.Unlock()
	if p := store.requests[0].URL.Path; p != "/v1/decisions" {
		t.Fatalf("shipped to %s", p)
	}
}

// A store that does not answer costs records, counted, and never a
// decision nor the local log.
func TestAStoreThatHangsNeverBlocksADecision(t *testing.T) {
	release := make(chan struct{})
	var asked atomic.Int32
	hung := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1); <-release }))
	defer hung.Close()
	defer close(release)
	rt, src, sink := start(t, "PM_VERDICT_DECISION_LOG_SHIP_ENABLED=true", "PM_VERDICT_DECISION_LOG_SHIP_URL="+hung.URL+"/v1/decisions",
		"PM_VERDICT_DECISION_LOG_SHIP_INTERVAL=100ms", "PM_VERDICT_DECISION_LOG_SHIP_BATCH_SIZE=1", "PM_VERDICT_SYNC_TIMEOUT=30s")
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	if _, err := rt.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	decideN(t, rt, 50)
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("50 decisions took %v while the store hung", took)
	}
	exactRecords(t, sink, 50)
	if asked.Load() == 0 {
		t.Fatal("the store was never asked")
	}

	// The buffer is bounded: what does not fit is dropped and counted.
	m := newMetrics()
	s, err := newShipper(hung.URL, "", "", "x", &http.Client{Timeout: 30 * time.Second}, 1, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)), m)
	if err != nil {
		t.Fatal(err)
	}
	began = time.Now()
	for i := 0; i < shipBuffer+500; i++ {
		s.Write(Record{ID: "r", Policy: "p"})
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("writing to a shipper whose store hangs took %v", took)
	}
	if dropped := m.counter("verdict_decision_ship_dropped_total", labels("reason", "buffer-full")); dropped < 400 || dropped > 500 {
		t.Fatalf("%v records dropped, want what did not fit the buffer", dropped)
	}
}

// A store that is away for a moment gets the batch at the next attempt;
// one that refuses a batch as malformed does not get it again.
func TestShippingRetriesAndGivesUp(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	t.Run("away, then back", func(t *testing.T) {
		store := newDecisionStore(t)
		store.answer = func(n int) int {
			if n == 1 {
				return 503
			}
			return 200
		}
		m := newMetrics()
		s, err := newShipper(store.srv.URL, "", "", "x", &http.Client{Timeout: time.Second}, 10, 50*time.Millisecond, quiet, m)
		if err != nil {
			t.Fatal(err)
		}
		defer s.close()
		s.Write(Record{ID: "r-1", Policy: "p"})
		store.wait(t, 1)
		if m.counter("verdict_decision_ship_failures_total", "") != 1 {
			t.Errorf("one attempt failed")
		}
	})
	t.Run("refused", func(t *testing.T) {
		store := newDecisionStore(t)
		store.answer = func(n int) int {
			if n == 1 {
				return 400
			}
			return 200
		}
		m := newMetrics()
		s, err := newShipper(store.srv.URL, "", "", "x", &http.Client{Timeout: time.Second}, 1, 50*time.Millisecond, quiet, m)
		if err != nil {
			t.Fatal(err)
		}
		s.Write(Record{ID: "r-1", Policy: "p"})
		s.Write(Record{ID: "r-2", Policy: "p"})
		got := store.wait(t, 1)
		if got[0]["id"] != "r-2" || m.counter("verdict_decision_ship_dropped_total", labels("reason", "refused")) != 1 {
			t.Fatalf("the refused record must be dropped and the next one sent: %v", got)
		}
		s.close()
	})
	t.Run("shutdown sends what is buffered", func(t *testing.T) {
		store := newDecisionStore(t)
		s, err := newShipper(store.srv.URL, "", "", "x", &http.Client{Timeout: time.Second}, 100, time.Hour, quiet, newMetrics())
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 250; i++ {
			s.Write(Record{ID: "r", Policy: "p"})
		}
		s.close()
		store.wait(t, 250)
	})
}
