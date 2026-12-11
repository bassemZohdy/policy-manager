package verdict

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/conformance"
	"github.com/bassemZohdy/policy-manager/core/registry"
	"github.com/bassemZohdy/policy-manager/spec"
	pb "github.com/bassemZohdy/policy-manager/spec/decisionpb"
)

const testKey = "0123456789abcdef0123456789abcdef"

// start runs a Verdict on free loopback ports with in-memory ports.
func start(t *testing.T, env ...string) (*Runtime, *MemorySource, *MemorySink) {
	t.Helper()
	base := []string{
		"PM_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest",
		"PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0",
		"PM_VERDICT_INTERFACES_GRPC_LISTEN=127.0.0.1:0",
		"PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0",
		"PM_VERDICT_SYNC_INTERVAL=1h",
	}
	cfg, err := config.Load(config.Verdict, config.Source{Env: append(base, env...)})
	if err != nil {
		t.Fatal(err)
	}
	src, sink := &MemorySource{}, &MemorySink{}
	rt, err := New(cfg, Options{Source: src, Decisions: sink, Log: io.Discard})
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
	return rt, src, sink
}

func examplePolicy(t *testing.T, name string, version int) map[string]any {
	t.Helper()
	doc, err := spec.ReadDoc("examples/valid/" + name)
	if err != nil {
		t.Fatal(err)
	}
	p := doc.(map[string]any)
	p["version"] = version
	return p
}

func buildBundle(t *testing.T, policies ...map[string]any) []byte {
	t.Helper()
	raw, _, err := bundle.Build("test", policies)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func httpDo(t *testing.T, method, url, key string, body any) (int, map[string]any, http.Header) {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = bytes.NewReader(j)
	}
	req, _ := http.NewRequest(method, url, rd)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	json.Unmarshal(raw, &m)
	return resp.StatusCode, m, resp.Header
}

func errCode(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

// httpTarget runs the conformance vectors end to end through the HTTP
// interface of a running Verdict.
type httpTarget struct {
	t   *testing.T
	rt  *Runtime
	src *MemorySource
	key string
}

func (h *httpTarget) Load(policies []map[string]any, noBundle bool) error {
	if noBundle {
		h.src.Set(nil)
		h.rt.Service().Swap(nil)
		return nil
	}
	raw, _, err := bundle.Build("conformance", policies)
	if err != nil {
		return err
	}
	h.src.Set(raw)
	if result, err := h.rt.SyncOnce(context.Background()); err != nil || (result != "updated" && result != "unchanged") {
		return fmt.Errorf("sync: %s %v", result, err)
	}
	return nil
}

func (h *httpTarget) Decide(request any) (map[string]any, string, error) {
	status, body, _ := httpDo(h.t, "POST", "http://"+h.rt.Addr(InterfaceHTTP)+"/v1/decide", h.key, request)
	if status == http.StatusOK {
		return body, "", nil
	}
	code := errCode(body)
	if code == "" {
		return nil, "", fmt.Errorf("status %d without an error body", status)
	}
	if want := errorModel[code].HTTP; want != status {
		return nil, "", fmt.Errorf("%s was sent with status %d, the error model says %d", code, status, want)
	}
	return nil, code, nil
}

// grpcTarget does the same through the gRPC interface.
type grpcTarget struct {
	httpTarget
	client pb.DecisionServiceClient
}

func (g *grpcTarget) Decide(request any) (map[string]any, string, error) {
	j, _ := json.Marshal(request)
	var req pb.DecideRequest
	if m, ok := request.(map[string]any); ok {
		if v, has := m["version"]; has {
			// protojson reads "4" as the integer 4; a typed client cannot
			// send a string there at all.
			switch v.(type) {
			case int, int64, float64, json.Number:
			default:
				return nil, "", conformance.ErrNotExpressible
			}
		}
	}
	if err := protojson.Unmarshal(j, &req); err != nil {
		// The typed envelope cannot carry this request at all (a policy
		// that is a number, an input that is a list): the caller's own
		// library refuses it before anything is sent.
		return nil, "", conformance.ErrNotExpressible
	}
	ctx := context.Background()
	if g.key != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+g.key)
	}
	resp, err := g.client.Decide(ctx, &req)
	if err != nil {
		code := ErrorCode(err)
		if code == "" {
			return nil, "", err
		}
		return nil, code, nil
	}
	return OutputFromProto(resp), "", nil
}

