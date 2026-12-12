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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/conformance"
	"github.com/bassemZohdy/policy-manager/core/registry"
	"github.com/bassemZohdy/policy-manager/core/sign"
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
	rt, err := New(cfg, Options{Source: src, Decisions: sink, Log: io.Discard, Evaluators: conformance.Evaluators()})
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
	return httpDoWith(t, http.DefaultClient, method, url, key, body)
}

func httpDoWith(t *testing.T, client *http.Client, method, url, key string, body any) (int, map[string]any, http.Header) {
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
	resp, err := client.Do(req)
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
	t      *testing.T
	rt     *Runtime
	src    *MemorySource
	key    string
	client *http.Client // nil: plain HTTP with the default client
	base   string       // when set, the address to call with client, for example over a Unix socket
}

func (h *httpTarget) post(path string, body any) (int, map[string]any, http.Header) {
	if h.base != "" {
		return httpDoWith(h.t, h.client, "POST", h.base+path, h.key, body)
	}
	if h.client != nil {
		return httpDoWith(h.t, h.client, "POST", "https://"+h.rt.Addr(InterfaceHTTP)+path, h.key, body)
	}
	return httpDo(h.t, "POST", "http://"+h.rt.Addr(InterfaceHTTP)+path, h.key, body)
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
	status, body, _ := h.post("/v1/decide", request)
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

// typed converts a vector request to the protobuf request, or reports that
// the typed envelope cannot carry it.
func typed(request any) (*pb.DecideRequest, error) {
	j, _ := json.Marshal(request)
	var req pb.DecideRequest
	if m, ok := request.(map[string]any); ok {
		if v, has := m["version"]; has {
			// protojson reads "4" as the integer 4; a typed client cannot
			// send a string there at all.
			switch v.(type) {
			case int, int64, float64, json.Number:
			default:
				return nil, conformance.ErrNotExpressible
			}
		}
	}
	if err := protojson.Unmarshal(j, &req); err != nil {
		// The typed envelope cannot carry this request at all (a policy
		// that is a number, an input that is a list): the caller's own
		// library refuses it before anything is sent.
		return nil, conformance.ErrNotExpressible
	}
	return &req, nil
}

func (g *grpcTarget) ctx() context.Context {
	if g.key != "" {
		return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+g.key)
	}
	return context.Background()
}

func (g *grpcTarget) Decide(request any) (map[string]any, string, error) {
	req, err := typed(request)
	if err != nil {
		return nil, "", err
	}
	resp, err := g.client.Decide(g.ctx(), req)
	if err != nil {
		code := ErrorCode(err)
		if code == "" {
			return nil, "", err
		}
		return nil, code, nil
	}
	return OutputFromProto(resp), "", nil
}

// httpBatchTarget and grpcBatchTarget send every vector as a batch of one,
// so the batch path must answer exactly as the single path does.
type httpBatchTarget struct{ httpTarget }

func (h *httpBatchTarget) Decide(request any) (map[string]any, string, error) {
	status, m, _ := h.post("/v1/decide/batch", map[string]any{"requests": []any{request}})
	if status != 200 {
		if c := errCode(m); c != "" {
			return nil, c, nil
		}
		return nil, "", fmt.Errorf("batch answered %d: %v", status, m)
	}
	results, _ := m["results"].([]any)
	if len(results) != 1 {
		return nil, "", fmt.Errorf("a batch of one must have one result: %v", m)
	}
	r := results[0].(map[string]any)
	if e, ok := r["error"].(map[string]any); ok {
		return nil, e["code"].(string), nil
	}
	return r["output"].(map[string]any), "", nil
}

type grpcBatchTarget struct{ grpcTarget }

func (g *grpcBatchTarget) Decide(request any) (map[string]any, string, error) {
	req, err := typed(request)
	if err != nil {
		return nil, "", err
	}
	resp, err := g.client.DecideBatch(g.ctx(), &pb.DecideBatchRequest{Requests: []*pb.DecideRequest{req}})
	if err != nil {
		code := ErrorCode(err)
		if code == "" {
			return nil, "", err
		}
		return nil, code, nil
	}
	if len(resp.GetResults()) != 1 {
		return nil, "", fmt.Errorf("a batch of one must have one result: %v", resp)
	}
	if e := resp.Results[0].GetError(); e != nil {
		return nil, e.GetCode(), nil
	}
	return OutputFromProto(resp.Results[0].GetOutput()), "", nil
}

