package evaluators

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/core/evaluator"
	"github.com/bassemZohdy/policy-manager/spec"
)

// one builds a single evaluator of the protocol at the address.
func one(t *testing.T, protocol, address string, more ...func(*Definition)) evaluator.Evaluator {
	t.Helper()
	d := Definition{Name: "x", Type: "engine", Protocol: protocol, URL: address}
	for _, f := range more {
		f(&d)
	}
	reg, err := Build([]Definition{d}, func(string) string { return "s3cret" })
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := reg.Evaluator("x")
	return ev
}

// serve answers every request with what handle returns, and records the
// last request.
type served struct {
	*httptest.Server
	path, auth string
	body       map[string]any
}

func serve(t *testing.T, handle func(path string, body map[string]any) (int, string)) *served {
	t.Helper()
	s := &served{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s.path, s.auth, s.body = r.URL.Path, r.Header.Get("Authorization"), nil
		json.Unmarshal(raw, &s.body)
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		status, answer := handle(r.URL.Path, s.body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, answer)
	}))
	t.Cleanup(s.Close)
	return s
}

func ask(t *testing.T, ev evaluator.Evaluator, input, params map[string]any) (evaluator.Result, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return ev.Evaluate(ctx, evaluator.Request{Policy: "p", Version: 3, Node: "n", Input: input, Params: params})
}

func TestEvaluatorProtocol(t *testing.T) {
	answer := `{"status":"FIRED","outcome":"DENY","reason":"Too risky","obligations":[{"type":"log"}]}`
	status := 200
	s := serve(t, func(string, map[string]any) (int, string) { return status, answer })
	ev := one(t, "http", s.URL+"/evaluate", func(d *Definition) { d.BearerTokenEnv = "TOKEN"; d.Deterministic = true; d.Version = "7" })

	if c := ev.Capabilities(); c.Name != "x" || c.Type != "engine" || !c.Deterministic || c.Version != "7" || c.InterfaceVersion != evaluator.InterfaceVersion {
		t.Errorf("capabilities: %+v", c)
	}
	res, err := ask(t, ev, map[string]any{"tool": "shell"}, map[string]any{"level": "high"})
	if err != nil || res.Status != evaluator.Fired || res.Outcome != "DENY" || res.Reason != "Too risky" || len(res.Obligations) != 1 {
		t.Fatalf("got %+v %v", res, err)
	}
	want := map[string]any{"policy": "p", "version": float64(3), "node": "n", "input": map[string]any{"tool": "shell"}, "params": map[string]any{"level": "high"}}
	if s.path != "/evaluate" || s.auth != "Bearer s3cret" || !reflect.DeepEqual(s.body, want) {
		t.Errorf("request: %s %q %v", s.path, s.auth, s.body)
	}

	answer = `{"status":"NOT_APPLICABLE"}`
	if res, err := ask(t, ev, nil, nil); err != nil || res.Status != evaluator.NotApplicable {
		t.Errorf("not applicable: %+v %v", res, err)
	}
	for name, bad := range map[string]string{"no outcome": `{"status":"FIRED"}`, "other status": `{"status":"MAYBE"}`, "not JSON": `<html>`, "empty": ``} {
		answer = bad
		if res, err := ask(t, ev, nil, nil); err == nil {
			t.Errorf("%s must be an error, got %+v", name, res)
		}
	}
	answer, status = `{"status":"FIRED","outcome":"ALLOW","secret":"in the body"}`, 500
	_, err = ask(t, ev, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "500") || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), s.URL) {
		t.Errorf("an error status names the status and nothing of the answer or the address: %v", err)
	}
}

