package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/spec"
)

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// instanceIn returns an instance id whose rollout bucket is in [from, to).
func instanceIn(t *testing.T, from, to int) string {
	t.Helper()
	for i := 0; i < 10000; i++ {
		id := fmt.Sprintf("verdict-%d", i)
		if b := RolloutBucket(id); b >= from && b < to {
			return id
		}
	}
	t.Fatalf("no instance id with a bucket in [%d, %d)", from, to)
	return ""
}

// FR-3.6, ADR-027: in an environment that takes changes in steps, a new
// bundle reaches a share of the runtimes first, the share is raised in
// one step, and a rollback puts every runtime back on the versions from
// before.
func TestGradualRolloutAndRollback(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "PM_STUDIO_ENVIRONMENTS=dev,prod", "PM_STUDIO_DISTRIBUTION_ROLLOUT_INITIAL_SHARE=prod=30", "PM_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey)
		runtime := client{t: t, h: c.h, token: bundleKey}
		first, second, last := instanceIn(t, 0, 30), instanceIn(t, 30, 60), instanceIn(t, 60, 100)
		// served is the bundle hash each kind of runtime gets from prod: the
		// three instances, and one that does not say who it is.
		sequences := map[string]int64{}
		served := func() [4]string {
			t.Helper()
			var out [4]string
			for i, instance := range []string{first, second, last, ""} {
				headers := []string{}
				if instance != "" {
					headers = []string{HeaderInstance, instance}
				}
				s, _, h, raw := runtime.do("GET", "/v1/bundles/latest?environment=prod", nil, headers...)
				if s != 200 {
					t.Fatalf("bundle for %q: %d", instance, s)
				}
				out[i] = h.Get("X-Bundle-Hash")
				seq, err := bundle.Sequence(raw)
				if err != nil {
					t.Fatal(err)
				}
				sequences[out[i]] = seq
			}
			return out
		}
		prod := func() map[string]any {
			t.Helper()
			_, m, _, _ := c.do("GET", "/v1/environments", nil)
			conforms(t, "environments", api+"Environment", mustJSON(t, m["environments"].([]any)[1]))
			return m["environments"].([]any)[1].(map[string]any)
		}
		release := func(id string, change func(doc map[string]any)) int {
			t.Helper()
			doc := example(t, "guardrail-agent-tool.yaml")
			delete(doc, "version")
			doc["id"] = id
			change(doc)
			path, method, body := "/v1/policies", "POST", map[string]any{"document": doc}
			if s, m, _, _ := c.do("GET", "/v1/policies/"+id+"/draft", nil); s == 200 {
				path, method, body["revision"] = "/v1/policies/"+id+"/draft", "PUT", m["revision"]
			}
			if s, m, _, _ := c.do(method, path, body); s != 200 && s != 201 {
				t.Fatalf("save %s: %d %v", id, s, m)
			}
			s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil)
			if s != 201 {
				t.Fatalf("publish %s: %d %v", id, s, m)
			}
			version := int(m["version"].(float64))
			if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": version, "environment": "prod"}); s != 200 {
				t.Fatalf("promote %s: %d %v", id, s, m)
			}
			return version
		}
		inProd := func(id string) any {
			t.Helper()
			_, m, _, _ := c.do("GET", "/v1/policies/"+id, nil)
			for _, d := range m["deployed"].([]any) {
				if d := d.(map[string]any); d["environment"] == "prod" {
					return d["version"]
				}
			}
			return nil
		}
		describe := func(n int) func(map[string]any) {
			return func(doc map[string]any) { doc["description"] = fmt.Sprintf("release %d", n) }
		}

		// The first bundle of an environment goes to everyone: there is
		// nothing to keep the others on.
		release("guard", describe(1))
		h1 := served()
		if h1[0] == "" || h1 != [4]string{h1[0], h1[0], h1[0], h1[0]} {
			t.Fatalf("the first bundle must reach every runtime: %v", h1)
		}
		if e := prod(); e["initialShare"] != float64(30) || e["rollout"] != nil {
			t.Fatalf("before a rollout: %v", e)
		}

		// The next change starts a rollout: 30 percent get it.
		release("guard", describe(2))
		h2 := served()
		if h2[0] == h1[0] || h2 != [4]string{h2[0], h1[0], h1[0], h1[0]} {
			t.Fatalf("at 30 percent only the first instance gets the new bundle: %v (before: %s)", h2, h1[0])
		}
		ro := prod()["rollout"].(map[string]any)
		if ro["share"] != float64(30) || ro["bundle"] != h2[0] || ro["stableBundle"] != h1[0] || ro["startedBy"] != "api-token" || ro["runtimesInShare"] != float64(1) || ro["runtimesOutside"] != float64(2) {
			t.Fatalf("rollout: %v", ro)
		}
		_, fleet, _, _ := c.do("GET", "/v1/runtimes", nil)
		for _, r := range fleet["runtimes"].([]any) {
			r := r.(map[string]any)
			want, bundle := "stable", h1[0]
			if r["id"] == first {
				want, bundle = "new", h2[0]
			}
			if r["rollout"] != want || r["expectedBundle"] != bundle {
				t.Errorf("runtime %v: rollout %v, expected bundle %v; want %s and %s", r["id"], r["rollout"], r["expectedBundle"], want, bundle)
			}
		}

		// The share is raised, never lowered.
		for share, want := range map[int]int{0: 400, 101: 400, 30: 409, 10: 409} {
			if s, m, _, _ := c.do("POST", "/v1/environments/prod/rollout", map[string]any{"share": share}); s != want {
				t.Errorf("share %d: %d %v", share, s, m)
			}
		}
		if s, m, _, _ := c.do("POST", "/v1/environments/prod/rollout", map[string]any{}); s != 400 {
			t.Errorf("no share: %d %v", s, m)
		}
		s, m, _, raw := c.do("POST", "/v1/environments/prod/rollout", map[string]any{"share": 60})
		if s != 200 || m["rollout"].(map[string]any)["share"] != float64(60) || m["rollout"].(map[string]any)["runtimesInShare"] != float64(2) {
			t.Fatalf("raise to 60: %d %v", s, m)
		}
		conforms(t, "environment", api+"Environment", raw)
		if h := served(); h != [4]string{h2[0], h2[0], h1[0], h1[0]} {
			t.Fatalf("at 60 percent the second instance joins: %v", h)
		}

		// A change during the rollout joins it at its share.
		release("guard", describe(3))
		h3 := served()
		if h3[0] == h2[0] || h3 != [4]string{h3[0], h3[0], h1[0], h1[0]} {
			t.Fatalf("a change during the rollout reaches the share and nobody else: %v", h3)
		}
		if ro := prod()["rollout"].(map[string]any); ro["share"] != float64(60) || ro["stableBundle"] != h1[0] {
			t.Fatalf("the rollout keeps its share and its stable bundle: %v", ro)
		}

		// 100 percent ends the rollout.
		if s, m, _, _ := c.do("POST", "/v1/environments/prod/rollout", map[string]any{"share": 100}); s != 200 || m["rollout"] != nil {
			t.Fatalf("raise to 100: %d %v", s, m)
		}
		if h := served(); h != [4]string{h3[0], h3[0], h3[0], h3[0]} {
			t.Fatalf("after the rollout every runtime has the bundle: %v", h)
		}
		if s, m, _, _ := c.do("POST", "/v1/environments/prod/rollout", map[string]any{"share": 100}); s != 409 {
			t.Fatalf("raising without a rollout: %d %v", s, m)
		}

		// A rollback during a rollout: everyone goes to the versions from
		// before, in a bundle that is newer than every bundle served so far.
		release("guard", describe(4))
		release("extra", describe(1)) // a policy the rollout brings into prod
		h4 := served()
		if h4 != [4]string{h4[0], h3[0], h3[0], h3[0]} || inProd("guard") != float64(4) || inProd("extra") != float64(1) {
			t.Fatalf("the next rollout starts at 30 percent again: %v", h4)
		}
		s, m, _, raw = c.do("POST", "/v1/environments/prod/rollback", nil)
		if s != 200 || m["rollout"] != nil || m["policies"] != float64(1) {
			t.Fatalf("rollback: %d %v", s, m)
		}
		conforms(t, "environment", api+"Environment", raw)
		h5 := served()
		if h5 != [4]string{h5[0], h5[0], h5[0], h5[0]} || h5[0] == h4[0] || h5[0] == h3[0] {
			t.Fatalf("after a rollback every runtime gets one new bundle: %v", h5)
		}
		if sequences[h5[0]] <= sequences[h4[0]] || sequences[h4[0]] <= sequences[h3[0]] {
			t.Fatalf("the bundle of a rollback must be newer than what it replaces: %v", sequences)
		}
		if inProd("guard") != float64(3) || inProd("extra") != nil {
			t.Fatalf("the versions from before the rollout must be active again: guard %v, extra %v", inProd("guard"), inProd("extra"))
		}
		// What was rolled back can be promoted again, and that is a rollout.
		if s, m, _, _ := c.do("POST", "/v1/policies/extra/promote", map[string]any{"version": 1, "environment": "prod"}); s != 200 {
			t.Fatalf("promote again: %d %v", s, m)
		}
		if ro, _ := prod()["rollout"].(map[string]any); ro == nil || ro["share"] != float64(30) || ro["stableBundle"] != h5[0] {
			t.Fatalf("a promotion after a rollback is rolled out in steps: %v", ro)
		}
		if s, _, _, _ := c.do("POST", "/v1/environments/prod/rollout", map[string]any{"share": 100}); s != 200 {
			t.Fatalf("raise: %d", s)
		}

		// A rollback without a rollout undoes the newest deployment, and a
		// second one undoes the first.
		if s, m, _, _ := c.do("POST", "/v1/environments/prod/rollback", nil); s != 200 || inProd("extra") != nil {
			t.Fatalf("rollback of the last promotion: %d %v, extra %v", s, m, inProd("extra"))
		}
		if s, m, _, _ := c.do("POST", "/v1/environments/prod/rollback", nil); s != 200 || inProd("extra") != float64(1) || m["rollout"] != nil {
			t.Fatalf("rollback of the rollback: %d %v, extra %v", s, m, inProd("extra"))
		}

		// Every step is in the audit log.
		_, m, _, _ = c.do("GET", "/v1/audit?limit=200", nil)
		var steps []string
		for _, e := range m["entries"].([]any) {
			e := e.(map[string]any)
			if a := e["action"].(string); strings.HasPrefix(a, "rollout.") || a == ActionEnvRollback {
				d := e["details"].(map[string]any)
				steps = append([]string{fmt.Sprintf("%s %v", a, d["share"])}, steps...)
				if d["environment"] != "prod" || e["policy"] != "" {
					t.Errorf("a rollout entry names its environment and no policy: %v", e)
				}
			}
		}
		want := "rollout.start 30, rollout.raise 60, rollout.complete 100, rollout.start 30, environment.rollback 30, rollout.start 30, rollout.complete 100, environment.rollback <nil>, environment.rollback <nil>"
		if got := strings.Join(steps, ", "); got != want {
			t.Fatalf("audit:\n got %s\nwant %s", got, want)
		}
		_, m, _, _ = c.do("GET", "/v1/audit?policy=guard&limit=200", nil)
		if !strings.Contains(fmt.Sprint(m), "rolloutShare:30") {
			t.Errorf("the promotion that started a rollout must say so: %v", m)
		}

		// dev is not listed: a change there reaches every runtime at once.
		if s, _, h, _ := runtime.do("GET", "/v1/bundles/latest?environment=dev", nil, HeaderInstance, last); s != 200 || h.Get("X-Bundle-Hash") == "" {
			t.Fatalf("dev: %d", s)
		}
		_, m, _, _ = c.do("GET", "/v1/environments", nil)
		if dev := m["environments"].([]any)[0].(map[string]any); dev["rollout"] != nil || dev["initialShare"] != nil {
			t.Fatalf("dev takes no steps: %v", dev)
		}
	})
}

