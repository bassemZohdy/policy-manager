package e2e

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/sign"
	studio "github.com/bassemZohdy/policy-manager/studio-api"
	"github.com/bassemZohdy/policy-manager/verdict"
)

// lockedBuffer collects what several goroutines log.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// NFR-7, "secrets never stored in policies or logs": with every secret of
// both components set and the most verbose logging, a full loop that also
// has refused credentials leaves no secret in Studio's log, Verdict's log,
// the decision log, the audit log, the bundle or its response headers.
func TestSecretsStayOutOfLogsAndBundles(t *testing.T) {
	private, public, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	const decideKey = "e2e-decide-key-0123456789abcdef"
	const wrong = "e2e-wrong-credential-0123456789"
	var studioLog, verdictLog, decisions lockedBuffer

	cfg, err := config.Load(config.Studio, config.Source{Env: []string{
		"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + token, "PM_STUDIO_INTERFACES_BUNDLES_API_KEY=" + bundleKey,
		"PM_STUDIO_INTERFACES_LISTEN=127.0.0.1:0", "PM_STUDIO_SIGNING_PRIVATE_KEY=" + private, "PM_STUDIO_LOG_LEVEL=debug",
	}})
	if err != nil {
		t.Fatal(err)
	}
	st, err := studio.New(context.Background(), cfg, studio.Options{Store: studio.NewMemoryStore(), Log: &studioLog})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Start(); err != nil {
		t.Fatal(err)
	}
	defer st.Shutdown(context.Background())
	studioURL := "http://" + st.Addr()

	vcfg, err := config.Load(config.Verdict, config.Source{Env: []string{
		"PM_VERDICT_SYNC_URL=" + studioURL + "/v1/bundles/latest", "PM_VERDICT_SYNC_API_KEY=" + bundleKey, "PM_VERDICT_SYNC_INTERVAL=100ms",
		"PM_VERDICT_SYNC_TRUSTED_KEYS=" + public, "PM_VERDICT_LOG_LEVEL=debug",
		"PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0",
		"PM_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "PM_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=" + decideKey,
	}})
	if err != nil {
		t.Fatal(err)
	}
	vd, err := verdict.New(vcfg, verdict.Options{Log: &verdictLog, Decisions: &verdict.JSONLines{W: &decisions}})
	if err != nil {
		t.Fatal(err)
	}
	if err := vd.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			vd.Shutdown(ctx)
		}
	}
	defer stop()
	decideURL := "http://" + vd.Addr(verdict.InterfaceHTTP) + "/v1/decide"

	// Refused credentials on every authenticated surface.
	if s, _ := call(t, "GET", studioURL+"/v1/policies", wrong, nil); s != 401 {
		t.Errorf("a wrong Studio token: %d", s)
	}
	if s, _ := call(t, "GET", studioURL+"/v1/bundles/latest", wrong, nil); s != 401 {
		t.Errorf("a wrong bundle key: %d", s)
	}
	if s, _ := call(t, "POST", decideURL, wrong, map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{}}); s != 401 {
		t.Errorf("a wrong decide key: %d", s)
	}

	publish(t, studioURL, example(t, "guardrail-agent-tool.yaml"))
	eventually(t, "the signed bundle is active", func() bool {
		s, m := call(t, "POST", decideURL, decideKey, map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}})
		return s == 200 && m["status"] != nil
	})

	req, _ := http.NewRequest("GET", studioURL+"/v1/bundles/latest", nil)
	req.Header.Set("Authorization", "Bearer "+bundleKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bundle, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var headers bytes.Buffer
	resp.Header.Write(&headers)

	req, _ = http.NewRequest("GET", studioURL+"/v1/audit", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	aresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	audit, _ := io.ReadAll(aresp.Body)
	aresp.Body.Close()
	if aresp.StatusCode != 200 || !bytes.Contains(audit, []byte("agent-tool-guardrail")) {
		t.Fatalf("audit log: %d %s", aresp.StatusCode, audit)
	}
	stop() // flush the decision log

	places := map[string]string{
		"Studio's log": studioLog.String(), "Verdict's log": verdictLog.String(), "the decision log": decisions.String(),
		"the audit log": string(audit), "the bundle": string(bundle), "the bundle response headers": headers.String(),
	}
	for _, must := range []string{"Studio's log", "Verdict's log", "the decision log"} {
		if places[must] == "" {
			t.Errorf("%s is empty, so the check proves nothing", must)
		}
	}
	secrets := map[string]string{"the Studio token": token, "the bundle key": bundleKey, "the signing key": private, "the decide key": decideKey, "a refused credential": wrong}
	for place, text := range places {
		for name, secret := range secrets {
			if strings.Contains(text, secret) {
				t.Errorf("%s appears in %s", name, place)
			}
		}
	}
}

// ADR-022: an old bundle keeps its valid signature for ever. A permissive
// policy is published and then corrected; whoever sits between Studio and
// Verdict replays the bundle from before the correction, and Verdict keeps
// the corrected one.
func TestReplayedBundleIsRefused(t *testing.T) {
	private, public, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	st := startStudio(t, studio.NewMemoryStore(), "PM_STUDIO_SIGNING_PRIVATE_KEY="+private)
	defer st.Shutdown(context.Background())
	studioURL := "http://" + st.Addr()

	type captured struct {
		header http.Header
		body   []byte
	}
	fetch := func(r *http.Request) (int, captured) {
		req, _ := http.NewRequest("GET", studioURL+r.URL.Path, nil)
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return 0, captured{}
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, captured{resp.Header.Clone(), body}
	}
	var mu sync.Mutex
	var old *captured // what the attacker kept
	replay := false
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status, now := fetch(r)
		mu.Lock()
		if status == 200 && old == nil {
			keep := now
			old = &keep
		}
		if replay && old != nil {
			// The attacker answers every request with the old bundle,
			// its genuine signature and its genuine hash.
			status, now = 200, *old
		}
		mu.Unlock()
		for k, v := range now.header {
			if k != "Content-Length" {
				w.Header()[k] = v
			}
		}
		w.WriteHeader(status)
		w.Write(now.body)
	}))
	defer proxy.Close()

	permissive := example(t, "authorization-records-access.yaml")
	permissive["default"] = map[string]any{"outcome": "ALLOW", "reason": "A mistake: everything is allowed"}
	publish(t, studioURL, permissive)

	vd := startVerdict(t, proxy.URL+"/v1/bundles/latest", "PM_VERDICT_SYNC_TRUSTED_KEYS="+public)
	decideURL := "http://" + vd.Addr(verdict.InterfaceHTTP) + "/v1/decide"
	readyURL := "http://" + vd.Addr(verdict.InterfaceManagement) + "/readyz"
	write := map[string]any{"policy": "records-access", "input": map[string]any{"action": "write", "user": "u", "resource": map[string]any{"owner": "u"}}}
	eventually(t, "the first bundle", func() bool {
		s, out := call(t, "POST", decideURL, "", write)
		return s == 200 && out["outcome"] == "ALLOW"
	})
	if _, m := call(t, "GET", readyURL, "", nil); m["sequence"] != float64(1) {
		t.Errorf("the first bundle of an environment has sequence 1: %v", m)
	}

	publish(t, studioURL, example(t, "authorization-records-access.yaml")) // the correction
	eventually(t, "the corrected bundle", func() bool {
		s, out := call(t, "POST", decideURL, "", write)
		return s == 200 && out["outcome"] == "DENY"
	})
	_, ready := call(t, "GET", readyURL, "", nil)
	if ready["sequence"] != float64(2) {
		t.Errorf("the next bundle has sequence 2: %v", ready)
	}

	mu.Lock()
	replay = true
	mu.Unlock()
	eventually(t, "the replayed bundle to be refused", func() bool {
		_, m := call(t, "GET", readyURL, "", nil)
		return strings.Contains(fmt.Sprint(m["lastSyncError"]), "not newer")
	})
	for i := 0; i < 5; i++ {
		if s, out := call(t, "POST", decideURL, "", write); s != 200 || out["outcome"] != "DENY" {
			t.Fatalf("Verdict must keep the corrected bundle: %d %v", s, out)
		}
		time.Sleep(50 * time.Millisecond) // across several polls
	}
	if _, m := call(t, "GET", readyURL, "", nil); m["bundle"] != ready["bundle"] {
		t.Errorf("still on the corrected bundle: %v", m)
	}
	mu.Lock()
	replay = false
	mu.Unlock()
	eventually(t, "the failure to clear", func() bool {
		_, m := call(t, "GET", readyURL, "", nil)
		return m["lastSyncError"] == nil
	})
}
