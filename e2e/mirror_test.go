package e2e

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/sign"
	"github.com/bassemZohdy/policy-manager/mirror"
	studio "github.com/bassemZohdy/policy-manager/studio-api"
	"github.com/bassemZohdy/policy-manager/verdict"
)

const mirrorKey = "e2e-mirror-key-0123456789ab"

func startMirror(t *testing.T, upstream string, env ...string) *mirror.Runtime {
	t.Helper()
	cfg, err := config.Load(config.Mirror, config.Source{Env: append([]string{
		"PM_MIRROR_UPSTREAM_URL=" + upstream, "PM_MIRROR_UPSTREAM_API_KEY=" + bundleKey, "PM_MIRROR_UPSTREAM_INTERVAL=100ms", "PM_MIRROR_UPSTREAM_TIMEOUT=1s",
		"PM_MIRROR_INTERFACES_LISTEN=127.0.0.1:0", "PM_MIRROR_INTERFACES_API_KEY=" + mirrorKey, "PM_MIRROR_INTERFACES_EVENTS_KEEP_ALIVE=1s",
	}, env...)})
	if err != nil {
		t.Fatal(err)
	}
	m, err := mirror.New(cfg, mirror.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		m.Shutdown(ctx)
	})
	return m
}

// FR-3.7, ADR-036: the runtimes of a region sync from a mirror. They get
// the bundles Studio signs, unchanged; Studio still decides which instance
// gets which bundle during a rollout and still sees the fleet and the
// decisions; a change reaches a runtime that does not poll; and while
// Studio cannot be reached the mirror serves what it has, also after its
// own restart.
func TestBundleMirror(t *testing.T) {
	private, public, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	st := startStudio(t, nil, "PM_STUDIO_ENVIRONMENTS=prod", "PM_STUDIO_SIGNING_PRIVATE_KEY="+private, "PM_STUDIO_DECISIONS_ENABLED=true",
		"PM_STUDIO_DISTRIBUTION_PUSH_SSE_ENABLED=true", "PM_STUDIO_DISTRIBUTION_PUSH_SSE_KEEP_ALIVE=1s", "PM_STUDIO_DISTRIBUTION_ROLLOUT_INITIAL_SHARE=prod=50")
	stopped := false
	stopStudio := func() {
		if !stopped {
			stopped = true
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			st.Shutdown(ctx)
		}
	}
	defer stopStudio()
	studioURL := "http://" + st.Addr()
	cache := t.TempDir()
	mr := startMirror(t, studioURL, "PM_MIRROR_ENVIRONMENTS=prod", "PM_MIRROR_UPSTREAM_TRUSTED_KEYS="+public, "PM_MIRROR_CACHE_DIR="+cache)
	mirrorURL := "http://" + mr.Addr()

	instance := func(prefix string, from, to int) string {
		for n := 0; ; n++ {
			if b := studio.RolloutBucket(fmt.Sprintf("%s-%d", prefix, n)); b >= from && b < to {
				return fmt.Sprintf("%s-%d", prefix, n)
			}
		}
	}
	// A runtime of the region knows the mirror and nothing else.
	behindMirror := func(base, id string, env ...string) *verdict.Runtime {
		return startVerdict(t, base+"/v1/bundles/latest", append([]string{
			"PM_VERDICT_SYNC_API_KEY=" + mirrorKey, "PM_VERDICT_SYNC_ENVIRONMENT=prod", "PM_VERDICT_SYNC_TRUSTED_KEYS=" + public, "PM_VERDICT_SYNC_REPORT_INSTANCE_ID=" + id,
		}, env...)...)
	}
	decide := func(rt *verdict.Runtime) (version int, bundle string) {
		s, out := call(t, "POST", "http://"+rt.Addr(verdict.InterfaceHTTP)+"/v1/decide", "",
			map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}})
		if s != 200 {
			return 0, ""
		}
		trace := out["trace"].(map[string]any)
		v, _ := trace["version"].(float64)
		return int(v), fmt.Sprint(trace["bundle"])
	}
	on := func(what string, rt *verdict.Runtime, version int) string {
		t.Helper()
		hash := ""
		eventually(t, what, func() bool {
			v, b := decide(rt)
			hash = b
			return v == version
		})
		return hash
	}
	doc := example(t, "guardrail-agent-tool.yaml")
	delete(doc, "version")
	release := func(n int) {
		t.Helper()
		doc["description"] = fmt.Sprintf("release %d", n)
		publish(t, studioURL, doc)
	}

	release(1)
	direct := startVerdict(t, studioURL+"/v1/bundles/latest", "PM_VERDICT_SYNC_ENVIRONMENT=prod", "PM_VERDICT_SYNC_TRUSTED_KEYS="+public, "PM_VERDICT_SYNC_REPORT_INSTANCE_ID="+instance("direct", 50, 100))
	// One runtime of the region is notified and does not poll; it is in
	// the half that gets a new bundle first. The other polls and is in
	// the half that waits.
	early, late := instance("early", 0, 50), instance("late", 50, 100)
	notified := behindMirror(mirrorURL, early, "PM_VERDICT_SYNC_INTERVAL=1h", "PM_VERDICT_SYNC_PUSH_ENABLED=true", "PM_VERDICT_SYNC_PUSH_URL="+mirrorURL+"/v1/bundles/events",
		"PM_VERDICT_DECISION_LOG_SHIP_ENABLED=true", "PM_VERDICT_DECISION_LOG_SHIP_URL="+mirrorURL+"/v1/decisions", "PM_VERDICT_DECISION_LOG_SHIP_INTERVAL=100ms")
	polling := behindMirror(mirrorURL, late)

	// The same signed bundle, from Studio and through the mirror.
	first := on("version 1 from Studio", direct, 1)
	if got := on("version 1 through the mirror", polling, 1); got != first {
		t.Fatalf("the mirror must hand on the bundle of Studio: %s, Studio serves %s", got, first)
	}
	on("version 1 on the notified runtime", notified, 1)

	// A release starts a rollout to half the instances. Studio decides who
	// is in that half, also behind the mirror, and the runtime that does
	// not poll learns of it through the mirror's stream.
	release(2)
	began := time.Now()
	second := on("version 2 on the notified runtime behind the mirror", notified, 2)
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("a notified runtime behind a mirror must have the bundle within 5s, took %s", took)
	}
	time.Sleep(500 * time.Millisecond) // five polls
	if v, b := decide(polling); v != 1 || b != first {
		t.Fatalf("an instance outside the share keeps the stable bundle behind the mirror: version %d", v)
	}
	if v, _ := decide(direct); v != 1 {
		t.Fatalf("the runtime that syncs from Studio is outside the share too: version %d", v)
	}

	// Studio sees the runtimes of the region and their decisions.
	eventually(t, "the fleet view to show the runtimes behind the mirror", func() bool {
		_, m := call(t, "GET", studioURL+"/v1/runtimes", token, nil)
		found := map[string]string{}
		for _, r := range m["runtimes"].([]any) {
			rt := r.(map[string]any)
			found[fmt.Sprint(rt["id"])] = fmt.Sprint(rt["bundle"])
		}
		return found[early] == second && found[late] == first
	})
	eventually(t, "decision records to arrive through the mirror", func() bool {
		_, m := call(t, "GET", studioURL+"/v1/decisions?policy=agent-tool-guardrail", token, nil)
		list, _ := m["decisions"].([]any)
		return len(list) > 0 && list[0].(map[string]any)["runtime"] == early
	})

	// The mirror asks for its key, serves only its environments, and says
	// nothing else about itself.
	for name, c := range map[string]struct {
		url, key string
		status   int
	}{
		"no key":              {mirrorURL + "/v1/bundles/latest?environment=prod", "", 401},
		"the upstream's key":  {mirrorURL + "/v1/bundles/latest?environment=prod", bundleKey, 401},
		"another environment": {mirrorURL + "/v1/bundles/latest?environment=staging", mirrorKey, 404},
		"no environment":      {mirrorURL + "/v1/bundles/latest", mirrorKey, 404},
		"events without key":  {mirrorURL + "/v1/bundles/events?environment=prod", "", 401},
	} {
		if s, m := call(t, "GET", c.url, c.key, nil); s != c.status || strings.Contains(fmt.Sprint(m), bundleKey) {
			t.Errorf("%s: %d %v", name, s, m)
		}
	}
	if s, m := call(t, "GET", mirrorURL+"/readyz", "", nil); s != 200 || m["environments"].(map[string]any)["prod"].(map[string]any)["upstream"] != "reachable" {
		t.Errorf("readyz: %d %v", s, m)
	}

	// Studio goes away. The runtimes keep deciding, and the mirror still
	// has an answer for each: an instance gets again what Studio chose
	// for it, and one that starts fresh gets the stable bundle.
	stopStudio()
	eventually(t, "the mirror to notice", func() bool {
		_, m := call(t, "GET", mirrorURL+"/readyz", "", nil)
		return m["environments"].(map[string]any)["prod"].(map[string]any)["upstream"] == "unreachable"
	})
	if s, m := call(t, "GET", mirrorURL+"/readyz", "", nil); s != 200 {
		t.Errorf("a mirror with a bundle is ready without its upstream: %d %v", s, m)
	}
	if v, _ := decide(notified); v != 2 {
		t.Errorf("the notified runtime keeps version 2: %d", v)
	}
	restarted := behindMirror(mirrorURL, early)
	if got := on("the instance of the share, started again while Studio is away", restarted, 2); got != second {
		t.Errorf("it gets the bundle Studio chose for it: %s, want %s", got, second)
	}
	fresh := behindMirror(mirrorURL, instance("fresh", 0, 50))
	if got := on("an instance the mirror has not seen, while Studio is away", fresh, 1); got != first {
		t.Errorf("it gets the stable bundle: %s, want %s", got, first)
	}
	time.Sleep(300 * time.Millisecond)
	if v, _ := decide(polling); v != 1 {
		t.Errorf("the polling runtime keeps its bundle: %d", v)
	}

	// The mirror itself restarts while Studio is away: it has the stable
	// bundle on disk, with the signature the runtimes check.
	again := startMirror(t, studioURL, "PM_MIRROR_ENVIRONMENTS=prod", "PM_MIRROR_UPSTREAM_TRUSTED_KEYS="+public, "PM_MIRROR_CACHE_DIR="+cache)
	afterRestart := behindMirror("http://"+again.Addr(), instance("later", 50, 100))
	if got := on("a runtime behind the restarted mirror", afterRestart, 1); got != first {
		t.Errorf("the restarted mirror serves the saved bundle: %s, want %s", got, first)
	}
}