func dial(t *testing.T, rt *Runtime) pb.DecisionServiceClient {
	t.Helper()
	return dialWith(t, rt, insecure.NewCredentials())
}

func dialWith(t *testing.T, rt *Runtime, creds credentials.TransportCredentials) pb.DecisionServiceClient {
	t.Helper()
	conn, err := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(creds))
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
		"adapters.guardrail needs a policy":                                    {base, "PM_VERDICT_INTERFACES_HTTP_ADAPTERS_GUARDRAIL=true"},
		"adapters.authzen needs a policy":                                      {base, "PM_VERDICT_INTERFACES_HTTP_ADAPTERS_AUTHZEN=true"},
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
		// FR-5.6: the record names the rule the answer came from.
		if strings.Join(r.DecidedBy, " ") != "block-external-email" {
			t.Errorf("%s: decided by %v", r.Interface, r.DecidedBy)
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

// FR-3.5: Verdict can start from a local bundle file, with no bundle
// endpoint at all or while the endpoint is unreachable, and can keep the
// file up to date for the next start.
func TestStartFromBundleFile(t *testing.T) {
	v1 := buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1))
	v2 := buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 2))
	dir := t.TempDir()
	file := filepath.Join(dir, "bundle.tar.gz")
	listen := []string{"PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0", "PM_VERDICT_SYNC_INTERVAL=1h"}
	build := func(src BundleSource, env ...string) (*Runtime, error) {
		cfg, err := config.Load(config.Verdict, config.Source{Env: append(append([]string{}, listen...), env...)})
		if err != nil {
			t.Fatal(err)
		}
		rt, err := New(cfg, Options{Source: src, Decisions: Discard{}, Log: io.Discard})
		if err != nil {
			t.Fatal(err)
		}
		if err := rt.Start(context.Background()); err != nil {
			return nil, err
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			rt.Shutdown(ctx)
		})
		return rt, nil
	}
	version := func(rt *Runtime) any {
		s, out, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}})
		if s != 200 {
			return fmt.Sprintf("status %d %s", s, errCode(out))
		}
		return out["trace"].(map[string]any)["version"]
	}

	// No endpoint and no file: nothing to serve, so startup stops.
	if _, err := build(nil, "PM_VERDICT_SYNC_BUNDLE_FILE="+file); err == nil || !strings.Contains(err.Error(), "sync.bundleFile") {
		t.Errorf("file only and the file is missing: %v", err)
	}
	// No endpoint and a damaged file: the same.
	os.WriteFile(file, v1[:len(v1)/2], 0o600)
	if _, err := build(nil, "PM_VERDICT_SYNC_BUNDLE_FILE="+file); err == nil {
		t.Error("file only and the file is damaged: startup must stop")
	}

	// File only: ready at once, answers, and never polls.
	os.WriteFile(file, v1, 0o600)
	airgapped, err := build(nil, "PM_VERDICT_SYNC_BUNDLE_FILE="+file)
	if err != nil {
		t.Fatal(err)
	}
	if s, b := mgmt(t, airgapped, "/readyz"); s != 200 || b["policies"] != float64(1) {
		t.Errorf("a Verdict started from a file is ready: %d %v", s, b)
	}
	if v := version(airgapped); v != float64(1) {
		t.Errorf("decision from the bundle file: %v", v)
	}
	if r, err := airgapped.SyncOnce(context.Background()); r != "none" || err != nil {
		t.Errorf("without an endpoint there is nothing to poll: %s %v", r, err)
	}

	// Endpoint down at boot: the file answers, and the failure is visible.
	src := &MemorySource{}
	src.Fail(errors.New("connection refused"))
	rt, err := build(src, "PM_VERDICT_SYNC_URL=http://unused.invalid/b", "PM_VERDICT_SYNC_BUNDLE_FILE="+file, "PM_VERDICT_SYNC_SAVE_BUNDLE=true")
	if err != nil {
		t.Fatal(err)
	}
	rt.SyncOnce(context.Background())
	if s, b := mgmt(t, rt, "/readyz"); s != 200 || b["lastSyncError"] == nil {
		t.Errorf("ready from the file while the endpoint is down: %d %v", s, b)
	}
	if v := version(rt); v != float64(1) {
		t.Errorf("decision while the endpoint is down: %v", v)
	}
	// The endpoint comes back with a newer bundle: it replaces the file's,
	// and the file is rewritten for the next start.
	src.Set(v2)
	if r, err := rt.SyncOnce(context.Background()); r != "updated" || err != nil {
		t.Fatalf("sync after the endpoint is back: %s %v", r, err)
	}
	if v := version(rt); v != float64(2) {
		t.Errorf("decision after the sync: %v", v)
	}
	if saved, err := os.ReadFile(file); err != nil || !bytes.Equal(saved, v2) {
		t.Errorf("the saved file must be the active bundle, byte for byte: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".bundle-*")); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
	// A rejected bundle never reaches the file.
	src.Set(v1[:len(v1)/2])
	if r, _ := rt.SyncOnce(context.Background()); r != "rejected" {
		t.Errorf("damaged bundle: %s", r)
	}
	if saved, _ := os.ReadFile(file); !bytes.Equal(saved, v2) {
		t.Error("a rejected bundle must not replace the saved file")
	}

	// With an endpoint, a damaged file does not stop startup: Verdict is
	// not ready until the endpoint provides a bundle.
	bad := filepath.Join(dir, "bad.tar.gz")
	os.WriteFile(bad, []byte("not a bundle"), 0o600)
	waiting, err := build(&MemorySource{}, "PM_VERDICT_SYNC_URL=http://unused.invalid/b", "PM_VERDICT_SYNC_BUNDLE_FILE="+bad)
	if err != nil {
		t.Fatalf("a damaged file with an endpoint configured must not stop startup: %v", err)
	}
	if s, _ := mgmt(t, waiting, "/readyz"); s != 503 {
		t.Errorf("not ready without a good bundle: %d", s)
	}
}

// FR-4.6, FR-8.11: a batch answers every entry exactly as a single decide
// does. The conformance vectors pass through the batch path of both
// interfaces, and the batch-only rules hold: order, one error per failing
// entry, one bundle for the whole batch, the size limit, and the switches.
func TestBatchDecide(t *testing.T) {
	on := []string{"PM_VERDICT_INTERFACES_GRPC_ENABLED=true", "PM_VERDICT_INTERFACES_HTTP_ENDPOINTS_BATCH=true", "PM_VERDICT_INTERFACES_GRPC_ENDPOINTS_BATCH=true", "PM_VERDICT_LIMITS_MAX_BATCH_ITEMS=5"}
	rt, src, sink := start(t, on...)
	base := httpTarget{t: t, rt: rt, src: src}
	client := dial(t, rt)
	t.Run("vectors/http", func(t *testing.T) {
		rep := conformance.RunPolicyVectors(&httpBatchTarget{base}, "cel@1")
		if err := rep.Error(); err != nil {
			t.Fatal(err)
		}
		if rep.Skipped != 0 {
			t.Errorf("%d vectors skipped", rep.Skipped)
		}
	})
	t.Run("vectors/grpc", func(t *testing.T) {
		rep := conformance.RunPolicyVectors(&grpcBatchTarget{grpcTarget{httpTarget: base, client: client}}, "cel@1")
		if err := rep.Error(); err != nil {
			t.Fatal(err)
		}
		if rep.Skipped > 8 {
			t.Errorf("%d vectors skipped", rep.Skipped)
		}
	})

	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1), examplePolicy(t, "business-rule-transfer-fee.yaml", 1)))
	if r, err := rt.SyncOnce(context.Background()); r != "updated" {
		t.Fatal(r, err)
	}
	batchURL := "http://" + rt.Addr(InterfaceHTTP) + "/v1/decide/batch"
	requests := []any{
		map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}},
		map[string]any{"policy": "no-such-policy", "input": map[string]any{}},
		map[string]any{"policy": "transfer-fee", "input": map[string]any{"amount": 200, "tier": "standard"}},
		map[string]any{"policy": "agent-tool-guardrail"}, // malformed: no input
		map[string]any{"policy": "agent-tool-guardrail", "version": 9, "input": map[string]any{"tool": "search"}},
	}
	before := len(sink.Records())
	status, m, _ := httpDo(t, "POST", batchURL, "", map[string]any{"requests": requests})
	if status != 200 {
		t.Fatalf("batch: %d %v", status, m)
	}
	raw, _ := json.Marshal(m)
	schema, err := spec.Schema(spec.BatchResponseSchema)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := spec.Decode("response.json", raw); schema.Validate(v) != nil {
		t.Errorf("the response does not match the batch response schema: %v\n%s", schema.Validate(v), raw)
	}
	results := m["results"].([]any)
	want := []string{"DENY", "POLICY_NOT_FOUND", "2.5", "MALFORMED_REQUEST", "VERSION_NOT_FOUND"}
	if len(results) != len(want) {
		t.Fatalf("%d results for %d requests", len(results), len(want))
	}
	hashes := map[any]bool{}
	for i, r := range results {
		r := r.(map[string]any)
		got := ""
		if e, ok := r["error"].(map[string]any); ok {
			got = e["code"].(string)
		} else {
			out := r["output"].(map[string]any)
			got = fmt.Sprint(out["outcome"])
			hashes[out["trace"].(map[string]any)["bundle"]] = true
		}
		if got != want[i] {
			t.Errorf("result %d: got %s, want %s", i, got, want[i])
		}
	}
	if len(hashes) != 1 {
		t.Errorf("every result of a batch comes from one bundle: %v", hashes)
	}
	// Each entry is the same as the single decide for that request.
	for i, req := range requests {
		_, single, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+"/v1/decide", "", req)
		r := results[i].(map[string]any)
		var batched any = r["output"]
		if r["error"] != nil {
			batched = map[string]any{"error": r["error"]}
		}
		a, _ := json.Marshal(single)
		b, _ := json.Marshal(batched)
		if string(a) != string(b) {
			t.Errorf("request %d: single and batch differ:\n%s\n%s", i, a, b)
		}
	}
	// Every decided entry is logged and counted as a decision of its own.
	eventually := time.Now().Add(2 * time.Second)
	for len(sink.Records()) < before+2+2 && time.Now().Before(eventually) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := len(sink.Records()) - before; n != 4 { // 2 from the batch, 2 from the single decides above
		t.Errorf("decision records: %d, want 4", n)
	}
	_, metrics := mgmtRaw(t, rt, "/metrics")
	for _, line := range []string{`verdict_batches_total{interface="http"} `, `verdict_request_errors_total{interface="http",code="POLICY_NOT_FOUND"} `} {
		if !strings.Contains(metrics, line) {
			t.Errorf("metrics lack %s", line)
		}
	}

	// The same batch through gRPC.
	var typedReqs []*pb.DecideRequest
	for i, r := range requests {
		if i == 3 {
			typedReqs = append(typedReqs, &pb.DecideRequest{Policy: "agent-tool-guardrail"})
			continue
		}
		req, err := typed(r)
		if err != nil {
			t.Fatal(err)
		}
		typedReqs = append(typedReqs, req)
	}
	resp, err := client.DecideBatch(context.Background(), &pb.DecideBatchRequest{Requests: typedReqs})
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range resp.GetResults() {
		got := r.GetError().GetCode()
		if out := r.GetOutput(); out != nil {
			got = fmt.Sprint(out.GetOutcome().AsInterface())
		}
		if got != want[i] {
			t.Errorf("gRPC result %d: got %s, want %s", i, got, want[i])
		}
	}

	// Whole-call failures.
	for name, body := range map[string]any{
		"no requests":         map[string]any{"requests": []any{}},
		"over the limit":      map[string]any{"requests": []any{1, 2, 3, 4, 5, 6}},
		"not the envelope":    []any{requests[0]},
		"an unknown field":    map[string]any{"requests": requests[:1], "atomic": true},
		"requests not a list": map[string]any{"requests": requests[0]},
	} {
		if s, m, _ := httpDo(t, "POST", batchURL, "", body); s != 400 || errCode(m) != "MALFORMED_REQUEST" {
			t.Errorf("%s: %d %v", name, s, m)
		}
	}
	if _, err := client.DecideBatch(context.Background(), &pb.DecideBatchRequest{}); ErrorCode(err) != "MALFORMED_REQUEST" {
		t.Errorf("an empty gRPC batch: %v", err)
	}
	if _, err := client.DecideBatch(context.Background(), &pb.DecideBatchRequest{Requests: append(typedReqs, typedReqs[0])}); ErrorCode(err) != "MALFORMED_REQUEST" {
		t.Errorf("a gRPC batch over the limit: %v", err)
	}

	// Off by default on both interfaces, while single decide stays on.
	off, offSrc, _ := start(t, "PM_VERDICT_INTERFACES_GRPC_ENABLED=true")
	offSrc.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)))
	off.SyncOnce(context.Background())
	if s, m, _ := httpDo(t, "POST", "http://"+off.Addr(InterfaceHTTP)+"/v1/decide/batch", "", map[string]any{"requests": requests[:1]}); s != 404 || errCode(m) != "ENDPOINT_DISABLED" {
		t.Errorf("HTTP batch is off by default: %d %v", s, m)
	}
	if _, err := dial(t, off).DecideBatch(context.Background(), &pb.DecideBatchRequest{Requests: typedReqs[:1]}); ErrorCode(err) != "ENDPOINT_DISABLED" || status2(err) != "Unimplemented" {
		t.Errorf("gRPC batch is off by default: %v", err)
	}
	if s, _, _ := httpDo(t, "POST", "http://"+off.Addr(InterfaceHTTP)+"/v1/decide", "", requests[0]); s != 200 {
		t.Errorf("single decide stays on: %d", s)
	}
}