// A classifier asked for scores gets the text and the labels, not the input.
func TestClassifierOverTheEvaluatorProtocol(t *testing.T) {
	answer := `{"scores":{"toxicity":0.93,"spam":0.1,"other":null}}`
	s := serve(t, func(string, map[string]any) (int, string) { return 200, answer })
	ev := one(t, "http", s.URL, func(d *Definition) { d.Type = "classifier" })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := evaluator.Request{Policy: "p", Version: 1, Node: "label", Text: "you fool", Labels: []string{"toxicity", "spam"}}
	res, err := ev.Evaluate(ctx, req)
	if err != nil || !reflect.DeepEqual(res.Scores, map[string]float64{"toxicity": 0.93, "spam": 0.1}) {
		t.Fatalf("got %+v %v", res, err)
	}
	want := map[string]any{"policy": "p", "version": float64(1), "node": "label", "text": "you fool", "labels": []any{"toxicity", "spam"}}
	if !reflect.DeepEqual(s.body, want) {
		t.Errorf("request: %v", s.body)
	}
	for name, bad := range map[string]string{"an outcome and no scores": `{"status":"FIRED","outcome":"DENY"}`, "scores that are not numbers": `{"scores":{"toxicity":"high"}}`, "scores as a list": `{"scores":[0.9]}`} {
		answer = bad
		if res, err := ev.Evaluate(ctx, req); err == nil {
			t.Errorf("%s must be an error, got %+v", name, res)
		}
	}
}

func TestAnEvaluatorIsNotFollowedElsewhere(t *testing.T) {
	asked := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = true
		io.WriteString(w, `{"status":"FIRED","outcome":"ALLOW"}`)
	}))
	defer other.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	if res, err := ask(t, one(t, "http", redirect.URL), nil, nil); err == nil || asked {
		t.Errorf("a redirect is an error and is not followed: %+v %v asked=%v", res, err, asked)
	}

	big := serve(t, func(string, map[string]any) (int, string) {
		return 200, `{"status":"FIRED","outcome":"` + strings.Repeat("a", MaxResponseBytes) + `"}`
	})
	if _, err := ask(t, one(t, "http", big.URL), nil, nil); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Errorf("an answer above the limit: %v", err)
	}
}

func TestUnreachableAndSlow(t *testing.T) {
	// A port nothing listens on.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	address := "http://" + l.Addr().String()
	l.Close()
	_, err := ask(t, one(t, "http", address), nil, nil)
	if err == nil || strings.Contains(err.Error(), l.Addr().String()) {
		t.Errorf("unreachable is an error that does not show the address: %v", err)
	}

	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer slow.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = one(t, "http", slow.URL).Evaluate(ctx, evaluator.Request{})
	if err != context.DeadlineExceeded || time.Since(start) > 2*time.Second {
		t.Errorf("the deadline of the call ends it: %v after %s", err, time.Since(start))
	}
}

