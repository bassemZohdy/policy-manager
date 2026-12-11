package policymanager

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const fired = `{"status":"FIRED","outcome":"ALLOW","reason":"Admins may","obligations":[{"type":"log"}],
 "trace":{"policy":"access","version":3,"bundle":"sha256:abc","mode":"enforce","defaultApplied":false,"onIndeterminateApplied":false,"evaluated":[{"rule":"admins","status":"FIRED"}]}}`

func serve(t *testing.T, status int, body string, check func(*http.Request, []byte)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ := io.ReadAll(r.Body)
		if check != nil {
			check(r, sent)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/", WithAPIKey("the-key"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestDecide(t *testing.T) {
	c := serve(t, 200, fired, func(r *http.Request, sent []byte) {
		var body map[string]any
		json.Unmarshal(sent, &body)
		if r.Method != "POST" || r.URL.Path != "/v1/decide" || r.Header.Get("Authorization") != "Bearer the-key" || r.Header.Get("Content-Type") != "application/json" ||
			body["policy"] != "access" || body["version"] != float64(3) || body["input"].(map[string]any)["role"] != "admin" || len(body) != 3 {
			t.Errorf("the request: %s %s %v %s", r.Method, r.URL.Path, r.Header, sent)
		}
	})
	d, err := c.Decide(context.Background(), Request{Policy: "access", Version: 3, Input: map[string]any{"role": "admin"}})
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != Fired || d.Outcome != "ALLOW" || d.Reason != "Admins may" || len(d.Obligations) != 1 || d.Obligations[0]["type"] != "log" ||
		d.Trace.Policy != "access" || d.Trace.Version != 3 || d.Trace.Bundle != "sha256:abc" || d.Trace.Mode != "enforce" || len(d.Trace.Raw["evaluated"].([]any)) != 1 {
		t.Errorf("the decision: %+v", d)
	}
	if !d.Is("ALLOW") || d.Is("DENY") || d.Is(true) || d.Advisory() {
		t.Error("Is and Advisory")
	}

	// No version and no input: the active version, an empty object.
	c = serve(t, 200, fired, func(_ *http.Request, sent []byte) {
		if string(sent) != `{"input":{},"policy":"access"}` {
			t.Errorf("the request: %s", sent)
		}
	})
	if _, err := c.Decide(context.Background(), Request{Policy: "access"}); err != nil {
		t.Fatal(err)
	}
}

func TestIsNeverTrueWithoutADecision(t *testing.T) {
	for _, d := range []*Decision{nil, {Status: NotApplicable}, {Status: Indeterminate, Outcome: "ALLOW"}, {Status: Escalate}, {Status: Fired}} {
		if d.Is("ALLOW") || d.Is(nil) {
			t.Errorf("%+v must not equal an outcome", d)
		}
	}
	if !(&Decision{Status: Fired, Outcome: 12.5}).Is(12.5) || !(&Decision{Status: Fired, Outcome: float64(3)}).Is(3) || !(&Decision{Status: Fired, Outcome: true}).Is(true) {
		t.Error("numbers and booleans compare by value")
	}
	if !(&Decision{Trace: Trace{Mode: "advisory"}}).Advisory() {
		t.Error("advisory")
	}
}

// Everything that is not a decision is an error, and an error has no
// decision.
func TestNoDecisionIsAnError(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"an error of the runtime":            {404, `{"error":{"code":"POLICY_NOT_FOUND","message":"policy \"x\" is not in the loaded bundle"}}`, "POLICY_NOT_FOUND"},
		"no bundle":                          {503, `{"error":{"code":"NO_BUNDLE","message":"no bundle is loaded"}}`, "NO_BUNDLE"},
		"an error page of something else":    {502, `<html>Bad Gateway</html>`, CodeBadResponse},
		"an error status with a decision":    {500, fired, CodeBadResponse},
		"200 that is not JSON":               {200, `OK`, CodeBadResponse},
		"200 with a list":                    {200, `[]`, CodeBadResponse},
		"200 with an unknown status":         {200, `{"status":"ALLOWED","obligations":[],"trace":{"policy":"p","version":1,"mode":"enforce"}}`, CodeBadResponse},
		"200 with an outcome and no status":  {200, `{"outcome":"ALLOW","obligations":[],"trace":{"policy":"p","version":1,"mode":"enforce"}}`, CodeBadResponse},
		"FIRED without an outcome":           {200, `{"status":"FIRED","obligations":[],"trace":{"policy":"p","version":1,"mode":"enforce"}}`, CodeBadResponse},
		"a decision without a trace":         {200, `{"status":"FIRED","outcome":"ALLOW","obligations":[]}`, CodeBadResponse},
		"a decision without obligations":     {200, `{"status":"FIRED","outcome":"ALLOW","trace":{"policy":"p","version":1,"mode":"enforce"}}`, CodeBadResponse},
		"an error body with status 200":      {200, `{"error":{"code":"INTERNAL"}}`, CodeBadResponse},
		"a redirect":                         {307, ``, CodeBadResponse},
		"an error without a code":            {400, `{"error":{"message":"no"}}`, CodeBadResponse},
		"an answer cut off in the middle":    {200, fired[:40], CodeBadResponse},
		"an empty answer":                    {200, ``, CodeBadResponse},
		"unauthenticated":                    {401, `{"error":{"code":"UNAUTHENTICATED","message":"missing or invalid credentials"}}`, "UNAUTHENTICATED"},
		"too large":                          {413, `{"error":{"code":"REQUEST_TOO_LARGE","message":"too large"}}`, "REQUEST_TOO_LARGE"},
		"a timeout of the runtime":           {504, `{"error":{"code":"TIMEOUT","message":"too slow"}}`, "TIMEOUT"},
		"an internal error without a detail": {500, `{"error":{"code":"INTERNAL","message":"internal error"}}`, "INTERNAL"},
	} {
		client := serve(t, c.status, c.body, nil)
		d, err := client.Decide(context.Background(), Request{Policy: "p"})
		var e *Error
		if d != nil || !errors.As(err, &e) || e.Code != c.want || e.Status != c.status {
			t.Errorf("%s: decision %+v, error %v", name, d, err)
		}
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the request, with its key, followed a redirect: %s", r.Header.Get("Authorization"))
		io.WriteString(w, fired)
	}))
	defer elsewhere.Close()
	srv := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))
	defer srv.Close()
	// Also with a client of the caller's own.
	for _, opt := range []Option{WithTimeout(time.Second), WithHTTPClient(&http.Client{})} {
		c, _ := New(srv.URL, WithAPIKey("the-key"), opt)
		if d, err := c.Decide(context.Background(), Request{Policy: "p"}); d != nil || code(err) != CodeBadResponse {
			t.Errorf("a redirect: %+v %v", d, err)
		}
	}
}