func status2(err error) string { return status.Code(err).String() }

func mgmtRaw(t *testing.T, rt *Runtime, path string) (int, string) {
	t.Helper()
	resp, err := http.Get("http://" + rt.Addr(InterfaceManagement) + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// NFR-5 for batches: while bundles are being swapped, every result of one
// batch still comes from one bundle.
func TestBatchUsesOneBundleDuringSwaps(t *testing.T) {
	rt, src, _ := start(t, "PM_VERDICT_INTERFACES_HTTP_ENDPOINTS_BATCH=true", "PM_VERDICT_DECISION_LOG_SINK=discard")
	bundles := [][]byte{
		buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1)),
		buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 2)),
	}
	src.Set(bundles[0])
	rt.SyncOnce(context.Background())
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; ; i++ {
			select {
			case <-stop:
				return
			default:
				src.Set(bundles[i%2])
				rt.SyncOnce(context.Background())
			}
		}
	}()
	req := map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}}
	body := map[string]any{"requests": []any{req, req, req, req, req, req, req, req}}
	seen := map[any]bool{}
	for i := 0; i < 150; i++ {
		s, m, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+"/v1/decide/batch", "", body)
		if s != 200 {
			t.Fatalf("batch during swaps: %d %v", s, m)
		}
		versions := map[any]bool{}
		for _, r := range m["results"].([]any) {
			versions[r.(map[string]any)["output"].(map[string]any)["trace"].(map[string]any)["version"]] = true
		}
		if len(versions) != 1 {
			t.Fatalf("one batch mixed bundle versions: %v", versions)
		}
		for v := range versions {
			seen[v] = true
		}
	}
	close(stop)
	wg.Wait()
	if len(seen) != 2 {
		t.Logf("only %d of the 2 versions were observed; the swap raced too rarely to prove much", len(seen))
	}
}