func dial(t *testing.T, rt *Runtime) pb.DecisionServiceClient {
	t.Helper()
	conn, err := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return pb.NewDecisionServiceClient(conn)
}

// FR-8.8, exit criterion 9: the vectors pass end to end through HTTP and
// through gRPC, with no authentication and with an API key.
func TestInterfaceConformance(t *testing.T) {
	for _, auth := range []string{"none", "apiKey"} {
		env := []string{"PM_VERDICT_INTERFACES_GRPC_ENABLED=true"}
		key := ""
		if auth == "apiKey" {
			key = testKey
			for _, i := range []string{"HTTP", "GRPC"} {
				env = append(env, "PM_VERDICT_INTERFACES_"+i+"_AUTH_MODE=apiKey", "PM_VERDICT_INTERFACES_"+i+"_AUTH_API_KEY="+key)
			}
		}
		rt, src, _ := start(t, env...)
		base := httpTarget{t: t, rt: rt, src: src, key: key}
		t.Run("http/"+auth, func(t *testing.T) {
			rep := conformance.RunPolicyVectors(&base, "cel@1")
			if err := rep.Error(); err != nil {
				t.Fatal(err)
			}
			if rep.Skipped != 0 {
				t.Errorf("the reference interface must express every vector, %d skipped", rep.Skipped)
			}
			t.Logf("%d vectors through HTTP", rep.Cases)
		})
		t.Run("grpc/"+auth, func(t *testing.T) {
			rep := conformance.RunPolicyVectors(&grpcTarget{httpTarget: base, client: dial(t, rt)}, "cel@1")
			if err := rep.Error(); err != nil {
				t.Fatal(err)
			}
			if rep.Skipped > 8 {
				t.Errorf("too many vectors are not expressible in gRPC: %d", rep.Skipped)
			}
			t.Logf("%d vectors through gRPC, %d malformed requests not expressible in the typed envelope", rep.Cases, rep.Skipped)
		})
	}
}

func TestDefaultsBindOnlyHTTPAndOperations(t *testing.T) {
	rt, _, _ := start(t)
	if rt.Addr(InterfaceHTTP) == "" || rt.Addr(InterfaceManagement) == "" {
		t.Error("HTTP and the operations interface are on by default")
	}
	if rt.Addr(InterfaceGRPC) != "" {
		t.Error("gRPC is off by default and must not be bound")
	}
}

// A disabled interface has no open port (FR-8.3).
func TestDisabledInterfaceHasNoOpenPort(t *testing.T) {
	free := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().String()
	}
	httpAddr, mgmtAddr := free(), free()
	rt, _, _ := start(t,
		"PM_VERDICT_INTERFACES_HTTP_ENABLED=false", "PM_VERDICT_INTERFACES_HTTP_LISTEN="+httpAddr,
		"PM_VERDICT_INTERFACES_MANAGEMENT_ENABLED=false", "PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN="+mgmtAddr,
		"PM_VERDICT_INTERFACES_GRPC_ENABLED=true")
	for _, addr := range []string{httpAddr, mgmtAddr} {
		if c, err := net.DialTimeout("tcp", addr, 300*time.Millisecond); err == nil {
			c.Close()
			t.Errorf("%s is open although its interface is disabled", addr)
		}
	}
	if c, err := net.DialTimeout("tcp", rt.Addr(InterfaceGRPC), time.Second); err != nil {
		t.Errorf("gRPC is enabled and must listen: %v", err)
	} else {
		c.Close()
	}
}

func TestStartupRules(t *testing.T) {
	base := "PM_VERDICT_SYNC_URL=http://s/v1/bundles/latest"
	for want, env := range map[string][]string{
		"unknown environment variable PM_VERDICT_INTERFACES_WEBSOCKET_ENABLED": {base, "PM_VERDICT_INTERFACES_WEBSOCKET_ENABLED=true"},
		"not available in this build":                                          {base, "PM_VERDICT_INTERFACES_HTTP_ENDPOINTS_BATCH=true"},
		"no decision interface is enabled":                                     {base, "PM_VERDICT_INTERFACES_HTTP_ENABLED=false"},
	} {
		if _, err := config.Load(config.Verdict, config.Source{Env: env}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("startup must stop with %q, got %v", want, err)
		}
	}
	// An address that cannot be bound stops the start and leaves nothing open.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	cfg, err := config.Load(config.Verdict, config.Source{Env: []string{base, "PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=" + l.Addr().String()}})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := New(cfg, Options{Source: &MemorySource{}, Decisions: Discard{}, Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "interfaces.management.listen") {
		t.Errorf("a port in use must stop the start and name the option, got %v", err)
	}
	if rt.Addr(InterfaceHTTP) != "" {
		t.Error("a failed start must release the interfaces it had bound")
	}
}