// A mirror cannot make a runtime accept anything Studio did not sign. Here
// the mirror checks nothing and its upstream is not the Studio whose key
// the runtime trusts.
func TestMirrorCannotForge(t *testing.T) {
	_, public, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	other := startStudio(t, nil)
	defer other.Shutdown(context.Background())
	publish(t, "http://"+other.Addr(), example(t, "guardrail-agent-tool.yaml"))
	careless := startMirror(t, "http://"+other.Addr())
	eventually(t, "the mirror to have the bundle", func() bool {
		s, _ := call(t, "GET", "http://"+careless.Addr()+"/readyz", "", nil)
		return s == 200
	})
	rt := startVerdict(t, "http://"+careless.Addr()+"/v1/bundles/latest", "PM_VERDICT_SYNC_API_KEY="+mirrorKey, "PM_VERDICT_SYNC_TRUSTED_KEYS="+public)
	time.Sleep(500 * time.Millisecond) // five polls
	if s, m := call(t, "POST", "http://"+rt.Addr(verdict.InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}}); s != 503 || !strings.Contains(fmt.Sprint(m), "NO_BUNDLE") {
		t.Fatalf("a runtime that verifies signatures takes nothing unsigned from a mirror: %d %v", s, m)
	}
	// A mirror that verifies does not even keep it.
	careful := startMirror(t, "http://"+other.Addr(), "PM_MIRROR_UPSTREAM_TRUSTED_KEYS="+public)
	time.Sleep(500 * time.Millisecond)
	if s, m := call(t, "GET", "http://"+careful.Addr()+"/readyz", "", nil); s != 503 {
		t.Errorf("a mirror with trusted keys keeps no unsigned bundle: %d %v", s, m)
	}
	if s, m := call(t, "GET", "http://"+careful.Addr()+"/v1/bundles/latest", mirrorKey, nil); s != 503 || !strings.Contains(fmt.Sprint(m), "UPSTREAM_UNAVAILABLE") {
		t.Errorf("and serves none: %d %v", s, m)
	}
}