func TestTransportErrors(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer slow.Close()
	c, _ := New(slow.URL, WithTimeout(50*time.Millisecond))
	d, err := c.Decide(context.Background(), Request{Policy: "p"})
	var e *Error
	if d != nil || !errors.As(err, &e) || e.Code != CodeTransport || e.Status != 0 || !strings.Contains(e.Message, "timeout") || e.Err == nil {
		t.Errorf("a timeout: %+v %v", d, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c, _ = New(slow.URL)
	if d, err := c.Decide(ctx, Request{Policy: "p"}); d != nil || code(err) != CodeTransport || !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled context: %+v %v", d, err)
	}
	c, _ = New("http://127.0.0.1:1")
	if d, err := c.Decide(context.Background(), Request{Policy: "p"}); d != nil || code(err) != CodeTransport {
		t.Errorf("nobody listens: %+v %v", d, err)
	}
	if strings.Contains(err.Error(), "the-key") {
		t.Error("an error must not carry the key")
	}
	for _, bad := range []string{"", "127.0.0.1:8080", "ftp://host", "http://"} {
		if _, err := New(bad); err == nil {
			t.Errorf("New(%q) must fail", bad)
		}
	}
	// What cannot be written as JSON is refused before anything is sent.
	c, _ = New(slow.URL)
	if d, err := c.Decide(context.Background(), Request{Policy: "p", Input: map[string]any{"f": func() {}}}); d != nil || err == nil {
		t.Errorf("an input that is not JSON: %+v %v", d, err)
	}
}

func TestDecideBatch(t *testing.T) {
	body := `{"results":[{"output":` + fired + `},{"error":{"code":"POLICY_NOT_FOUND","message":"no"}},{"output":{"status":"FIRED"}},{"neither":1}]}`
	c := serve(t, 200, body, func(r *http.Request, sent []byte) {
		if r.URL.Path != "/v1/decide/batch" || string(sent) != `{"requests":[{"input":{},"policy":"a"},{"input":{},"policy":"b"},{"input":{},"policy":"c","version":2},{"input":{},"policy":"d"}]}` {
			t.Errorf("the request: %s %s", r.URL.Path, sent)
		}
	})
	results, err := c.DecideBatch(context.Background(), []Request{{Policy: "a"}, {Policy: "b"}, {Policy: "c", Version: 2}, {Policy: "d"}})
	if err != nil || len(results) != 4 {
		t.Fatal(results, err)
	}
	if results[0].Err != nil || !results[0].Decision.Is("ALLOW") {
		t.Errorf("first: %+v", results[0])
	}
	if results[1].Decision != nil || results[1].Err.Code != "POLICY_NOT_FOUND" {
		t.Errorf("second: %+v", results[1])
	}
	for i := 2; i < 4; i++ {
		if results[i].Decision != nil || results[i].Err == nil || results[i].Err.Code != CodeBadResponse {
			t.Errorf("result %d: %+v", i, results[i])
		}
	}
	// A different number of results is no result at all.
	c = serve(t, 200, `{"results":[{"output":`+fired+`}]}`, nil)
	if results, err := c.DecideBatch(context.Background(), []Request{{Policy: "a"}, {Policy: "b"}}); results != nil || code(err) != CodeBadResponse {
		t.Errorf("one result for two requests: %v %v", results, err)
	}
	c = serve(t, 404, `{"error":{"code":"ENDPOINT_DISABLED","message":"off"}}`, nil)
	if results, err := c.DecideBatch(context.Background(), []Request{{Policy: "a"}}); results != nil || code(err) != "ENDPOINT_DISABLED" {
		t.Errorf("batch switched off: %v %v", results, err)
	}
}