func TestRollbackNeedsSomethingToGoBackTo(t *testing.T) {
	rt, c := newStudio(t, NewMemoryStore(), "PM_STUDIO_ENVIRONMENTS=dev,prod")
	if s, m, _, _ := c.do("POST", "/v1/environments/prod/rollback", nil); s != 409 {
		t.Fatalf("rollback of an empty environment: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/environments/qa/rollback", nil); s != 404 {
		t.Fatalf("rollback of an unknown environment: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/environments/qa/rollout", map[string]any{"share": 50}); s != 404 {
		t.Fatalf("rollout in an unknown environment: %d %v", s, m)
	}
	// The only policy of an environment cannot be rolled out of it: a
	// bundle needs a policy.
	doc := example(t, "guardrail-agent-tool.yaml")
	delete(doc, "version")
	c.do("POST", "/v1/policies", map[string]any{"document": doc})
	if s, m, _, _ := c.do("POST", "/v1/policies/agent-tool-guardrail/publish", nil); s != 201 {
		t.Fatalf("publish: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/environments/dev/rollback", nil); s != 409 || !strings.Contains(fmt.Sprint(m), "without any policy") {
		t.Fatalf("rollback of the only deployment: %d %v", s, m)
	}
	if _, err := rt.Service().RollBackEnvironment(context.Background(), "dev"); err == nil {
		t.Fatal("the service must refuse it too")
	}
}

func TestRolloutSharesSetting(t *testing.T) {
	envs := []string{"dev", "prod"}
	if got, err := ParseRolloutShares(" prod = 10 , dev=100,", envs); err != nil || got["prod"] != 10 || got["dev"] != 100 || len(got) != 2 {
		t.Fatalf("shares: %v %v", got, err)
	}
	if got, err := ParseRolloutShares("", envs); err != nil || len(got) != 0 {
		t.Fatalf("no shares: %v %v", got, err)
	}
	for _, bad := range []string{"prod", "prod=0", "prod=101", "prod=ten", "qa=10", "prod=10,prod=20"} {
		if _, err := ParseRolloutShares(bad, envs); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	// The same instances go first every time, and a share only grows.
	for i := 0; i < 200; i++ {
		id := fmt.Sprintf("instance-%d", i)
		b := RolloutBucket(id)
		if b < 0 || b > 99 || b != RolloutBucket(id) || inShare(id, b) || !inShare(id, b+1) {
			t.Fatalf("bucket of %s: %d", id, b)
		}
	}
	if inShare("", 99) || inShare("not an id", 99) {
		t.Fatal("an instance that does not say who it is waits for the end of a rollout")
	}
}

// A rollout and a rollback change a whole environment: a role limited to
// a namespace cannot do either, and neither can a role without 'publish'.
func TestRolloutNeedsPublishEverywhere(t *testing.T) {
	iss, c := newOIDCStudio(t, withNamespaces(t))
	for who, as := range map[string]client{
		"a publisher of one namespace": c.as(iss, "sam", "publisher@security"),
		"an author":                    c.as(iss, "dana", "author"),
		"a reviewer":                   c.as(iss, "rae", "reviewer"),
	} {
		for _, path := range []string{"/v1/environments/default/rollout", "/v1/environments/dev/rollback"} {
			s, m, _, raw := as.do("POST", path, map[string]any{"share": 50})
			if s != 403 {
				t.Errorf("%s, %s: %d %v", who, path, s, m)
			}
			conforms(t, who, spec.ErrorSchema, raw)
		}
	}
	// A publisher without a limit gets past the check: the answer is about
	// the environment, which has nothing to roll back.
	if s, m, _, _ := c.as(iss, "pat", "publisher").do("POST", "/v1/environments/default/rollback", nil); s != 409 {
		t.Errorf("a publisher: %d %v", s, m)
	}
}
