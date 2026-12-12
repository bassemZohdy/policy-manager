package studio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/config"
)

const (
	devKey   = "dev-bundle-key-0123456789"
	prodKey  = "prod-bundle-key-0123456789"
	prodKey2 = "prod-bundle-key-rotated-01"
)

// A bundle key can be good for one environment only (review finding 12):
// the key of dev opens neither the bundle, nor the notification stream,
// nor the fleet reports of prod.
func TestBundleKeyPerEnvironment(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, c := newStudio(t, store, "PM_STUDIO_ENVIRONMENTS=dev,staging,prod", "PM_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey,
			"PM_STUDIO_INTERFACES_BUNDLES_ENVIRONMENT_KEYS=dev="+devKey+", prod="+prodKey+"\nprod="+prodKey2, "PM_STUDIO_DISTRIBUTION_PUSH_SSE_ENABLED=true")
		id := publishExample(t, c, "guardrail-agent-tool.yaml")
		for _, env := range []string{"staging", "prod"} {
			if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": 1, "environment": env}); s != 200 {
				t.Fatalf("promote to %s: %d %v", env, s, m)
			}
		}
		get := func(path, key string, headers ...string) int {
			req := httptest.NewRequest("GET", path, nil)
			req.Host = "localhost"
			if key != "" {
				req.Header.Set("Authorization", "Bearer "+key)
			}
			for i := 0; i+1 < len(headers); i += 2 {
				req.Header.Set(headers[i], headers[i+1])
			}
			rec := httptest.NewRecorder()
			rt.Handler().ServeHTTP(rec, req)
			return rec.Code
		}
		for _, tc := range []struct {
			env, key string
			want     int
		}{
			{"dev", devKey, 200}, {"dev", prodKey, 401}, {"dev", bundleKey, 401}, {"dev", "", 401},
			{"prod", prodKey, 200}, {"prod", prodKey2, 200}, {"prod", devKey, 401}, {"prod", bundleKey, 401},
			// An environment without a key of its own takes the general key, and no other.
			{"staging", bundleKey, 200}, {"staging", devKey, 401}, {"staging", prodKey, 401},
			// An unknown or missing environment is answered to the general key only.
			{"qa", bundleKey, 404}, {"qa", devKey, 401}, {"", bundleKey, 400}, {"", prodKey, 401},
		} {
			path := "/v1/bundles/latest"
			if tc.env != "" {
				path += "?environment=" + tc.env
			}
			if got := get(path, tc.key); got != tc.want {
				t.Errorf("bundle of %q with key %.8s: %d, want %d", tc.env, tc.key, got, tc.want)
			}
		}
		// The notification stream follows the same rule.
		if got := get("/v1/bundles/events?environment=prod", devKey); got != 401 {
			t.Errorf("the stream of prod with the key of dev: %d", got)
		}
		srv := httptest.NewServer(rt.Handler())
		defer srv.Close()
		req, _ := http.NewRequest("GET", srv.URL+"/v1/bundles/events?environment=prod", nil)
		req.Header.Set("Authorization", "Bearer "+prodKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
			t.Errorf("the stream of prod with its key: %d", resp.StatusCode)
		}
		resp.Body.Close()
		// So do the fleet reports: a refused request records nothing.
		get("/v1/bundles/latest?environment=prod", devKey, "X-Verdict-Instance", "intruder", "X-Verdict-Interval", "10")
		get("/v1/bundles/latest?environment=prod", prodKey, "X-Verdict-Instance", "verdict-prod-1", "X-Verdict-Interval", "10")
		_, m, _, _ := c.do("GET", "/v1/runtimes", nil)
		list, _ := m["runtimes"].([]any)
		if len(list) != 1 || list[0].(map[string]any)["id"] != "verdict-prod-1" || list[0].(map[string]any)["environment"] != "prod" {
			t.Errorf("the fleet after a refused and an accepted report: %v", m)
		}
	})
}

// With no general key every environment has its own, and a holder of any
// of them is told about a wrong environment; nobody else is.
func TestEnvironmentKeysWithoutAGeneralKey(t *testing.T) {
	rt, _ := newStudio(t, NewMemoryStore(), "PM_STUDIO_ENVIRONMENTS=dev,prod", "PM_STUDIO_INTERFACES_BUNDLES_ENVIRONMENT_KEYS=dev="+devKey+",prod="+prodKey)
	get := func(path, key string) int {
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "localhost"
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		rec := httptest.NewRecorder()
		rt.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	for path, want := range map[string]map[string]int{
		"/v1/bundles/latest":                 {"": 401, devKey: 400, "some-other-key-0123456789": 401},
		"/v1/bundles/latest?environment=qa":  {"": 401, prodKey: 404},
		"/v1/bundles/latest?environment=dev": {"": 401, prodKey: 401, devKey: 404}, // 404: nothing is published yet
	} {
		for key, status := range want {
			if got := get(path, key); got != status {
				t.Errorf("%s with key %.8s: %d, want %d", path, key, got, status)
			}
		}
	}
}

func TestEnvironmentKeysAreChecked(t *testing.T) {
	for setting, want := range map[string]string{
		"dev":           "environment=key",
		"qa=" + devKey:  "'qa' is not an environment",
		"dev=short":     "at least 16 characters",
		"dev=" + devKey: "'prod' has no key", // no general key in this case
		"=" + devKey:    "environment=key",
		"dev=" + devKey + ",prod=" + prodKey + ",": "",
	} {
		cfg, err := config.Load(config.Studio, config.Source{Env: []string{"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + testToken,
			"PM_STUDIO_INTERFACES_LISTEN=127.0.0.1:0", "PM_STUDIO_ENVIRONMENTS=dev,prod", "PM_STUDIO_INTERFACES_BUNDLES_ENVIRONMENT_KEYS=" + setting}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = New(context.Background(), cfg, Options{Store: NewMemoryStore(), Log: io.Discard})
		if want == "" && err != nil {
			t.Errorf("%q: %v", setting, err)
		}
		if want != "" && (err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "interfaces.bundles.environmentKeys")) {
			t.Errorf("%q: want an error with %q, got %v", setting, want, err)
		}
		if err != nil && strings.Contains(err.Error(), devKey) {
			t.Errorf("%q: the error repeats a key: %v", setting, err)
		}
		if strings.Contains(cfg.MaskedJSON(), devKey) {
			t.Errorf("%q: the masked configuration shows a key", setting)
		}
	}
}