func mgmt(t *testing.T, rt *Runtime, path string) (int, map[string]any) {
	status, body, _ := httpDo(t, "GET", "http://"+rt.Addr(InterfaceManagement)+path, "", nil)
	return status, body
}

// FR-4.5, NFR-3, NFR-5: not ready before the first bundle; a bad bundle or
// an unreachable Studio keeps the last-known-good bundle serving.
func TestBundleSyncAndLastKnownGood(t *testing.T) {
	rt, src, _ := start(t)
	url := "http://" + rt.Addr(InterfaceHTTP) + "/v1/decide"
	ask := func() (int, map[string]any) {
		s, b, _ := httpDo(t, "POST", url, "", map[string]any{"policy": "records-access", "input": map[string]any{"action": "read", "user": "u1", "resource": map[string]any{"owner": "u2"}}})
		return s, b
	}

	if s, _ := mgmt(t, rt, "/healthz"); s != 200 {
		t.Errorf("healthz: %d", s)
	}
	rt.SyncOnce(context.Background())
	if s, b := mgmt(t, rt, "/readyz"); s != 503 || b["status"] != "not-ready" {
		t.Errorf("not ready before the first bundle: %d %v", s, b)
	}
	if s, b := ask(); s != 503 || errCode(b) != "NO_BUNDLE" {
		t.Errorf("no bundle must be an explicit error, never an allow: %d %v", s, b)
	}

	v1 := buildBundle(t, examplePolicy(t, "authorization-records-access.yaml", 1))
	src.Set(v1)
	if r, err := rt.SyncOnce(context.Background()); r != "updated" || err != nil {
		t.Fatalf("sync: %s %v", r, err)
	}
	s, ready := mgmt(t, rt, "/readyz")
	if s != 200 || ready["bundle"] != bundle.Hash(v1) {
		t.Errorf("ready with the bundle hash: %d %v", s, ready)
	}
	s, out := ask()
	trace, _ := out["trace"].(map[string]any)
	if s != 200 || out["outcome"] != "DENY" || trace["defaultApplied"] != true || trace["bundle"] != bundle.Hash(v1) {
		t.Fatalf("default deny with the trace saying so: %d %v", s, out)
	}
	if r, _ := rt.SyncOnce(context.Background()); r != "unchanged" {
		t.Errorf("an unchanged bundle is not downloaded again: %s", r)
	}

	bad := map[string][]byte{
		"truncated": v1[:len(v1)/2],
		"garbage":   []byte("not a bundle"),
		"tampered":  append(append([]byte{}, v1[:len(v1)-20]...), bytes.Repeat([]byte{0}, 20)...),
	}
	for name, raw := range bad {
		src.Set(raw)
		if r, err := rt.SyncOnce(context.Background()); r != "rejected" || err == nil {
			t.Errorf("%s bundle: want rejected, got %s %v", name, r, err)
		}
		if _, out := ask(); out["trace"].(map[string]any)["bundle"] != bundle.Hash(v1) {
			t.Errorf("%s bundle: the last-known-good bundle must keep serving", name)
		}
	}
	if s, b := mgmt(t, rt, "/readyz"); s != 200 || b["lastSyncError"] == nil {
		t.Errorf("still ready, with the sync error reported: %d %v", s, b)
	}

	// Studio down.
	src.Fail(errors.New("connection refused"))
	if r, _ := rt.SyncOnce(context.Background()); r != "failed" {
		t.Errorf("want failed, got %s", r)
	}
	if s, out := ask(); s != 200 || out["outcome"] != "DENY" {
		t.Errorf("Verdict must keep answering while Studio is down: %d %v", s, out)
	}

	// A good new bundle is picked up, atomically.
	v2 := buildBundle(t, examplePolicy(t, "authorization-records-access.yaml", 2))
	src.Set(v2)
	rt.SyncOnce(context.Background())
	if _, out := ask(); out["trace"].(map[string]any)["version"] != float64(2) {
		t.Errorf("the new bundle must be active: %v", out)
	}
	_, metricsBody := func() (int, string) {
		resp, err := http.Get("http://" + rt.Addr(InterfaceManagement) + "/metrics")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}()
	for _, want := range []string{
		`verdict_bundle_sync_total{result="rejected"} 3`, `verdict_bundle_sync_total{result="failed"} 1`,
		`verdict_decisions_total{interface="http",policy="records-access",status="FIRED"}`,
		`verdict_request_errors_total{interface="http",code="NO_BUNDLE"} 1`,
		`verdict_bundle_info{hash="` + bundle.Hash(v2) + `"`, `verdict_decision_duration_seconds_bucket{interface="http",le="+Inf"}`, "verdict_ready 1",
	} {
		if !strings.Contains(metricsBody, want) {
			t.Errorf("metrics should contain %s\n%s", want, metricsBody)
		}
	}
}

