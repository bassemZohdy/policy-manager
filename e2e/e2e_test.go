// Package e2e runs Studio and Verdict together, in one process and over
// real sockets: the loop of the Phase 1 exit criteria.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/sign"
	"github.com/bassemZohdy/policy-manager/spec"
	studio "github.com/bassemZohdy/policy-manager/studio-api"
	"github.com/bassemZohdy/policy-manager/verdict"
)

const (
	token     = "e2e-studio-token-0123456789"
	bundleKey = "e2e-bundle-key-0123456789ab"
)

func call(t *testing.T, method, url, bearer string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		j, _ := json.Marshal(body)
		rd = bytes.NewReader(j)
	}
	req, _ := http.NewRequest(method, url, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, map[string]any{"transport": err.Error()}
	}
	defer resp.Body.Close()
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func startStudio(t *testing.T, store studio.Store, env ...string) *studio.Runtime {
	t.Helper()
	cfg, err := config.Load(config.Studio, config.Source{Env: append([]string{
		"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + token, "PM_STUDIO_INTERFACES_BUNDLES_API_KEY=" + bundleKey,
		"PM_STUDIO_INTERFACES_LISTEN=127.0.0.1:0",
	}, env...)})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := studio.New(context.Background(), cfg, studio.Options{Store: store, Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	return rt
}

func startVerdict(t *testing.T, syncURL string, env ...string) *verdict.Runtime {
	t.Helper()
	cfg, err := config.Load(config.Verdict, config.Source{Env: append([]string{
		"PM_VERDICT_SYNC_URL=" + syncURL, "PM_VERDICT_SYNC_API_KEY=" + bundleKey, "PM_VERDICT_SYNC_INTERVAL=100ms", "PM_VERDICT_SYNC_TIMEOUT=1s",
		"PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0", "PM_VERDICT_DECISION_LOG_SINK=discard",
	}, env...)})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := verdict.New(cfg, verdict.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rt.Shutdown(ctx)
	})
	return rt
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func publish(t *testing.T, studioURL string, doc map[string]any) {
	t.Helper()
	id := doc["id"].(string)
	if s, m := call(t, "GET", studioURL+"/v1/policies/"+id, token, nil); s == 404 {
		if s, m := call(t, "POST", studioURL+"/v1/policies", token, map[string]any{"document": doc}); s != 201 {
			t.Fatalf("create %s: %d %v", id, s, m)
		}
	} else if s == 200 {
		_, d := call(t, "GET", studioURL+"/v1/policies/"+id+"/draft", token, nil)
		if s, m := call(t, "PUT", studioURL+"/v1/policies/"+id+"/draft", token, map[string]any{"document": doc, "revision": d["revision"]}); s != 200 {
			t.Fatalf("save %s: %d %v", id, s, m)
		}
	} else {
		t.Fatalf("get %s: %d %v", id, s, m)
	}
	if s, m := call(t, "POST", studioURL+"/v1/policies/"+id+"/publish", token, nil); s != 201 {
		t.Fatalf("publish %s: %d %v", id, s, m)
	}
}

func example(t *testing.T, name string) map[string]any {
	t.Helper()
	doc, err := spec.ReadDoc("examples/valid/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return doc.(map[string]any)
}

// Exit criteria 1 to 4: author, test, publish, propagate within the poll
// interval, decide with a trace; three purposes on one engine; an invalid
// input fails closed; Studio down does not stop Verdict; a Verdict started
// while Studio is down is not ready.
func TestTheLoop(t *testing.T) {
	store := studio.NewMemoryStore()
	st := startStudio(t, store)
	studioURL := "http://" + st.Addr()
	vd := startVerdict(t, studioURL+"/v1/bundles/latest")
	decideURL := "http://" + vd.Addr(verdict.InterfaceHTTP) + "/v1/decide"
	readyURL := "http://" + vd.Addr(verdict.InterfaceManagement) + "/readyz"

	if s, _ := call(t, "GET", readyURL, "", nil); s != 503 {
		t.Errorf("Verdict is not ready before anything is published: %d", s)
	}

	// Three purposes, one engine, no code change (exit criterion 3).
	publish(t, studioURL, example(t, "guardrail-agent-tool.yaml"))
	publish(t, studioURL, example(t, "business-rule-transfer-fee.yaml"))
	publish(t, studioURL, example(t, "authorization-records-access.yaml"))

	decide := func(policy string, input map[string]any) (int, map[string]any) {
		return call(t, "POST", decideURL, "", map[string]any{"policy": policy, "input": input})
	}
	eventually(t, "the bundle with three policies to reach Verdict", func() bool {
		_, m := call(t, "GET", readyURL, "", nil)
		return m["policies"] == float64(3)
	})

	// Guardrail: enum outcome, deny-overrides, default ALLOW.
	_, out := decide("agent-tool-guardrail", map[string]any{"tool": "send_email", "recipientDomain": "external.com"})
	if out["outcome"] != "DENY" || out["reason"] != "External email is not allowed" {
		t.Errorf("guardrail deny: %v", out)
	}
	_, out = decide("agent-tool-guardrail", map[string]any{"tool": "search"})
	if tr := out["trace"].(map[string]any); out["outcome"] != "ALLOW" || tr["defaultApplied"] != true {
		t.Errorf("guardrail default allow: %v", out)
	}
	// Security rule: default DENY, and the trace says so.
	_, out = decide("records-access", map[string]any{"action": "read", "user": "u1", "resource": map[string]any{"owner": "u2"}})
	if tr := out["trace"].(map[string]any); out["outcome"] != "DENY" || tr["defaultApplied"] != true || out["reason"] != "No rule allows this access" {
		t.Errorf("default deny: %v", out)
	}
	_, out = decide("records-access", map[string]any{"action": "read", "user": "u1", "resource": map[string]any{"owner": "u1"}})
	if tr := out["trace"].(map[string]any); out["outcome"] != "ALLOW" || tr["defaultApplied"] != false {
		t.Errorf("owner allow: %v", out)
	}
	// Business rule: a computed outcome.
	s, out := decide("transfer-fee", map[string]any{"amount": 1000, "tier": "standard"})
	if s != 200 || out["status"] != "FIRED" {
		t.Errorf("business rule: %d %v", s, out)
	}
	if _, isNumber := out["outcome"].(float64); !isNumber {
		t.Errorf("the business rule computes a number: %v", out)
	}
	// Exit criterion 4: an invalid input is INDETERMINATE and the
	// configured failure mode applies, never a silent allow.
	_, out = decide("agent-tool-guardrail", map[string]any{"tool": 42})
	tr := out["trace"].(map[string]any)
	if out["outcome"] != "DENY" || tr["onIndeterminateApplied"] != true || tr["indeterminate"].(map[string]any)["cause"] != "INVALID_INPUT" {
		t.Errorf("invalid input must fail closed: %v", out)
	}

	// A change propagates within the poll interval.
	changed := example(t, "authorization-records-access.yaml")
	changed["default"] = map[string]any{"outcome": "DENY", "reason": "Changed default"}
	publish(t, studioURL, changed)
	eventually(t, "version 2 to answer", func() bool {
		_, out := decide("records-access", map[string]any{"action": "write", "user": "u", "resource": map[string]any{"owner": "u"}})
		return out["reason"] == "Changed default" && out["trace"].(map[string]any)["version"] == float64(2)
	})

	// Exit criterion 2: stop Studio; Verdict keeps answering.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st.Shutdown(ctx)
	time.Sleep(300 * time.Millisecond) // several failed polls
	for i := 0; i < 20; i++ {
		if s, out := decide("records-access", map[string]any{"action": "read", "user": "u1", "resource": map[string]any{"owner": "u1"}}); s != 200 || out["outcome"] != "ALLOW" {
			t.Fatalf("Verdict must keep answering while Studio is down: %d %v", s, out)
		}
	}
	s, ready := call(t, "GET", readyURL, "", nil)
	if s != 200 || ready["lastSyncError"] == nil {
		t.Errorf("still ready, and the failed sync is visible: %d %v", s, ready)
	}

	// A Verdict started while Studio is down reports not-ready and
	// refuses to decide, rather than allowing.
	cold := startVerdict(t, studioURL+"/v1/bundles/latest")
	time.Sleep(250 * time.Millisecond)
	if s, m := call(t, "GET", "http://"+cold.Addr(verdict.InterfaceManagement)+"/readyz", "", nil); s != 503 || m["status"] != "not-ready" {
		t.Errorf("cold start without Studio: %d %v", s, m)
	}
	if s, m := call(t, "POST", "http://"+cold.Addr(verdict.InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": "records-access", "input": map[string]any{}}); s != 503 || m["error"].(map[string]any)["code"] != "NO_BUNDLE" {
		t.Errorf("no bundle, no decision: %d %v", s, m)
	}

	// Studio comes back with the same Registry: the cold Verdict catches up.
	st2 := startStudio(t, store)
	defer st2.Shutdown(context.Background())
	late := startVerdict(t, "http://"+st2.Addr()+"/v1/bundles/latest", "PM_VERDICT_LOG_LEVEL=debug", "PM_VERDICT_INTERFACES_HTTP_REQUEST_TIMEOUT=10s")
	eventually(t, "a Verdict started later to load the bundle", func() bool {
		s, _ := call(t, "GET", "http://"+late.Addr(verdict.InterfaceManagement)+"/readyz", "", nil)
		return s == 200
	})
	// Exit criterion 7: two instances with different operational settings
	// give the same decision for the same bundle.
	in := map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "transfer", "amount": 5000}}
	_, a := call(t, "POST", decideURL, "", in)
	_, b := call(t, "POST", "http://"+late.Addr(verdict.InterfaceHTTP)+"/v1/decide", "", in)
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) || a["outcome"] != "MODIFY" {
		t.Errorf("two instances must agree:\n%s\n%s", ja, jb)
	}
}

// A bundle damaged on the way from Studio is rejected as a whole: Verdict
// keeps answering from the last good bundle, says so on /readyz, and takes
// the next good bundle when one arrives (FR-5.4, exit criterion 2).
func TestBadBundleIsRejected(t *testing.T) {
	st := startStudio(t, studio.NewMemoryStore())
	defer st.Shutdown(context.Background())
	studioURL := "http://" + st.Addr()

	// A proxy between the two that can damage bundles in transit.
	var damage atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, _ := http.NewRequest(r.Method, studioURL+r.URL.Path, nil)
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if damage.Load() && resp.StatusCode == http.StatusOK {
			// Flip bytes in the middle and present it as new content.
			for i := len(body) / 2; i < len(body)/2+16 && i < len(body); i++ {
				body[i] ^= 0xff
			}
			resp.Header.Set("ETag", `"damaged"`)
		}
		for k, v := range resp.Header {
			if k != "Content-Length" {
				w.Header()[k] = v
			}
		}
		w.WriteHeader(resp.StatusCode)
		w.Write(body)
	}))
	defer proxy.Close()

	publish(t, studioURL, example(t, "authorization-records-access.yaml"))
	vd := startVerdict(t, proxy.URL+"/v1/bundles/latest")
	decideURL := "http://" + vd.Addr(verdict.InterfaceHTTP) + "/v1/decide"
	readyURL := "http://" + vd.Addr(verdict.InterfaceManagement) + "/readyz"
	denied := map[string]any{"policy": "records-access", "input": map[string]any{"action": "write", "user": "u", "resource": map[string]any{"owner": "u"}}}
	eventually(t, "the first bundle", func() bool {
		s, _ := call(t, "POST", decideURL, "", denied)
		return s == 200
	})
	_, ready := call(t, "GET", readyURL, "", nil)
	good := ready["bundle"]

	damage.Store(true)
	changed := example(t, "authorization-records-access.yaml")
	changed["default"] = map[string]any{"outcome": "DENY", "reason": "Version two"}
	publish(t, studioURL, changed)
	eventually(t, "the damaged bundle to be rejected", func() bool {
		_, m := call(t, "GET", readyURL, "", nil)
		return m["lastSyncError"] != nil
	})
	for i := 0; i < 10; i++ {
		s, out := call(t, "POST", decideURL, "", denied)
		if s != 200 || out["reason"] != "No rule allows this access" || out["trace"].(map[string]any)["version"] != float64(1) {
			t.Fatalf("Verdict must keep the last good bundle: %d %v", s, out)
		}
	}
	if s, m := call(t, "GET", readyURL, "", nil); s != 200 || m["bundle"] != good {
		t.Errorf("still ready on the good bundle: %d %v", s, m)
	}

	damage.Store(false)
	eventually(t, "the next good bundle to be taken", func() bool {
		_, out := call(t, "POST", decideURL, "", denied)
		return out["reason"] == "Version two"
	})
	if _, m := call(t, "GET", readyURL, "", nil); m["lastSyncError"] != nil || m["bundle"] == good {
		t.Errorf("the failure clears after a good sync: %v", m)
	}
}