func TestOPA(t *testing.T) {
	answer := ``
	s := serve(t, func(string, map[string]any) (int, string) { return 200, answer })
	ev := one(t, "opa", s.URL+"/")
	cases := []struct {
		name, answer string
		params       map[string]any
		want         evaluator.Result
	}{
		{"undefined", `{}`, nil, evaluator.Result{Status: evaluator.NotApplicable}},
		{"a text is the outcome", `{"result":"DENY"}`, nil, evaluator.Result{Status: evaluator.Fired, Outcome: "DENY"}},
		{"a boolean is the outcome", `{"result":true}`, nil, evaluator.Result{Status: evaluator.Fired, Outcome: true}},
		{"a number is the outcome", `{"result":2.5}`, nil, evaluator.Result{Status: evaluator.Fired, Outcome: json.Number("2.5")}},
		{"an object with an outcome", `{"result":{"outcome":"DENY","reason":"No","obligations":[{"type":"log"}]}}`, nil,
			evaluator.Result{Status: evaluator.Fired, Outcome: "DENY", Reason: "No", Obligations: []map[string]any{{"type": "log"}}}},
		{"an object with a null outcome", `{"result":{"outcome":null}}`, nil, evaluator.Result{Status: evaluator.NotApplicable}},
		{"another object is the outcome", `{"result":{"fee":"3"}}`, nil, evaluator.Result{Status: evaluator.Fired, Outcome: map[string]any{"fee": "3"}}},
		{"mapped boolean", `{"result":false}`, map[string]any{"outcomes": map[string]any{"true": "ALLOW", "false": "DENY"}}, evaluator.Result{Status: evaluator.Fired, Outcome: "DENY"}},
		{"mapped text", `{"result":"high"}`, map[string]any{"outcomes": map[string]any{"high": "DENY"}}, evaluator.Result{Status: evaluator.Fired, Outcome: "DENY"}},
		{"not in the map", `{"result":"low"}`, map[string]any{"outcomes": map[string]any{"high": "DENY"}}, evaluator.Result{Status: evaluator.NotApplicable}},
	}
	for _, c := range cases {
		answer = c.answer
		params := map[string]any{"path": "tools/risk/decision"}
		for k, v := range c.params {
			params[k] = v
		}
		got, err := ask(t, ev, map[string]any{"tool": "shell"}, params)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v %v, want %+v", c.name, got, err, c.want)
		}
	}
	if s.path != "/v1/data/tools/risk/decision" || !reflect.DeepEqual(s.body, map[string]any{"input": map[string]any{"tool": "shell"}}) {
		t.Errorf("request: %s %v", s.path, s.body)
	}
	answer = `{"result":{"outcome":"DENY","reason":7}}`
	if _, err := ask(t, ev, nil, map[string]any{"path": "a"}); err == nil {
		t.Error("a reason that is not a text is an error")
	}

	// What a policy puts in params cannot leave /v1/data.
	check := ev.(evaluator.ParamChecker)
	for _, path := range []any{nil, "", "../v1/policies", "a/../../b", "/a", "a//b", "a?x=1", "a b", "a/%2e%2e/b", 7} {
		params := map[string]any{"path": path}
		if path == nil {
			params = map[string]any{}
		}
		s.path = ""
		if err := check.CheckParams(params); err == nil {
			t.Errorf("path %v must be refused", path)
		}
		if _, err := ask(t, ev, nil, params); err == nil || s.path != "" {
			t.Errorf("path %v must not be asked: %v %s", path, err, s.path)
		}
	}
	if err := check.CheckParams(map[string]any{"path": "a", "query": "x"}); err == nil || !strings.Contains(err.Error(), "query") {
		t.Errorf("an unknown param: %v", err)
	}
	if err := check.CheckParams(map[string]any{"path": "a", "outcomes": "x"}); err == nil {
		t.Error("outcomes must be a map")
	}
}

