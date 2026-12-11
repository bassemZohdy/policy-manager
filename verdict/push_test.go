package verdict

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/conformance"
	pb "github.com/bassemZohdy/policy-manager/spec/decisionpb"
)

// FR-8.12: the same contract through Unix domain sockets, for HTTP and for
// gRPC, checked with the conformance vectors.
func TestUnixSocketConformance(t *testing.T) {
	dir, err := os.MkdirTemp("", "pm") // short: a socket path is limited to about 100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	httpSock, grpcSock := filepath.Join(dir, "http.sock"), filepath.Join(dir, "grpc.sock")
	rt, src, _ := start(t, "PM_VERDICT_INTERFACES_GRPC_ENABLED=true", "PM_VERDICT_INTERFACES_SOCKET_MODE=0600",
		"PM_VERDICT_INTERFACES_HTTP_LISTEN=unix:"+httpSock, "PM_VERDICT_INTERFACES_GRPC_LISTEN=unix:"+grpcSock)
	if got := rt.Addr(InterfaceHTTP); got != httpSock {
		t.Fatalf("the HTTP interface listens on %q", got)
	}
	for _, sock := range []string{httpSock, grpcSock} {
		if info, err := os.Stat(sock); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", sock, info, err)
		}
	}
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", httpSock)
	}}}
	base := httpTarget{t: t, rt: rt, src: src, client: client, base: "http://verdict"}
	t.Run("http", func(t *testing.T) {
		rep := conformance.RunPolicyVectors(&base, "cel@1")
		if err := rep.Error(); err != nil || rep.Cases == 0 {
			t.Fatalf("%d vectors: %v", rep.Cases, err)
		}
	})
	t.Run("grpc", func(t *testing.T) {
		conn, err := grpc.NewClient("unix://"+grpcSock, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithNoProxy())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		rep := conformance.RunPolicyVectors(&grpcTarget{httpTarget: base, client: pb.NewDecisionServiceClient(conn)}, "cel@1")
		if err := rep.Error(); err != nil || rep.Cases == 0 {
			t.Fatalf("%d vectors: %v", rep.Cases, err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt.Shutdown(ctx)
	if _, err := os.Stat(httpSock); !os.IsNotExist(err) {
		t.Errorf("the socket file is removed at shutdown: %v", err)
	}
}

// stream is a notification stream under the test's control.
type stream struct {
	mu      sync.Mutex
	clients map[chan string]struct{}
	opened  atomic.Int32
	status  atomic.Int32 // when not 0, answer with this status
	silent  atomic.Bool  // open the stream and send nothing, not even a keep-alive
	query   atomic.Value
	auth    atomic.Value
}

func (s *stream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.query.Store(r.URL.RawQuery)
	s.auth.Store(r.Header.Get("Authorization"))
	if code := s.status.Load(); code != 0 {
		w.WriteHeader(int(code))
		io.WriteString(w, `{"error":{"code":"ENDPOINT_DISABLED","message":"off"}}`)
		return
	}
	ch := make(chan string, 8)
	s.mu.Lock()
	if s.clients == nil {
		s.clients = map[chan string]struct{}{}
	}
	s.clients[ch] = struct{}{}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.clients, ch); s.mu.Unlock() }()
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)
	w.(http.Flusher).Flush()
	s.opened.Add(1)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return // the test cut the stream
			}
			io.WriteString(w, msg)
		case <-tick.C:
			if s.silent.Load() {
				continue
			}
			io.WriteString(w, ": keep-alive\n\n")
		}
		w.(http.Flusher).Flush()
	}
}

func (s *stream) announce(hash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.clients {
		ch <- fmt.Sprintf("event: bundle\ndata: {\"environment\":\"prod\",\"hash\":%q}\n\n", hash)
	}
}