// The default posture (ADR-016, FR-8.6): with only the required settings,
// both components listen on this machine only, optional interfaces are
// closed, Studio asks for its token, and neither starts unauthenticated on
// an address other machines can reach.
func TestDefaultPosture(t *testing.T) {
	vcfg, err := config.Load(config.Verdict, config.Source{Env: []string{"PM_VERDICT_SYNC_URL=http://127.0.0.1:1/v1/bundles/latest"}})
	if err != nil {
		t.Fatal(err)
	}
	scfg, err := config.Load(config.Studio, config.Source{Env: []string{"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + token}})
	if err != nil {
		t.Fatal(err)
	}
	for what, addr := range map[string]string{
		"Verdict HTTP": vcfg.String("interfaces.http.listen"), "Verdict gRPC": vcfg.String("interfaces.grpc.listen"),
		"Verdict management": vcfg.String("interfaces.management.listen"), "Studio": scfg.String("interfaces.listen"),
	} {
		host, _, err := net.SplitHostPort(addr)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
			t.Errorf("%s listens on %q by default, want a loopback address", what, addr)
		}
	}
	if len(vcfg.Warnings())+len(scfg.Warnings()) != 0 {
		t.Errorf("the defaults start without warnings: %v %v", vcfg.Warnings(), scfg.Warnings())
	}

	// The same defaults, running (on free ports so the test can run anywhere).
	st := startStudio(t, studio.NewMemoryStore())
	defer st.Shutdown(context.Background())
	studioURL := "http://" + st.Addr()
	vd := startVerdict(t, studioURL+"/v1/bundles/latest")
	if vd.Addr(verdict.InterfaceGRPC) != "" {
		t.Error("gRPC is off by default")
	}
	if s, _ := call(t, "GET", studioURL+"/v1/policies", "", nil); s != 401 {
		t.Errorf("the Studio API without a token: %d, want 401", s)
	}
	if s, _ := call(t, "GET", studioURL+"/v1/policies", "not-the-token-0123456789", nil); s != 401 {
		t.Errorf("the Studio API with a wrong token: %d, want 401", s)
	}
	if s, _ := call(t, "GET", studioURL+"/v1/bundles/latest", "", nil); s != 401 {
		t.Errorf("the bundle endpoint without its key: %d, want 401", s)
	}
	if s, _ := call(t, "POST", "http://"+vd.Addr(verdict.InterfaceHTTP)+"/v1/decide/batch", "", map[string]any{}); s != 404 {
		t.Errorf("the batch endpoint is off by default: %d, want 404", s)
	}
	// Nothing published: Verdict is not ready and refuses, it does not allow.
	if s, m := call(t, "POST", "http://"+vd.Addr(verdict.InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": "records-access", "input": map[string]any{}}); s != 503 || m["error"].(map[string]any)["code"] != "NO_BUNDLE" {
		t.Errorf("no bundle, no decision: %d %v", s, m)
	}

	// Leaving loopback without authentication stops startup.
	for name, env := range map[string][]string{
		"Verdict HTTP": {"PM_VERDICT_SYNC_URL=http://127.0.0.1:1/b", "PM_VERDICT_INTERFACES_HTTP_LISTEN=0.0.0.0:0"},
		"Verdict gRPC": {"PM_VERDICT_SYNC_URL=http://127.0.0.1:1/b", "PM_VERDICT_INTERFACES_GRPC_ENABLED=true", "PM_VERDICT_INTERFACES_GRPC_LISTEN=0.0.0.0:0"},
	} {
		if _, err := config.Load(config.Verdict, config.Source{Env: env}); err == nil {
			t.Errorf("%s on every address without authentication must not start", name)
		}
	}
	for name, env := range map[string][]string{
		"Studio without authentication":       {"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_MODE=none", "PM_STUDIO_INTERFACES_LISTEN=0.0.0.0:0"},
		"Studio with an open bundle endpoint": {"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + token, "PM_STUDIO_INTERFACES_LISTEN=0.0.0.0:0"},
		"Studio with token mode but no token": {"PM_STUDIO_REGISTRY_STORE=memory"},
	} {
		if _, err := config.Load(config.Studio, config.Source{Env: env}); err == nil {
			t.Errorf("%s must not start", name)
		}
	}
}

// FR-3.3, ADR-018: Verdict refuses an unsigned or wrongly signed bundle and
// keeps the one it has. The attacker here controls the channel: it can
// replace the bundle in transit with another well-formed one.
func TestSignedBundles(t *testing.T) {
	private, public, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	_, otherPublic, _ := sign.GenerateKey()
	signed := startStudio(t, studio.NewMemoryStore(), "PM_STUDIO_SIGNING_PRIVATE_KEY="+private)
	defer signed.Shutdown(context.Background())
	// A second Studio stands in for the attacker's source of well-formed bundles.
	forged := startStudio(t, studio.NewMemoryStore())
	defer forged.Shutdown(context.Background())
	signedURL, forgedURL := "http://"+signed.Addr(), "http://"+forged.Addr()

	const (
		honest = iota
		swapBody
		stripSignature
	)
	var attack atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetch := func(base string) (*http.Response, []byte) {
			req, _ := http.NewRequest(r.Method, base+r.URL.Path, nil)
			req.Header.Set("Authorization", r.Header.Get("Authorization"))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return nil, nil
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			return resp, body
		}
		resp, body := fetch(signedURL)
		if resp == nil {
			return
		}
		header := resp.Header.Clone()
		switch attack.Load() {
		case swapBody:
			// The attacker's bundle with the genuine signature of another bundle.
			if other, forgedBody := fetch(forgedURL); other != nil && other.StatusCode == 200 {
				body = forgedBody
				header.Set("ETag", other.Header.Get("ETag"))
				header.Set("X-Bundle-Hash", other.Header.Get("X-Bundle-Hash"))
			}
		case stripSignature:
			if other, forgedBody := fetch(forgedURL); other != nil && other.StatusCode == 200 {
				body, header = forgedBody, other.Header.Clone()
			}
		}
		for k, v := range header {
			if k != "Content-Length" {
				w.Header()[k] = v
			}
		}
		w.WriteHeader(resp.StatusCode)
		w.Write(body)
	}))
	defer proxy.Close()

	publish(t, signedURL, example(t, "authorization-records-access.yaml"))
	allowAll := example(t, "authorization-records-access.yaml")
	allowAll["default"] = map[string]any{"outcome": "ALLOW", "reason": "Forged: everything is allowed"}
	publish(t, forgedURL, allowAll)

	// The signature Studio sends is what the contract says it is.
	req, _ := http.NewRequest("GET", signedURL+"/v1/bundles/latest", nil)
	req.Header.Set("Authorization", "Bearer "+bundleKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	verifier, _ := sign.ParseTrustedKeys(public)
	if err := verifier.Verify(raw, resp.Header.Get(sign.Header)); err != nil {
		t.Fatalf("the served signature must verify with the public key Studio logs: %v", err)
	}

	vd := startVerdict(t, proxy.URL+"/v1/bundles/latest", "PM_VERDICT_SYNC_TRUSTED_KEYS="+otherPublic+","+public)
	decideURL := "http://" + vd.Addr(verdict.InterfaceHTTP) + "/v1/decide"
	readyURL := "http://" + vd.Addr(verdict.InterfaceManagement) + "/readyz"
	write := map[string]any{"policy": "records-access", "input": map[string]any{"action": "write", "user": "u", "resource": map[string]any{"owner": "u"}}}
	eventually(t, "the signed bundle to be accepted", func() bool {
		s, out := call(t, "POST", decideURL, "", write)
		return s == 200 && out["outcome"] == "DENY"
	})
	_, ready := call(t, "GET", readyURL, "", nil)
	good := ready["bundle"]

	for name, mode := range map[string]int32{"a swapped bundle under the genuine signature": swapBody, "an unsigned bundle": stripSignature} {
		attack.Store(mode)
		eventually(t, name+" to be rejected", func() bool {
			_, m := call(t, "GET", readyURL, "", nil)
			return m["lastSyncError"] != nil
		})
		for i := 0; i < 5; i++ {
			if s, out := call(t, "POST", decideURL, "", write); s != 200 || out["outcome"] != "DENY" {
				t.Fatalf("%s: Verdict must keep deciding with the bundle it has: %d %v", name, s, out)
			}
		}
		if s, m := call(t, "GET", readyURL, "", nil); s != 200 || m["bundle"] != good {
			t.Errorf("%s: still ready on the good bundle: %d %v", name, s, m)
		}
		attack.Store(honest)
		eventually(t, "the failure to clear", func() bool {
			_, m := call(t, "GET", readyURL, "", nil)
			return m["lastSyncError"] == nil
		})
	}

	// A runtime that trusts another key never takes the bundle, and one that
	// trusts none takes it as before.
	stranger := startVerdict(t, signedURL+"/v1/bundles/latest", "PM_VERDICT_SYNC_TRUSTED_KEYS="+otherPublic)
	strangerReady := "http://" + stranger.Addr(verdict.InterfaceManagement) + "/readyz"
	eventually(t, "the untrusted key to be reported", func() bool {
		_, m := call(t, "GET", strangerReady, "", nil)
		return strings.Contains(fmt.Sprint(m["lastSyncError"]), "does not trust")
	})
	if s, m := call(t, "POST", "http://"+stranger.Addr(verdict.InterfaceHTTP)+"/v1/decide", "", write); s != 503 {
		t.Errorf("a runtime with no trusted bundle has no bundle: %d %v", s, m)
	}
	// A bad key list or a bad private key stops startup.
	if cfg, err := config.Load(config.Verdict, config.Source{Env: []string{"PM_VERDICT_SYNC_URL=http://s/b", "PM_VERDICT_SYNC_TRUSTED_KEYS=ed25519:AAAA"}}); err == nil {
		if _, err := verdict.New(cfg, verdict.Options{Log: io.Discard}); err == nil || !strings.Contains(err.Error(), "sync.trustedKeys") {
			t.Errorf("a bad trusted key: %v", err)
		}
	}
	if cfg, err := config.Load(config.Studio, config.Source{Env: []string{"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + token, "PM_STUDIO_SIGNING_PRIVATE_KEY=nonsense"}}); err == nil {
		if _, err := studio.New(context.Background(), cfg, studio.Options{Log: io.Discard}); err == nil || !strings.Contains(err.Error(), "signing.privateKey") {
			t.Errorf("a bad signing key: %v", err)
		}
	}
}

// FR-2.11, ADR-020: a version promoted from dev to prod reaches only the
// Verdicts of that environment, and it is the version that was tried in
// dev; a Verdict takes no bundle of another environment.
func TestEnvironments(t *testing.T) {
	st := startStudio(t, nil, "PM_STUDIO_ENVIRONMENTS=dev,prod")
	studioURL := "http://" + st.Addr()
	bundles := studioURL + "/v1/bundles/latest"
	dev := startVerdict(t, bundles, "PM_VERDICT_SYNC_ENVIRONMENT=dev")
	prod := startVerdict(t, bundles, "PM_VERDICT_SYNC_ENVIRONMENT=prod")
	// A prod Verdict whose address was mixed up: whatever it asks for, it
	// is handed the bundle of dev.
	mixup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, _ := http.NewRequest("GET", bundles+"?environment=dev", nil)
		req.Header.Set("Authorization", r.Header.Get("Authorization"))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	defer mixup.Close()
	misrouted := startVerdict(t, mixup.URL, "PM_VERDICT_SYNC_ENVIRONMENT=prod")

	doc := example(t, "guardrail-agent-tool.yaml")
	delete(doc, "version")
	req := map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}}
	decide := func(rt *verdict.Runtime) (int, map[string]any) {
		return call(t, "POST", "http://"+rt.Addr(verdict.InterfaceHTTP)+"/v1/decide", "", req)
	}
	version := func(rt *verdict.Runtime) int {
		s, out := decide(rt)
		if s != 200 {
			return 0
		}
		v, _ := out["trace"].(map[string]any)["version"].(float64)
		return int(v)
	}
	promote := func(v int, env string) {
		t.Helper()
		if s, m := call(t, "POST", studioURL+"/v1/policies/agent-tool-guardrail/promote", token, map[string]any{"version": v, "environment": env}); s != 200 {
			t.Fatalf("promote %d to %s: %d %v", v, env, s, m)
		}
	}
	// settle waits long enough for every Verdict to have polled several times.
	settle := func() { time.Sleep(400 * time.Millisecond) }

	publish(t, studioURL, doc)
	eventually(t, "dev to take version 1", func() bool { return version(dev) == 1 })
	_, inDev := decide(dev)
	settle()
	if s, m := decide(prod); s != 503 {
		t.Fatalf("a publish must not reach prod: %d %v", s, m)
	}

	promote(1, "prod")
	eventually(t, "prod to take version 1", func() bool { return version(prod) == 1 })
	_, inProd := decide(prod)
	// The same version gives the same answer; only the bundle differs.
	for _, k := range []string{"status", "outcome", "reason"} {
		if fmt.Sprint(inDev[k]) != fmt.Sprint(inProd[k]) {
			t.Errorf("%s differs between dev and prod: %v, %v", k, inDev[k], inProd[k])
		}
	}
	if inDev["trace"].(map[string]any)["bundle"] == inProd["trace"].(map[string]any)["bundle"] {
		t.Error("dev and prod must run different bundles")
	}

	doc["description"] = "second version"
	publish(t, studioURL, doc)
	eventually(t, "dev to take version 2", func() bool { return version(dev) == 2 })
	settle()
	if v := version(prod); v != 1 {
		t.Fatalf("prod must stay on version 1 until a promotion, it runs %d", v)
	}
	promote(2, "prod")
	eventually(t, "prod to take version 2", func() bool { return version(prod) == 2 })
	// Back to version 1 in prod only.
	promote(1, "prod")
	eventually(t, "prod to go back to version 1", func() bool { return version(prod) == 1 })
	if v := version(dev); v != 2 {
		t.Errorf("dev must stay on version 2, it runs %d", v)
	}

	// The misrouted Verdict never took the bundle of dev.
	if s, m := decide(misrouted); s != 503 {
		t.Errorf("a Verdict of prod must refuse the bundle of dev: %d %v", s, m)
	}
	_, ready := call(t, "GET", "http://"+misrouted.Addr(verdict.InterfaceManagement)+"/readyz", "", nil)
	if ready["status"] == "ready" || !strings.Contains(fmt.Sprint(ready), "built for environment") {
		t.Errorf("the misrouted Verdict must not be ready, and must say why: %v", ready)
	}
}

// FEAT-005.9, FR-3.4 and FR-8.13: with notification a publish is active
// within 5 seconds, far below the poll interval; when the notification
// stream is cut, it is active within the poll interval. FR-2.12: the fleet
// view shows both runtimes and what they run.
func TestNotificationAndPollingFallback(t *testing.T) {
	st := startStudio(t, nil, "PM_STUDIO_DISTRIBUTION_PUSH_SSE_ENABLED=true", "PM_STUDIO_DISTRIBUTION_PUSH_SSE_KEEP_ALIVE=1s")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st.Shutdown(ctx)
	}()
	studioURL := "http://" + st.Addr()

	// A proxy between one Verdict and Studio that can cut the
	// notification stream and keep it cut, while bundle requests pass.
	var cut atomic.Bool
	var refused atomic.Int32
	var streams sync.Map // cancel functions of the open streams
	target, _ := url.Parse(studioURL)
	forward := httputil.NewSingleHostReverseProxy(target)
	forward.FlushInterval = -1
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/events") {
			if cut.Load() {
				refused.Add(1)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			ctx, cancel := context.WithCancel(r.Context())
			streams.Store(&cancel, cancel)
			defer streams.Delete(&cancel)
			r = r.WithContext(ctx)
		}
		forward.ServeHTTP(w, r)
	}))
	defer proxy.Close()

	const pollInterval = 2 * time.Second
	// "pushed" polls once an hour: after its first poll, only a
	// notification can bring it a bundle within this test.
	pushed := startVerdict(t, studioURL+"/v1/bundles/latest", "PM_VERDICT_SYNC_PUSH_ENABLED=true", "PM_VERDICT_SYNC_INTERVAL=1h", "PM_VERDICT_SYNC_REPORT_INSTANCE_ID=pushed")
	polled := startVerdict(t, proxy.URL+"/v1/bundles/latest", "PM_VERDICT_SYNC_PUSH_ENABLED=true", "PM_VERDICT_SYNC_INTERVAL="+pollInterval.String(), "PM_VERDICT_SYNC_REPORT_INSTANCE_ID=polled")

	metric := func(rt *verdict.Runtime, line string) bool {
		resp, err := http.Get("http://" + rt.Addr(verdict.InterfaceManagement) + "/metrics")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return strings.Contains(string(body), line)
	}
	version := func(rt *verdict.Runtime) int {
		s, out := call(t, "POST", "http://"+rt.Addr(verdict.InterfaceHTTP)+"/v1/decide", "",
			map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}})
		if s != 200 {
			return 0
		}
		v, _ := out["trace"].(map[string]any)["version"].(float64)
		return int(v)
	}
	// activeAfter publishes the next version and measures how long each
	// Verdict takes to decide with it.
	doc := example(t, "guardrail-agent-tool.yaml")
	delete(doc, "version")
	next := 0
	activeAfter := func(description string, rts ...*verdict.Runtime) []time.Duration {
		t.Helper()
		next++
		doc["description"] = description
		publish(t, studioURL, doc)
		began := time.Now()
		took := make([]time.Duration, len(rts))
		deadline := began.Add(10 * time.Second)
		for pending := len(rts); pending > 0; {
			if time.Now().After(deadline) {
				t.Fatalf("%s: version %d is not active everywhere after 10 s: %v", description, next, took)
			}
			for i, rt := range rts {
				if took[i] == 0 && version(rt) == next {
					took[i] = time.Since(began)
					pending--
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		return took
	}

	eventually(t, "both notification streams to be open", func() bool {
		return metric(pushed, "verdict_bundle_push_connected 1") && metric(polled, "verdict_bundle_push_connected 1")
	})

	// With notification: three publishes, each active well within 5 s on
	// both, although one of the two polls only once an hour.
	for i := 0; i < 3; i++ {
		took := activeAfter(fmt.Sprintf("pushed %d", i), pushed, polled)
		t.Logf("with notification: active after %s (hourly poll) and %s (%s poll)", took[0].Round(time.Millisecond), took[1].Round(time.Millisecond), pollInterval)
		if took[0] > 5*time.Second || took[1] > 5*time.Second {
			t.Errorf("with notification a publish must be active within 5 s, took %v", took)
		}
		if took[0] > time.Second {
			t.Errorf("a notified pull took %s", took[0])
		}
	}

	// The fleet view knows both, with what they run.
	fleet := func() map[string]map[string]any {
		s, m := call(t, "GET", studioURL+"/v1/runtimes", token, nil)
		if s != 200 {
			t.Fatalf("runtimes: %d %v", s, m)
		}
		out := map[string]map[string]any{}
		for _, r := range m["runtimes"].([]any) {
			out[r.(map[string]any)["id"].(string)] = r.(map[string]any)
		}
		return out
	}
	eventually(t, "the fleet view to show both runtimes on the current bundle", func() bool {
		f := fleet()
		p, q := f["pushed"], f["polled"]
		return len(f) == 2 && p["status"] == "healthy" && q["status"] == "healthy" && p["bundle"] == p["expectedBundle"] && p["push"] == "connected" && q["push"] == "connected"
	})

	// The stream of "polled" is cut and stays cut. Polling brings the
	// next versions within the poll interval; "pushed" is not affected.
	cut.Store(true)
	streams.Range(func(_, cancel any) bool { cancel.(context.CancelFunc)(); return true })
	eventually(t, "the cut stream to be noticed", func() bool { return metric(polled, "verdict_bundle_push_connected 0") && refused.Load() > 0 })
	const margin = 500 * time.Millisecond
	slowest := time.Duration(0)
	for i := 0; i < 3; i++ {
		time.Sleep(time.Duration(i) * 300 * time.Millisecond) // publish at different moments of the interval
		took := activeAfter(fmt.Sprintf("polled %d", i), pushed, polled)
		t.Logf("with the stream cut: active after %s (notified) and %s (%s poll)", took[0].Round(time.Millisecond), took[1].Round(time.Millisecond), pollInterval)
		if took[1] > pollInterval+margin {
			t.Errorf("without notification a publish must be active within the poll interval of %s, took %s", pollInterval, took[1])
		}
		if took[0] > time.Second {
			t.Errorf("the other Verdict's notified pull took %s", took[0])
		}
		if took[1] > slowest {
			slowest = took[1]
		}
	}
	if slowest < 300*time.Millisecond {
		t.Errorf("every polled activation took under 300 ms (%s): the stream was not really cut", slowest)
	}
	if !metric(polled, "verdict_bundle_push_connected 0") {
		t.Error("the stream came back although it is cut")
	}
	eventually(t, "the fleet view to show the lost stream", func() bool {
		f := fleet()
		return f["polled"]["push"] == "disconnected" && f["polled"]["status"] == "healthy" && f["pushed"]["push"] == "connected"
	})

	// The stream is allowed again: Verdict finds it by itself.
	cut.Store(false)
	eventually(t, "the stream to be opened again", func() bool { return metric(polled, "verdict_bundle_push_connected 1") })
}