func TestDMN(t *testing.T) {
	answer := `[]`
	s := serve(t, func(string, map[string]any) (int, string) { return 200, answer })
	ev := one(t, "dmn", s.URL+"/engine-rest")
	input := map[string]any{"amount": json.Number("1200"), "customer": map[string]any{"tier": "gold"}, "tags": []any{"a"}, "vip": true}
	cases := []struct {
		name, answer string
		params       map[string]any
		want         evaluator.Result
		fails        bool
	}{
		{"no rule matched", `[]`, nil, evaluator.Result{Status: evaluator.NotApplicable}, false},
		{"one output", `[{"decision":{"value":"DENY","type":"String"}}]`, nil, evaluator.Result{Status: evaluator.Fired, Outcome: "DENY"}, false},
		{"a named output with a reason", `[{"decision":{"value":"DENY"},"why":{"value":"Over the limit"},"score":{"value":7}}]`,
			map[string]any{"output": "decision", "reason": "why"}, evaluator.Result{Status: evaluator.Fired, Outcome: "DENY", Reason: "Over the limit"}, false},
		{"one output next to the reason", `[{"decision":{"value":"DENY"},"why":{"value":"Over the limit"}}]`,
			map[string]any{"reason": "why"}, evaluator.Result{Status: evaluator.Fired, Outcome: "DENY", Reason: "Over the limit"}, false},
		{"a null output", `[{"decision":{"value":null}}]`, nil, evaluator.Result{Status: evaluator.NotApplicable}, false},
		{"two outputs and none named", `[{"a":{"value":1},"b":{"value":2}}]`, nil, evaluator.Result{}, true},
		{"the named output is missing", `[{"a":{"value":1}}]`, map[string]any{"output": "b"}, evaluator.Result{}, true},
		{"more than one rule", `[{"a":{"value":1}},{"a":{"value":2}}]`, nil, evaluator.Result{}, true},
		{"not a list", `{"type":"RestException"}`, nil, evaluator.Result{}, true},
	}
	for _, c := range cases {
		answer = c.answer
		params := map[string]any{"decision": "transfer-approval"}
		for k, v := range c.params {
			params[k] = v
		}
		got, err := ask(t, ev, input, params)
		if (err != nil) != c.fails || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v %v, want %+v", c.name, got, err, c.want)
		}
	}
	wantVariables := map[string]any{
		"amount":   map[string]any{"value": float64(1200)},
		"vip":      map[string]any{"value": true},
		"customer": map[string]any{"value": `{"tier":"gold"}`, "type": "Json"},
		"tags":     map[string]any{"value": `["a"]`, "type": "Json"},
	}
	if s.path != "/engine-rest/decision-definition/key/transfer-approval/evaluate" || !reflect.DeepEqual(s.body, map[string]any{"variables": wantVariables}) {
		t.Errorf("request: %s %v", s.path, s.body)
	}
	check := ev.(evaluator.ParamChecker)
	for _, params := range []map[string]any{{}, {"decision": "../deployment"}, {"decision": "a", "output": 3}, {"decision": "a", "tenant": "x"}} {
		if err := check.CheckParams(params); err == nil {
			t.Errorf("params %v must be refused", params)
		}
	}
}

func TestParseAndBuild(t *testing.T) {
	good := `
evaluators:
  - {name: risk-engine, type: engine, protocol: opa, url: "http://127.0.0.1:8181", deterministic: true}
  - {name: toxicity, type: classifier, protocol: http, url: "https://classifier.internal/v1/evaluate", bearerTokenEnv: CLASSIFIER_TOKEN}
`
	defs, err := Parse("evaluators.yaml", []byte(good))
	if err != nil || len(defs) != 2 || defs[1].BearerTokenEnv != "CLASSIFIER_TOKEN" {
		t.Fatalf("%v %+v", err, defs)
	}
	reg, err := Build(defs, func(name string) string { return map[string]string{"CLASSIFIER_TOKEN": "t"}[name] })
	if err != nil || !reflect.DeepEqual(reg.Names(), map[string]string{"risk-engine": "engine", "toxicity": "classifier"}) {
		t.Fatalf("%v %v", err, reg.Names())
	}
	if _, err := Build(defs, func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "CLASSIFIER_TOKEN") {
		t.Errorf("a token that is not set stops the start: %v", err)
	}

	entry := func(more string) string {
		return "evaluators:\n  - {name: a, type: engine, protocol: http, url: \"http://h/x\"" + more + "}\n"
	}
	bad := map[string]string{
		"unknown key":      entry(", headers: {}"),
		"unknown protocol": strings.Replace(entry(""), "protocol: http", "protocol: grpc", 1),
		"unknown type":     strings.Replace(entry(""), "type: engine", "type: oracle", 1),
		"not a URL":        strings.Replace(entry(""), "http://h/x", "h:1", 1),
		"credentials":      strings.Replace(entry(""), "http://h/x", "http://u:p@h/x", 1),
		"a query":          strings.Replace(entry(""), "http://h/x", "http://h/x?key=1", 1),
		"two tokens":       entry(", bearerTokenEnv: A, bearerTokenFile: /x"),
		"listed twice":     entry("") + "  - {name: a, type: engine, protocol: http, url: \"http://h/y\"}\n",
		"no list":          "{}",
	}
	for name, doc := range bad {
		if _, err := Parse("evaluators.yaml", []byte(doc)); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}

	// The example in the spec is a valid file.
	example, _ := spec.Files.ReadFile("examples/evaluators.yaml")
	if defs, err := Parse("evaluators.yaml", example); err != nil || len(defs) != 3 {
		t.Errorf("spec/examples/evaluators.yaml: %v", err)
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "evaluators.yaml")
	tokenFile := filepath.Join(dir, "token")
	os.WriteFile(tokenFile, []byte("from-file\n"), 0o600)
	os.WriteFile(file, []byte(entry(", bearerTokenFile: "+tokenFile)), 0o600)
	if reg, err := Load(file, nil); err != nil || len(reg.Names()) != 1 {
		t.Errorf("load: %v", err)
	}
	if reg, err := Load("", nil); err != nil || len(reg.Names()) != 0 {
		t.Errorf("no file is no evaluators: %v", err)
	}
	if _, err := Load(filepath.Join(dir, "missing.yaml"), nil); err == nil {
		t.Error("a file that is not there is an error")
	}
}