// FR-5.3: a value a policy redacts never reaches a decision sink, on any
// interface, single or batch, while the caller still receives everything.
func TestRedactedFieldsNeverReachASink(t *testing.T) {
	const secret, token = "4111-1111-1111-1111", "tok_5ecr3t_value"
	policy := map[string]any{
		"id": "card-check", "version": 1, "scope": map[string]any{"kind": "payment"},
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"amount": map[string]any{"type": "number"}}},
		"language":    "cel@1",
		"outcomeType": map[string]any{"kind": "value", "schema": map[string]any{"type": "object"}},
		"body": map[string]any{"kind": "rule", "id": "echo", "when": "input.amount < 1000.0",
			"then": map[string]any{"outcomeExpr": `{"approved": true, "last4": input.card.number, "limit": 1000}`, "reason": "card " + secret + " approved",
				"obligations": []any{map[string]any{"type": "notify", "to": secret}}}},
		"default": "none", "onIndeterminate": "error", "mode": "enforce",
		"log": map[string]any{"redact": []any{"/input/card/number", "/input/items/*/token", "/input/missing/deeper", "/output/outcome/last4", "/output/reason", "/output/obligations/*/to"}},
	}
	open := examplePolicy(t, "guardrail-agent-tool.yaml", 1)
	rt, src, _ := start(t, "PM_VERDICT_INTERFACES_GRPC_ENABLED=true", "PM_VERDICT_INTERFACES_HTTP_ENDPOINTS_BATCH=true", "PM_VERDICT_INTERFACES_GRPC_ENDPOINTS_BATCH=true")
	// A sink that sees exactly the bytes a JSON-lines sink would write.
	var lines bytes.Buffer
	rt.dlog.close()
	rt.dlog = newDecisionLog(&JSONLines{W: &lines}, true, func() {})
	src.Set(buildBundle(t, policy, open))
	rt.SyncOnce(context.Background())

	input := func() map[string]any {
		return map[string]any{"amount": 10, "card": map[string]any{"number": secret, "brand": "visa"},
			"items": []any{map[string]any{"sku": "a", "token": token}, map[string]any{"sku": "b", "token": token}}}
	}
	req := map[string]any{"policy": "card-check", "input": input()}
	// An input that fails evaluation: the engine's message must not carry values into the log either.
	failing := map[string]any{"policy": "card-check", "input": map[string]any{"amount": 10, "card": map[string]any{"brand": "visa"}, "items": []any{map[string]any{"token": token}}}}
	h := &httpTarget{t: t, rt: rt, src: src}
	g := &grpcTarget{httpTarget: *h, client: dial(t, rt)}
	targets := map[string]interface {
		Decide(any) (map[string]any, string, error)
	}{"http": h, "grpc": g, "http batch": &httpBatchTarget{*h}, "grpc batch": &grpcBatchTarget{*g}}
	for name, target := range targets {
		out, code, err := target.Decide(req)
		if err != nil || code != "" {
			t.Fatalf("%s: %v %s", name, err, code)
		}
		// The caller receives the real values: redaction is about the log only.
		if out["outcome"].(map[string]any)["last4"] != secret || out["reason"] != "card "+secret+" approved" || out["obligations"].([]any)[0].(map[string]any)["to"] != secret {
			t.Errorf("%s: the caller must receive the full output: %v", name, out)
		}
		if out, _, _ := target.Decide(failing); out["status"] != "INDETERMINATE" {
			t.Errorf("%s: the failing input must be indeterminate: %v", name, out)
		}
		target.Decide(map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt.Shutdown(ctx)

	logged := lines.String()
	if n := strings.Count(logged, "\n"); n != 3*len(targets) {
		t.Fatalf("want %d records, got %d", 3*len(targets), n)
	}
	if strings.Contains(logged, secret) || strings.Contains(logged, token) {
		t.Fatalf("a redacted value reached the sink:\n%s", logged)
	}
	for _, line := range strings.Split(strings.TrimSpace(logged), "\n") {
		var r struct {
			Policy string
			Input  map[string]any
			Output struct {
				Status      string
				Outcome     any
				Reason      string
				Obligations []map[string]any
				Trace       struct {
					Evaluated []struct{ Rule, Status, Error string }
				}
			}
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		switch {
		case r.Policy != "card-check":
			// A policy without redaction is logged in full.
			if r.Input["recipientDomain"] != "external.com" || r.Output.Reason == core.Redacted {
				t.Errorf("a policy that redacts nothing must be logged as it is: %s", line)
			}
		case r.Output.Status == "FIRED":
			card := r.Input["card"].(map[string]any)
			items := r.Input["items"].([]any)
			outcome := r.Output.Outcome.(map[string]any)
			if card["number"] != core.Redacted || card["brand"] != "visa" || r.Input["amount"] != float64(10) ||
				items[0].(map[string]any)["token"] != core.Redacted || items[1].(map[string]any)["sku"] != "b" ||
				outcome["last4"] != core.Redacted || outcome["approved"] != true || r.Output.Reason != core.Redacted ||
				r.Output.Obligations[0]["to"] != core.Redacted || r.Output.Obligations[0]["type"] != "notify" {
				t.Errorf("only the named values are replaced: %s", line)
			}
			if _, added := r.Input["missing"]; added {
				t.Errorf("a path that is not in the input adds nothing: %s", line)
			}
		default:
			if r.Output.Trace.Evaluated[0].Error != core.Redacted {
				t.Errorf("free-text detail of the trace is hidden when a policy redacts: %s", line)
			}
		}
	}
}

// ADR-018 for the bundle file: a saved bundle keeps its signature, a start
// from the file verifies it, and a file nobody signed, or changed after it
// was signed, is refused.
func TestSignedBundleFile(t *testing.T) {
	private, public, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := sign.ParsePrivateKey(private)
	v1 := buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1))
	v2 := buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 2))
	file := filepath.Join(t.TempDir(), "bundle.tar.gz")
	trust := "PM_VERDICT_SYNC_TRUSTED_KEYS=" + public
	build := func(src BundleSource, env ...string) (*Runtime, error) {
		base := []string{"PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0", "PM_VERDICT_SYNC_INTERVAL=1h", "PM_VERDICT_SYNC_BUNDLE_FILE=" + file}
		cfg, err := config.Load(config.Verdict, config.Source{Env: append(base, env...)})
		if err != nil {
			t.Fatal(err)
		}
		rt, err := New(cfg, Options{Source: src, Decisions: Discard{}, Log: io.Discard})
		if err != nil {
			t.Fatal(err)
		}
		if err := rt.Start(context.Background()); err != nil {
			return nil, err
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			rt.Shutdown(ctx)
		})
		return rt, nil
	}
	version := func(rt *Runtime) any {
		s, out, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}})
		if s != 200 {
			return fmt.Sprintf("status %d %s", s, errCode(out))
		}
		return out["trace"].(map[string]any)["version"]
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(name, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// A file without a signature is an unsigned bundle.
	write(file, v1)
	if _, err := build(nil, trust); err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Errorf("an unsigned file: %v", err)
	}
	// The same file is fine for a runtime that checks no signatures.
	if rt, err := build(nil); err != nil || version(rt) != float64(1) {
		t.Errorf("no trusted keys: %v", err)
	}
	// With its signature it starts.
	write(file+sign.FileSuffix, []byte(signer.Sign(v1)+"\n"))
	if rt, err := build(nil, trust); err != nil || version(rt) != float64(1) {
		t.Errorf("a signed file: %v", err)
	}
	// A file changed after it was signed is refused.
	write(file, v2)
	if _, err := build(nil, trust); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Errorf("a file that is not the one that was signed: %v", err)
	}
	write(file, v1)

	// From the endpoint: an unsigned bundle is rejected and the bundle from the file stays.
	src := &MemorySource{}
	src.Set(v2)
	rt, err := build(src, trust, "PM_VERDICT_SYNC_SAVE_BUNDLE=true", "PM_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest")
	if err != nil {
		t.Fatal(err)
	}
	if result, err := rt.SyncOnce(context.Background()); result != "rejected" || err == nil || version(rt) != float64(1) {
		t.Errorf("an unsigned bundle from the endpoint: %s %v, serving version %v", result, err, version(rt))
	}
	if _, body := mgmtRaw(t, rt, "/metrics"); !strings.Contains(body, `verdict_bundle_sync_total{result="rejected"}`) {
		t.Error("the rejection must be counted")
	}
	if saved, _ := os.ReadFile(file); !bytes.Equal(saved, v1) {
		t.Error("a rejected bundle must not be saved")
	}
	// Signed, it is taken, and saved with its signature for the next start.
	src.SetSigned(v2, signer.Sign(v2))
	if result, err := rt.SyncOnce(context.Background()); result != "updated" || err != nil || version(rt) != float64(2) {
		t.Fatalf("a signed bundle from the endpoint: %s %v", result, err)
	}
	if again, err := build(nil, trust); err != nil || version(again) != float64(2) {
		t.Errorf("the next start verifies the saved bundle with the saved signature: %v", err)
	}
}