// Decisions under a bundle swap: every answer comes entirely from one
// bundle, and no request fails.
func TestAtomicSwapUnderLoad(t *testing.T) {
	rt, src, _ := start(t, "PM_VERDICT_DECISION_LOG_SINK=discard")
	bundles := [][]byte{buildBundle(t, examplePolicy(t, "authorization-records-access.yaml", 1)), buildBundle(t, examplePolicy(t, "authorization-records-access.yaml", 2))}
	hashes := map[string]float64{bundle.Hash(bundles[0]): 1, bundle.Hash(bundles[1]): 2}
	src.Set(bundles[0])
	rt.SyncOnce(context.Background())
	url := "http://" + rt.Addr(InterfaceHTTP) + "/v1/decide"
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				s, out, _ := httpDo(t, "POST", url, "", map[string]any{"policy": "records-access", "input": map[string]any{"action": "read", "user": "u", "resource": map[string]any{"owner": "u"}}})
				tr, _ := out["trace"].(map[string]any)
				if s != 200 || out["outcome"] != "ALLOW" || hashes[fmt.Sprint(tr["bundle"])] != tr["version"] {
					t.Errorf("inconsistent answer during a swap: %d %v", s, out)
					return
				}
			}
		}()
	}
	for i := 0; i < 40; i++ {
		src.Set(bundles[i%2])
		rt.SyncOnce(context.Background())
	}
	close(stop)
	wg.Wait()
}

func TestHTTPErrorsAndAuthentication(t *testing.T) {
	rt, src, _ := start(t, "PM_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "PM_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="+testKey, "PM_VERDICT_INTERFACES_HTTP_MAX_REQUEST_BYTES=2048")
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	rt.SyncOnce(context.Background())
	base := "http://" + rt.Addr(InterfaceHTTP)
	good := map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}}
	errSchema, _ := spec.Schema(spec.ErrorSchema)
	for name, c := range map[string]struct {
		method, path, key string
		body              any
		status            int
		code              string
	}{
		"no key":         {"POST", "/v1/decide", "", good, 401, "UNAUTHENTICATED"},
		"wrong key":      {"POST", "/v1/decide", "wrong-key-wrong-key-wrong", good, 401, "UNAUTHENTICATED"},
		"oversize":       {"POST", "/v1/decide", testKey, map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": strings.Repeat("x", 4096)}}, 413, "REQUEST_TOO_LARGE"},
		"not JSON":       {"POST", "/v1/decide", testKey, []byte("{"), 400, "MALFORMED_REQUEST"},
		"unknown policy": {"POST", "/v1/decide", testKey, map[string]any{"policy": "nope", "input": map[string]any{}}, 404, "POLICY_NOT_FOUND"},
		"wrong method":   {"GET", "/v1/decide", testKey, nil, 405, "METHOD_NOT_ALLOWED"},
		"unknown route":  {"POST", "/v2/decide", testKey, good, 404, "NOT_FOUND"},
		"ops on decide":  {"GET", "/metrics", testKey, nil, 404, "NOT_FOUND"},
	} {
		status, body, _ := httpDo(t, c.method, base+c.path, c.key, c.body)
		if status != c.status || errCode(body) != c.code {
			t.Errorf("%s: want %d %s, got %d %v", name, c.status, c.code, status, body)
		}
		if err := errSchema.Validate(body); err != nil {
			t.Errorf("%s: the error body violates spec/error.schema.json: %v", name, err)
		}
	}
	if s, out, _ := httpDo(t, "POST", base+"/v1/decide", testKey, good); s != 200 || out["outcome"] != "ALLOW" {
		t.Errorf("with the key: %d %v", s, out)
	}
}