// A real Open Policy Agent, when there is one: `opa` on the PATH or the
// binary PM_TEST_OPA names. Skipped otherwise.
func TestAgainstOPA(t *testing.T) {
	bin := os.Getenv("PM_TEST_OPA")
	if bin == "" {
		found, err := exec.LookPath("opa")
		if err != nil {
			t.Skip("no opa binary: set PM_TEST_OPA or put opa on the PATH")
		}
		bin = found
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "risk.rego"), []byte(`package tools.risk

decision := {"outcome": "DENY", "reason": "Shell access is not allowed", "obligations": [{"type": "notify", "team": "security"}]} if {
	input.tool == "shell"
}

decision := {"outcome": "ALLOW"} if {
	input.tool == "search"
}

default allow := false

allow if input.tool == "search"

fee := input.amount * 0.5
`), 0o600)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	address := l.Addr().String()
	l.Close()
	cmd := exec.Command(bin, "run", "--server", "--addr", address, "--log-level", "error", dir)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	for i := 0; ; i++ {
		resp, err := http.Get("http://" + address + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		if i > 100 {
			t.Fatal("opa did not start")
		}
		time.Sleep(100 * time.Millisecond)
	}

	ev := one(t, "opa", "http://"+address)
	res, err := ask(t, ev, map[string]any{"tool": "shell"}, map[string]any{"path": "tools/risk/decision"})
	if err != nil || res.Outcome != "DENY" || res.Reason != "Shell access is not allowed" || len(res.Obligations) != 1 || res.Obligations[0]["team"] != "security" {
		t.Errorf("a structured decision: %+v %v", res, err)
	}
	// No rule of the document applies: it is undefined.
	if res, err := ask(t, ev, map[string]any{"tool": "browser"}, map[string]any{"path": "tools/risk/decision"}); err != nil || res.Status != evaluator.NotApplicable {
		t.Errorf("undefined: %+v %v", res, err)
	}
	outcomes := map[string]any{"true": "ALLOW", "false": "DENY"}
	for tool, want := range map[string]string{"search": "ALLOW", "shell": "DENY"} {
		res, err := ask(t, ev, map[string]any{"tool": tool}, map[string]any{"path": "tools/risk/allow", "outcomes": outcomes})
		if err != nil || res.Outcome != want {
			t.Errorf("allow for %s: %+v %v", tool, res, err)
		}
	}
	if res, err := ask(t, ev, map[string]any{"amount": json.Number("12")}, map[string]any{"path": "tools/risk/fee"}); err != nil || res.Outcome != json.Number("6") {
		t.Errorf("a computed value: %+v %v", res, err)
	}
	// A package that is not there is undefined as well, not an error.
	if res, err := ask(t, ev, map[string]any{}, map[string]any{"path": "nothing/here"}); err != nil || res.Status != evaluator.NotApplicable {
		t.Errorf("a missing document: %+v %v", res, err)
	}
}
