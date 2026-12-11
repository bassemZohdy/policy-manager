package demo

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	studio "github.com/bassemZohdy/policy-manager/studio-api"
	"github.com/bassemZohdy/policy-manager/verdict"
)

const (
	token      = "demo-test-studio-token-0123"
	bundleKey  = "demo-test-bundle-key-012345"
	verdictKey = "demo-test-verdict-key-01234"
)

// The demo as the quickstart runs it: seed the three policies through the
// Studio API, then every demo request gets the expected decision from a
// Verdict that requires an API key. Three purposes, one engine, no code
// change (FEAT-004.6).
func TestDemo(t *testing.T) {
	ctx := context.Background()
	scfg, err := config.Load(config.Studio, config.Source{Env: []string{
		"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + token,
		"PM_STUDIO_INTERFACES_BUNDLES_API_KEY=" + bundleKey, "PM_STUDIO_INTERFACES_LISTEN=127.0.0.1:0",
	}})
	if err != nil {
		t.Fatal(err)
	}
	st, err := studio.New(ctx, scfg, studio.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Start(); err != nil {
		t.Fatal(err)
	}
	vcfg, err := config.Load(config.Verdict, config.Source{Env: []string{
		"PM_VERDICT_SYNC_URL=http://" + st.Addr() + "/v1/bundles/latest", "PM_VERDICT_SYNC_API_KEY=" + bundleKey,
		"PM_VERDICT_SYNC_INTERVAL=100ms", "PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0",
		"PM_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "PM_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=" + verdictKey,
		"PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0", "PM_VERDICT_DECISION_LOG_SINK=discard",
	}})
	if err != nil {
		t.Fatal(err)
	}
	vd, err := verdict.New(vcfg, verdict.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := vd.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		vd.Shutdown(c)
		st.Shutdown(c)
	})

	var out bytes.Buffer
	c := &Client{Out: &out, Wait: 10 * time.Second}
	studioURL, verdictURL := "http://"+st.Addr(), "http://"+vd.Addr(verdict.InterfaceHTTP)

	if _, err := c.Seed(ctx, studioURL, "wrong-token-0123456789", "policies"); err == nil || !strings.Contains(err.Error(), "refused the token") {
		t.Errorf("a wrong token must stop the seed at once: %v", err)
	}
	n, err := c.Seed(ctx, studioURL, token, "policies")
	if err != nil || n != 3 {
		t.Fatalf("seed: published %d, %v\n%s", n, err, out.String())
	}
	// Seeding again changes nothing: an edit made in the UI survives a restart.
	if n, err := c.Seed(ctx, studioURL, token, "policies"); err != nil || n != 0 {
		t.Errorf("second seed: published %d, %v", n, err)
	}

	reqs, err := LoadRequests("requests.yaml")
	if err != nil {
		t.Fatal(err)
	}
	policies := map[string]bool{}
	for _, r := range reqs {
		policies[r.Policy] = true
	}
	if len(policies) != 3 {
		t.Errorf("the demo requests cover %d policies, want 3", len(policies))
	}
	out.Reset()
	failed, err := c.Try(ctx, verdictURL, verdictKey, reqs)
	if err != nil || failed != 0 {
		t.Fatalf("try: %d failed, %v\n%s", failed, err, out.String())
	}
	if _, err := c.Try(ctx, verdictURL, "wrong-key-0123456789abc", reqs); err == nil || !strings.Contains(err.Error(), "refused the API key") {
		t.Errorf("a wrong API key must be reported: %v", err)
	}
	// A wrong expectation is reported, not hidden.
	bad := []Request{{Name: "wrong on purpose", Policy: "transfer-fee", Input: map[string]any{"amount": 1, "tier": "standard"}, Expect: map[string]any{"outcome": 99}}}
	out.Reset()
	if failed, err := c.Try(ctx, verdictURL, verdictKey, bad); err != nil || failed != 1 || !strings.Contains(out.String(), "outcome is 2.5, expected 99") {
		t.Errorf("a differing decision must count as failed: %d %v\n%s", failed, err, out.String())
	}
}