func (s *stream) cut() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.clients {
		close(ch)
		delete(s.clients, ch)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func activeHash(rt *Runtime) string {
	if b := rt.Service().Bundle(); b != nil {
		return b.Hash
	}
	return ""
}

// FR-3.4, FR-8.13: a notification makes Verdict pull at once; the stream
// carries no bundle, and losing it leaves polling as it was.
func TestBundleNotification(t *testing.T) {
	events := &stream{}
	srv := httptest.NewServer(events)
	defer srv.Close()
	// The poll interval is an hour: whatever becomes active in this test
	// after the first poll was pulled because of a notification.
	rt, src, _ := start(t, "PM_VERDICT_SYNC_URL="+srv.URL+"/v1/bundles/latest", "PM_VERDICT_SYNC_PUSH_ENABLED=true",
		"PM_VERDICT_SYNC_PUSH_IDLE_TIMEOUT=1s", "PM_VERDICT_SYNC_ENVIRONMENT=prod", "PM_VERDICT_SYNC_API_KEY=bundle-key-0123456789")
	build := func(version int) ([]byte, string) {
		raw, hash, err := bundle.Build("prod", []map[string]any{examplePolicy(t, "guardrail-agent-tool.yaml", version)})
		if err != nil {
			t.Fatal(err)
		}
		return raw, hash
	}
	eventually(t, "the stream is open", func() bool { return events.opened.Load() == 1 })
	if q, _ := events.query.Load().(string); q != "environment=prod" {
		t.Errorf("the stream is asked for with %q", q)
	}
	if a, _ := events.auth.Load().(string); a != "Bearer bundle-key-0123456789" {
		t.Errorf("the stream is asked for with the credentials %q", a)
	}
	metric := func(line string) bool { _, body := mgmtRaw(t, rt, "/metrics"); return strings.Contains(body, line) }
	eventually(t, "the metric reports the stream", func() bool { return metric("verdict_bundle_push_connected 1") })

	raw1, hash1 := build(1)
	src.Set(raw1)
	began := time.Now()
	events.announce(hash1)
	eventually(t, "the announced bundle is active", func() bool { return activeHash(rt) == hash1 })
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("activation took %s after the notification", took)
	}

	// A notification for the bundle that is already active pulls nothing.
	polls := func() string { _, body := mgmtRaw(t, rt, "/metrics"); return body }
	before := strings.Count(polls(), `verdict_bundle_sync_total{result="unchanged"}`)
	events.announce(hash1)
	eventually(t, "the second notification is counted", func() bool { return metric("verdict_bundle_push_events_total 2") })
	time.Sleep(400 * time.Millisecond)
	if after := strings.Count(polls(), `verdict_bundle_sync_total{result="unchanged"}`); after != before {
		t.Errorf("a notification for the active bundle caused a poll")
	}

	// A notification is a hint: a hash that the endpoint does not serve
	// activates nothing, and what the endpoint serves is what is checked.
	events.announce("sha256:" + strings.Repeat("0", 64))
	eventually(t, "the poll for the unknown hash happened", func() bool { return metric(`verdict_bundle_sync_total{result="unchanged"} 1`) })
	if activeHash(rt) != hash1 {
		t.Fatalf("an announced hash changed the active bundle")
	}

	// The stream is cut: Verdict opens it again and the next notification
	// arrives on the new one.
	events.cut()
	eventually(t, "the stream is opened again", func() bool { return events.opened.Load() == 2 })
	raw2, hash2 := build(2)
	src.Set(raw2)
	events.announce(hash2)
	eventually(t, "the bundle announced on the new stream is active", func() bool { return activeHash(rt) == hash2 })

	// A stream that goes quiet without closing is given up after the
	// idle timeout.
	events.silent.Store(true)
	eventually(t, "the quiet stream is replaced", func() bool { return events.opened.Load() >= 3 })
	events.silent.Store(false)

	// The other side switches notification off: Verdict keeps running,
	// reports the stream as down, and a poll still brings the bundle.
	events.status.Store(404)
	events.cut()
	eventually(t, "the metric reports the stream as down", func() bool { return metric("verdict_bundle_push_connected 0") })
	raw3, hash3 := build(3)
	src.Set(raw3)
	if result, err := rt.SyncOnce(context.Background()); result != "updated" || err != nil || activeHash(rt) != hash3 {
		t.Fatalf("polling without the stream: %s %v", result, err)
	}
}

func TestPushIsOffByDefault(t *testing.T) {
	rt, _, _ := start(t)
	if _, body := mgmtRaw(t, rt, "/metrics"); strings.Contains(body, "verdict_bundle_push_connected") {
		t.Error("without sync.push.enabled there is no notification stream and no metric for it")
	}
	if rt.pushURL != "" {
		t.Errorf("push URL %q", rt.pushURL)
	}
}

// FR-2.12: every bundle request tells Studio which instance asks, what it
// runs and how its last synchronization went.
func TestBundleRequestsDescribeTheInstance(t *testing.T) {
	var mu sync.Mutex
	var seen []http.Header
	raw, hash, err := bundle.Build("default", []map[string]any{examplePolicy(t, "guardrail-agent-tool.yaml", 1)})
	if err != nil {
		t.Fatal(err)
	}
	fail := atomic.Bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		mu.Unlock()
		if fail.Load() {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("ETag", `"`+hash+`"`)
		w.Write(raw)
	}))
	defer srv.Close()
	newRuntime := func(env ...string) *Runtime {
		cfg, err := config.Load(config.Verdict, config.Source{Env: append([]string{
			"PM_VERDICT_SYNC_URL=" + srv.URL + "/v1/bundles/latest", "PM_VERDICT_SYNC_INTERVAL=30s",
			"PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0",
		}, env...)})
		if err != nil {
			t.Fatal(err)
		}
		rt, err := New(cfg, Options{Decisions: &MemorySink{}, Log: io.Discard})
		if err != nil {
			t.Fatal(err)
		}
		return rt
	}
	last := func() http.Header { mu.Lock(); defer mu.Unlock(); return seen[len(seen)-1] }

	rt := newRuntime("PM_VERDICT_SYNC_REPORT_INSTANCE_ID=verdict-eu-1")
	rt.SyncOnce(context.Background())
	h := last()
	if h.Get(headerInstance) != "verdict-eu-1" || h.Get(headerBundle) != "" || h.Get(headerInterval) != "30" || h.Get(headerError) != "" || h.Get(headerPush) != "" {
		t.Errorf("the first request: %v", h)
	}
	if _, err := time.Parse(time.RFC3339, h.Get(headerStarted)); err != nil {
		t.Errorf("start time %q: %v", h.Get(headerStarted), err)
	}
	fail.Store(true)
	rt.SyncOnce(context.Background())
	if got := last().Get(headerBundle); got != hash {
		t.Errorf("the active bundle is reported with the next request: %q", got)
	}
	rt.SyncOnce(context.Background())
	if got := last().Get(headerError); !strings.Contains(got, "500") {
		t.Errorf("the last error is reported with the next request: %q", got)
	}

	// The host name is the default name, and reporting can be switched off.
	fail.Store(false)
	host, _ := os.Hostname()
	byHost := newRuntime()
	byHost.SyncOnce(context.Background())
	if got := last().Get(headerInstance); got == "" || (host != "" && got != instanceName("")) {
		t.Errorf("default instance name %q on host %q", got, host)
	}
	quiet := newRuntime("PM_VERDICT_SYNC_REPORT_ENABLED=false")
	quiet.SyncOnce(context.Background())
	for k := range last() {
		if strings.HasPrefix(k, "X-Verdict-") {
			t.Errorf("reporting is off, yet the request carries %s", k)
		}
	}
}