func TestDecideEndpointSwitchAndGRPCErrors(t *testing.T) {
	rt, src, _ := start(t, "PM_VERDICT_INTERFACES_HTTP_ENDPOINTS_DECIDE=false", "PM_VERDICT_INTERFACES_GRPC_ENABLED=true",
		"PM_VERDICT_INTERFACES_GRPC_AUTH_MODE=apiKey", "PM_VERDICT_INTERFACES_GRPC_AUTH_API_KEY="+testKey, "PM_VERDICT_INTERFACES_GRPC_MAX_REQUEST_BYTES=2048")
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	rt.SyncOnce(context.Background())
	if s, b, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": "x", "input": map[string]any{}}); s != 404 || errCode(b) != "ENDPOINT_DISABLED" {
		t.Errorf("a switched-off endpoint: %d %v", s, b)
	}
	g := &grpcTarget{httpTarget: httpTarget{t: t, rt: rt, src: src}, client: dial(t, rt)}
	if _, code, err := g.Decide(map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "x"}}); code != "UNAUTHENTICATED" {
		t.Errorf("gRPC without the key: %q %v", code, err)
	}
	g.key = testKey
	if _, code, err := g.Decide(map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": strings.Repeat("x", 4096)}}); code != "REQUEST_TOO_LARGE" {
		t.Errorf("gRPC oversize: %q %v", code, err)
	}
	out, code, err := g.Decide(map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}})
	if err != nil || code != "" || out["outcome"] != "DENY" {
		t.Errorf("gRPC decide: %v %q %v", out, code, err)
	}
}

// FR-5.1, FR-8.9: every decision leaves a record that names the interface.
func TestDecisionLog(t *testing.T) {
	rt, src, sink := start(t, "PM_VERDICT_INTERFACES_GRPC_ENABLED=true")
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 3)))
	rt.SyncOnce(context.Background())
	h := &httpTarget{t: t, rt: rt, src: src}
	g := &grpcTarget{httpTarget: *h, client: dial(t, rt)}
	req := map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}}
	viaHTTP, _, _ := h.Decide(req)
	viaGRPC, _, _ := g.Decide(req)
	if viaHTTP["trace"].(map[string]any)["bundle"] != viaGRPC["trace"].(map[string]any)["bundle"] {
		t.Error("HTTP and gRPC must name the same bundle")
	}
	if diff := conformance.CompareOutput(conformance.StripInformational(viaHTTP), viaGRPC); diff != "" {
		t.Errorf("HTTP and gRPC must give the same output: %s", diff)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt.Shutdown(ctx)
	recs := sink.Records()
	if len(recs) != 2 {
		t.Fatalf("want 2 records, got %d", len(recs))
	}
	seen := map[string]bool{}
	for _, r := range recs {
		seen[r.Interface] = true
		if r.Policy != "agent-tool-guardrail" || r.Version != 3 || !strings.HasPrefix(r.Bundle, "sha256:") || r.Output.Outcome != "DENY" || r.Input["tool"] != "send_email" || r.Time == "" || r.Caller == "" {
			t.Errorf("incomplete record: %+v", r)
		}
	}
	if !seen["http"] || !seen["grpc"] {
		t.Errorf("records must name the interface: %v", seen)
	}
}

// FEAT-004.8, exit criterion 7: operational settings never change a
// decision. Two instances with different settings give identical outputs
// for every vector.
func TestOperationalSettingsNeverChangeDecisions(t *testing.T) {
	a, srcA, _ := start(t)
	b, srcB, _ := start(t,
		"PM_VERDICT_LOG_LEVEL=debug", "PM_VERDICT_LOG_FORMAT=text", "PM_VERDICT_DECISION_LOG_SINK=discard", "PM_VERDICT_DECISION_LOG_INCLUDE_INPUT=false",
		"PM_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "PM_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="+testKey,
		"PM_VERDICT_INTERFACES_HTTP_REQUEST_TIMEOUT=30s", "PM_VERDICT_INTERFACES_HTTP_MAX_REQUEST_BYTES=4194304",
		"PM_VERDICT_INTERFACES_GRPC_ENABLED=true", "PM_VERDICT_LIMITS_MAX_BUNDLE_BYTES=1048576", "PM_VERDICT_SYNC_TIMEOUT=1s")
	ta, tb := &httpTarget{t: t, rt: a, src: srcA}, &httpTarget{t: t, rt: b, src: srcB, key: testKey}
	rep := conformance.Compare(ta, tb, "cel@1")
	if rep.Compared < 90 || len(rep.Differences) != 0 {
		t.Errorf("%d compared, differences: %v", rep.Compared, rep.Differences)
	}
}

