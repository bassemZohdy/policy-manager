package studio

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// request sends one request straight to the handler, with full control of
// what a browser or a client would put in it.
func request(rt *Runtime, method, path, host, body string, headers ...string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = host
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	rt.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// Without authentication a browser is the way in: a page of another site
// can send requests to a Studio on the user's machine. Studio refuses the
// three forms that takes (review finding 3).
func TestRequestsFromAnotherSiteAreRefused(t *testing.T) {
	doc := `{"document": {"id": "from-elsewhere"}}`
	json := []string{"Content-Type", "application/json"}
	for _, mode := range []string{"none", "token"} {
		env := []string{"PM_STUDIO_AUTH_MODE=none"}
		auth := []string{}
		if mode == "token" {
			env, auth = nil, []string{"Authorization", "Bearer " + testToken}
		}
		rt, _ := newStudio(t, NewMemoryStore(), env...)
		with := func(h ...string) []string { return append(append([]string{}, auth...), h...) }

		// A form or plain-text post needs no permission from the browser.
		if s, b := request(rt, "POST", "/v1/policies", "localhost:8081", doc, with("Content-Type", "text/plain")...); s != 400 || !strings.Contains(b, "application/json") {
			t.Errorf("%s: a body that is not sent as JSON: %d %s", mode, s, b)
		}
		if s, b := request(rt, "POST", "/v1/policies", "localhost:8081", doc, with()...); s != 400 {
			t.Errorf("%s: a body with no content type: %d %s", mode, s, b)
		}
		// A request a browser sends for another site says so.
		for _, h := range [][]string{{"Origin", "https://elsewhere.example"}, {"Sec-Fetch-Site", "cross-site"}, {"Origin", "null"}} {
			if s, b := request(rt, "POST", "/v1/policies", "localhost:8081", doc, with(append(h, json...)...)...); s != 403 || !strings.Contains(b, "FORBIDDEN") {
				t.Errorf("%s: %v: %d %s", mode, h, s, b)
			}
			// Publishing takes no body, so the content type cannot protect it.
			if s, _ := request(rt, "POST", "/v1/policies/x/publish", "localhost:8081", "", with(h...)...); s != 403 {
				t.Errorf("%s: publish with %v: %d", mode, h, s)
			}
		}
		// The UI itself: same origin, and reading is never a cross-site write.
		if s, b := request(rt, "POST", "/v1/policies", "localhost:8081", doc, with("Origin", "http://localhost:8081", "Sec-Fetch-Site", "same-origin", "Content-Type", "application/json; charset=utf-8")...); s != 201 {
			t.Errorf("%s: the UI's own request: %d %s", mode, s, b)
		}
		if s, _ := request(rt, "GET", "/v1/policies", "localhost:8081", "", with("Origin", "https://elsewhere.example")...); s != 200 {
			t.Errorf("%s: a read is not refused for its origin (the browser does not hand over the answer): %d", mode, s)
		}

		// A name that an attacker points at 127.0.0.1 reaches a Studio
		// that listens on loopback. Without authentication it is refused;
		// with a token the name does not matter, the token does.
		s, b := request(rt, "GET", "/v1/policies", "rebound.elsewhere.example:8081", "", with()...)
		if mode == "none" && (s != 403 || !strings.Contains(b, "localhost")) {
			t.Errorf("none: a request addressed to another name: %d %s", s, b)
		}
		if mode == "token" && s != 200 {
			t.Errorf("token: a request addressed to another name: %d %s", s, b)
		}
		for _, host := range []string{"127.0.0.1:8081", "[::1]:8081", "localhost"} {
			if s, _ := request(rt, "GET", "/v1/policies", host, "", with()...); s != 200 {
				t.Errorf("%s: host %s: %d", mode, host, s)
			}
		}
	}
}

type failingStore struct{ Store }

func (failingStore) View(context.Context, func(Tx) error) error {
	return errors.New(`pq: password authentication failed for user "pm" at db.internal:5432`)
}

// What went wrong inside Studio goes to the log and not to the caller
// (review finding 5): a database error names hosts, users and statements.
func TestInternalErrorsKeepTheirDetail(t *testing.T) {
	rt, _ := newStudio(t, NewMemoryStore())
	var log bytes.Buffer
	rt.svc.Store = failingStore{rt.svc.Store}
	rt.handler = Handler(rt.svc, HandlerOptions{API: true, Bundles: true, Token: testToken, MaxRequestBytes: 1 << 20, Log: slog.New(slog.NewTextHandler(&log, nil))})
	for _, path := range []string{"/v1/policies", "/v1/bundles/latest"} {
		s, b := request(rt, "GET", path, "localhost", "", "Authorization", "Bearer "+testToken)
		if s != http.StatusInternalServerError || !strings.Contains(b, `"INTERNAL"`) {
			t.Fatalf("%s: %d %s", path, s, b)
		}
		if strings.Contains(b, "db.internal") || strings.Contains(b, "password") {
			t.Errorf("%s: the answer carries the internal detail: %s", path, b)
		}
	}
	if !strings.Contains(log.String(), "db.internal:5432") {
		t.Errorf("the log must have the detail, got: %s", log.String())
	}
}
