package verdict

import (
	"context"
	"fmt"
	"strings"
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/bassemZohdy/policy-manager/core"
)

func adapterPolicy(t *testing.T, id, mode, rules string) map[string]any {
	t.Helper()
	doc, err := core.ParseDocument("adapter.yaml", []byte(`
id: `+id+`
version: 2
scope: {kind: api-access}
inputSchema: {type: object}
language: cel@1
outcomeType: {kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW}
body:
  kind: ruleSet
  combinator: first-match
  rules:
`+rules+`
default: {outcome: DENY, reason: Nothing allows this}
onIndeterminate: fail-closed
mode: `+mode+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

const apiRules = `    - {id: health, when: 'input.request.path == "/healthz"', then: {outcome: ALLOW}}
    - {id: admins, when: 'input.request.path.startsWith("/admin") && input.request.headers["x-role"] == "admin"', then: {outcome: ALLOW, reason: Admins may}}
    - {id: readers, when: 'input.request.method == "GET" && input.context.tier == "public"', then: {outcome: ALLOW}}`

func checkRequest(method, path string, headers, extensions map[string]string) *authv3.CheckRequest {
	return &authv3.CheckRequest{Attributes: &authv3.AttributeContext{
		Source:            &authv3.AttributeContext_Peer{Address: &corev3.Address{Address: &corev3.Address_SocketAddress{SocketAddress: &corev3.SocketAddress{Address: "10.0.0.7", PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 51000}}}}, Principal: "spiffe://cluster/ns/web/sa/frontend"},
		Request:           &authv3.AttributeContext_Request{Http: &authv3.AttributeContext_HttpRequest{Id: "req-1", Method: method, Path: path, Host: "orders.internal", Scheme: "https", Protocol: "HTTP/2", Headers: headers}},
		ContextExtensions: extensions,
	}}
}

// FR-6.5, FR-8.14, ADR-034: with its flag on, Verdict is an Envoy external
// authorization service. A check is answered by the policy the route names
// or the configured one, with OK or denied, and never with OK when it could
// not be evaluated.
func TestExtAuthz(t *testing.T) {
	const key = "envoy-key-0123456789abcdef"
	rt, src, sink := start(t, "PM_VERDICT_INTERFACES_GRPC_ENABLED=true", "PM_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ=true",
		"PM_VERDICT_INTERFACES_GRPC_EXT_AUTHZ_POLICY=api-access", "PM_VERDICT_INTERFACES_GRPC_AUTH_MODE=apiKey", "PM_VERDICT_INTERFACES_GRPC_AUTH_API_KEY="+key)
	conn, err := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := authv3.NewAuthorizationClient(conn)
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+key)
	check := func(req *authv3.CheckRequest) *authv3.CheckResponse {
		t.Helper()
		resp, err := client.Check(ctx, req)
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		return resp
	}
	meta := func(resp *authv3.CheckResponse) map[string]any {
		m, _ := resp.GetDynamicMetadata().AsMap()[extAuthzNamespace].(map[string]any)
		return m
	}

	// Before the first bundle nothing is allowed.
	resp := check(checkRequest("GET", "/healthz", nil, nil))
	if resp.GetStatus().GetCode() != int32(codes.Unavailable) || resp.GetDeniedResponse().GetStatus().GetCode() != 503 {
		t.Errorf("no bundle: %v", resp)
	}

	src.Set(buildBundle(t,
		adapterPolicy(t, "api-access", "enforce", apiRules),
		adapterPolicy(t, "reports-access", "enforce", `    - {id: nobody, when: 'false', then: {outcome: ALLOW}}`),
		adapterPolicy(t, "new-rules", "advisory", `    - {id: nobody, when: 'false', then: {outcome: ALLOW}}`)))
	rt.SyncOnce(context.Background())

	resp = check(checkRequest("GET", "/admin/users", map[string]string{"X-Role": "admin"}, nil))
	if resp.GetStatus().GetCode() != int32(codes.OK) || resp.GetOkResponse() == nil {
		t.Fatalf("allowed: %v", resp)
	}
	if m := meta(resp); m["policy"] != "api-access" || m["version"] != float64(2) || m["outcome"] != "ALLOW" || m["reason"] != "Admins may" || m["mode"] != "enforce" || !strings.HasPrefix(fmt.Sprint(m["bundle"]), "sha256:") {
		t.Errorf("the decision in the dynamic metadata: %v", m)
	}
	resp = check(checkRequest("DELETE", "/orders/7", map[string]string{"x-role": "user"}, map[string]string{"tier": "public"}))
	denied := resp.GetDeniedResponse()
	if resp.GetStatus().GetCode() != int32(codes.PermissionDenied) || denied.GetStatus().GetCode() != 403 || denied.GetBody() != "Nothing allows this\n" || meta(resp)["outcome"] != "DENY" {
		t.Errorf("denied with the reason of the policy: %v", resp)
	}
	// What the route says reaches the policy, and can name another policy.
	if resp := check(checkRequest("GET", "/orders/7", map[string]string{"x-role": "user"}, map[string]string{"tier": "public"})); resp.GetOkResponse() == nil {
		t.Errorf("a context extension is input: %v", resp)
	}
	if resp := check(checkRequest("GET", "/healthz", nil, map[string]string{"policy": "reports-access"})); resp.GetOkResponse() != nil || meta(resp)["policy"] != "reports-access" {
		t.Errorf("the route names the policy: %v", resp)
	}
	if resp := check(checkRequest("GET", "/healthz", nil, map[string]string{"policy": "not-there"})); resp.GetStatus().GetCode() != int32(codes.NotFound) || resp.GetDeniedResponse().GetStatus().GetCode() != 403 {
		t.Errorf("a policy that does not exist denies: %v", resp)
	}
	// A rule that cannot be evaluated (no x-role header) fails closed.
	resp = check(checkRequest("GET", "/admin/users", nil, nil))
	if resp.GetOkResponse() != nil || meta(resp)["outcome"] != "DENY" {
		t.Errorf("a failure is never an allow: %v", resp)
	}
	// An advisory policy does not bind: the request passes, and what the
	// policy said is in the metadata.
	resp = check(checkRequest("GET", "/x", nil, map[string]string{"policy": "new-rules"}))
	if m := meta(resp); resp.GetOkResponse() == nil || m["advisory"] != true || m["advice"] != "deny" || m["outcome"] != "DENY" {
		t.Errorf("advisory: %v", resp)
	}

	// The listener's authentication applies to the adapter.
	if _, err := client.Check(context.Background(), checkRequest("GET", "/healthz", nil, nil)); status.Code(err) != codes.Unauthenticated {
		t.Errorf("without the key: %v", err)
	}

	// Every check is a decision record like any other.
	shut, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Shutdown(shut)
	recs := sink.Records()
	if len(recs) != 6 {
		t.Fatalf("want 6 decision records, got %d", len(recs))
	}
	first := recs[0]
	request, _ := first.Input["request"].(map[string]any)
	source, _ := first.Input["source"].(map[string]any)
	if first.Interface != InterfaceExtAuthz || request["path"] != "/admin/users" || request["headers"].(map[string]any)["x-role"] != "admin" || source["address"] != "10.0.0.7" || source["principal"] != "spiffe://cluster/ns/web/sa/frontend" {
		t.Errorf("the record of a check: %+v", first)
	}
}

func TestExtAuthzIsOffByDefaultAndNeedsAPolicy(t *testing.T) {
	rt, src, _ := start(t, "PM_VERDICT_INTERFACES_GRPC_ENABLED=true")
	src.Set(buildBundle(t, adapterPolicy(t, "api-access", "enforce", apiRules)))
	rt.SyncOnce(context.Background())
	conn, _ := grpc.NewClient(rt.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	defer conn.Close()
	if _, err := authv3.NewAuthorizationClient(conn).Check(context.Background(), checkRequest("GET", "/healthz", nil, nil)); status.Code(err) != codes.Unimplemented {
		t.Errorf("with the flag off the service does not exist: %v", err)
	}

	// On, without a default policy: a route that names none is denied.
	rt2, src2, _ := start(t, "PM_VERDICT_INTERFACES_GRPC_ENABLED=true", "PM_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ=true")
	src2.Set(buildBundle(t, adapterPolicy(t, "api-access", "enforce", apiRules)))
	rt2.SyncOnce(context.Background())
	conn2, _ := grpc.NewClient(rt2.Addr(InterfaceGRPC), grpc.WithTransportCredentials(insecure.NewCredentials()))
	defer conn2.Close()
	client := authv3.NewAuthorizationClient(conn2)
	resp, err := client.Check(context.Background(), checkRequest("GET", "/healthz", nil, nil))
	if err != nil || resp.GetOkResponse() != nil || !strings.Contains(resp.GetStatus().GetMessage(), "no policy is mapped") {
		t.Errorf("no policy mapped: %v %v", resp, err)
	}
	if resp, err := client.Check(context.Background(), checkRequest("GET", "/healthz", nil, map[string]string{"policy": "api-access"})); err != nil || resp.GetOkResponse() == nil {
		t.Errorf("the route's policy: %v %v", resp, err)
	}
}

const guardRules = `    - {id: no-secrets, when: 'has(input.text) && input.text.contains("BEGIN PRIVATE KEY")', then: {outcome: DENY, reason: The text contains a private key, obligations: [{type: redact}]}}
    - {id: tools, when: 'input.stage == "tool_call" && input.tool.name == "shell"', then: {outcome: DENY, reason: Shell access is not allowed}}
    - {id: rest, when: 'true', then: {outcome: ALLOW}}`

// FR-6.5, ADR-034: an agent gateway asks before it passes something on,
// and gets allow or block from the policy mapped to the stage.
func TestGuardrailWebhook(t *testing.T) {
	const key = "gateway-key-0123456789abcdef"
	rt, src, sink := start(t, "PM_VERDICT_INTERFACES_HTTP_ADAPTERS_GUARDRAIL=true", "PM_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICY=content-guardrail",
		"PM_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICIES=output=output-guardrail, audit=only-shadow, ghost=not-there",
		"PM_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "PM_VERDICT_INTERFACES_HTTP_AUTH_API_KEY="+key)
	src.Set(buildBundle(t,
		adapterPolicy(t, "content-guardrail", "enforce", guardRules),
		adapterPolicy(t, "output-guardrail", "advisory", guardRules),
		adapterPolicy(t, "only-shadow", "shadow", guardRules)))
	rt.SyncOnce(context.Background())
	url := "http://" + rt.Addr(InterfaceHTTP) + guardrailCheck
	ask := func(body any) (int, map[string]any) {
		t.Helper()
		s, m, _ := httpDo(t, "POST", url, key, body)
		return s, m
	}

	s, m := ask(map[string]any{"stage": "input", "text": "what is the weather", "user": map[string]any{"id": "u1"}})
	decision, _ := m["decision"].(map[string]any)
	if s != 200 || m["action"] != "allow" || decision["policy"] != "content-guardrail" || decision["version"] != float64(2) || decision["outcome"] != "ALLOW" || decision["mode"] != "enforce" {
		t.Fatalf("allow: %d %v", s, m)
	}
	s, m = ask(map[string]any{"stage": "input", "text": "-----BEGIN PRIVATE KEY-----"})
	if s != 200 || m["action"] != "block" || m["reason"] != "The text contains a private key" || len(m["obligations"].([]any)) != 1 {
		t.Errorf("block with the reason and the obligations: %d %v", s, m)
	}
	if s, m := ask(map[string]any{"stage": "tool_call", "tool": map[string]any{"name": "shell", "arguments": map[string]any{"cmd": "ls"}}}); s != 200 || m["action"] != "block" {
		t.Errorf("a tool call: %d %v", s, m)
	}
	// A rule that cannot be evaluated: the failure setting answers, and it blocks.
	if s, m := ask(map[string]any{"stage": "tool_call"}); s != 200 || m["action"] != "block" {
		t.Errorf("a failure is never an allow: %d %v", s, m)
	}
	// The stage picks the policy. An advisory one does not block: its word is advice.
	s, m = ask(map[string]any{"stage": "output", "text": "-----BEGIN PRIVATE KEY-----"})
	advice, _ := m["advice"].(map[string]any)
	if s != 200 || m["action"] != "allow" || m["reason"] != nil || advice["action"] != "block" || advice["reason"] != "The text contains a private key" || m["decision"].(map[string]any)["mode"] != "advisory" {
		t.Errorf("advisory: %d %v", s, m)
	}
	// A policy that only has a shadow version has no answer: block.
	if s, m := ask(map[string]any{"stage": "audit", "text": "hello"}); s != 200 || m["action"] != "block" {
		t.Errorf("shadow only: %d %v", s, m)
	}

	// What cannot be answered is an error, not an action.
	for name, tc := range map[string]struct {
		body any
		code string
	}{
		"no stage":                          {map[string]any{"text": "x"}, "MALFORMED_REQUEST"},
		"not an object":                     {[]any{1}, "MALFORMED_REQUEST"},
		"a stage whose policy is not there": {map[string]any{"stage": "ghost"}, "POLICY_NOT_FOUND"},
	} {
		if s, m := ask(tc.body); s == 200 || errCode(m) != tc.code || m["action"] != nil {
			t.Errorf("%s: %d %v", name, s, m)
		}
	}
	if s, _, _ := httpDo(t, "POST", url, "", map[string]any{"stage": "input"}); s != 401 {
		t.Errorf("without the key: %d", s)
	}
	if s, _, _ := httpDo(t, "GET", url, key, nil); s != 405 {
		t.Errorf("GET: %d", s)
	}

	shut, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Shutdown(shut)
	recs := sink.Records()
	if len(recs) == 0 || recs[0].Interface != InterfaceGuardrail || recs[0].Input["stage"] != "input" {
		t.Errorf("decision records: %+v", recs)
	}

	// With the flag off the route does not exist.
	off, _, _ := start(t)
	if s, m, _ := httpDo(t, "POST", "http://"+off.Addr(InterfaceHTTP)+guardrailCheck, "", map[string]any{"stage": "input"}); s != 404 {
		t.Errorf("flag off: %d %v", s, m)
	}
}