func TestSecretsAreMaskedInTheStartupLog(t *testing.T) {
	cfg, err := config.Load(config.Verdict, config.Source{Env: []string{
		"PM_VERDICT_SYNC_URL=http://s/b", "PM_VERDICT_SYNC_API_KEY=" + testKey, "PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_MANAGEMENT_ENABLED=false",
	}})
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	rt, err := New(cfg, Options{Source: &MemorySource{}, Decisions: Discard{}, Log: &log})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	rt.Shutdown(context.Background())
	if strings.Contains(log.String(), testKey) || !strings.Contains(log.String(), "effective configuration") {
		t.Errorf("the effective configuration is logged with secrets masked:\n%s", log.String())
	}
}

// The HTTP adapter of the BundleSource port against a stub bundle endpoint.
func TestHTTPSource(t *testing.T) {
	raw := buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1))
	tag := `"` + bundle.Hash(raw) + `"`
	state := "ok"
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/bundles/latest", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer "+testKey:
			w.WriteHeader(401)
		case state == "none":
			w.WriteHeader(404)
			w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"nothing published"}}`))
		case state == "wrong-hash":
			w.Header().Set("X-Bundle-Hash", "sha256:"+strings.Repeat("0", 64))
			w.Write(raw)
		case r.Header.Get("If-None-Match") == tag:
			w.WriteHeader(304)
		default:
			w.Header().Set("ETag", tag)
			w.Header().Set("X-Bundle-Hash", bundle.Hash(raw))
			w.Write(raw)
		}
	})
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	defer srv.Close()
	url := "http://" + l.Addr().String() + "/v1/bundles/latest"

	run := func(key string, max int64) *Runtime {
		cfg, err := config.Load(config.Verdict, config.Source{Env: []string{
			"PM_VERDICT_SYNC_URL=" + url, "PM_VERDICT_SYNC_API_KEY=" + key, "PM_VERDICT_SYNC_INTERVAL=1h", fmt.Sprintf("PM_VERDICT_LIMITS_MAX_BUNDLE_BYTES=%d", max),
			"PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_MANAGEMENT_ENABLED=false", "PM_VERDICT_DECISION_LOG_SINK=discard",
		}})
		if err != nil {
			t.Fatal(err)
		}
		rt, err := New(cfg, Options{Log: io.Discard})
		if err != nil {
			t.Fatal(err)
		}
		return rt
	}
	ctx := context.Background()
	rt := run(testKey, 1<<20)
	state = "none"
	if r, err := rt.SyncOnce(ctx); r != "none" || err != nil {
		t.Errorf("nothing published: %s %v", r, err)
	}
	state = "wrong-hash"
	if r, _ := rt.SyncOnce(ctx); r != "rejected" || rt.Service().Bundle() != nil {
		t.Errorf("a bundle that does not match its announced hash: %s", r)
	}
	state = "ok"
	if r, err := rt.SyncOnce(ctx); r != "updated" || err != nil {
		t.Errorf("first pull: %s %v", r, err)
	}
	if r, _ := rt.SyncOnce(ctx); r != "unchanged" {
		t.Errorf("conditional request: %s", r)
	}
	if r, err := run("another-key-another-key", 1<<20).SyncOnce(ctx); r != "failed" || !strings.Contains(fmt.Sprint(err), "401") {
		t.Errorf("wrong key: %s %v", r, err)
	}
	if r, err := run(testKey, 1024).SyncOnce(ctx); r != "rejected" || !strings.Contains(fmt.Sprint(err), "larger than the limit") {
		t.Errorf("oversize bundle: %s %v", r, err)
	}
}

func TestEngineImplementationIsSelectedThroughTheRegistry(t *testing.T) {
	rt, _, _ := start(t)
	reg, _ := registry.Default()
	if e, ok := rt.engines.EngineFor("cel@1"); !ok || e.Capabilities().Implementation != reg.Selected("cel@1") {
		t.Error("Verdict must use the registry's selected implementation")
	}
	_ = filepath.Join
}
