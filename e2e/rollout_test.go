package e2e

import (
	"context"
	"fmt"
	"testing"
	"time"

	studio "github.com/bassemZohdy/policy-manager/studio-api"
	"github.com/bassemZohdy/policy-manager/verdict"
)

// FR-3.6, ADR-027, NFR-4: a change reaches a share of an environment's
// runtimes first, the share is raised in one step, and a rollback has
// every runtime back on the version from before within the propagation
// target. Half the runtimes are notified and poll once an hour, half only
// poll.
func TestGradualRolloutAcrossRuntimes(t *testing.T) {
	st := startStudio(t, nil, "PM_STUDIO_ENVIRONMENTS=prod", "PM_STUDIO_DISTRIBUTION_ROLLOUT_INITIAL_SHARE=prod=25",
		"PM_STUDIO_DISTRIBUTION_PUSH_SSE_ENABLED=true", "PM_STUDIO_DISTRIBUTION_PUSH_SSE_KEEP_ALIVE=1s")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st.Shutdown(ctx)
	}()
	studioURL := "http://" + st.Addr()

	// Two instances for each quarter of the buckets: one that is
	// notified, one that polls.
	type runtime struct {
		id     string
		bucket int
		rt     *verdict.Runtime
	}
	var fleet []runtime
	for quarter := 0; quarter < 4; quarter++ {
		for n, found := 0, 0; found < 2; n++ {
			id := fmt.Sprintf("verdict-%d", n)
			if b := studio.RolloutBucket(id); b >= quarter*25 && b < quarter*25+25 {
				env := []string{"PM_VERDICT_SYNC_ENVIRONMENT=prod", "PM_VERDICT_SYNC_REPORT_INSTANCE_ID=" + id}
				if found == 0 {
					env = append(env, "PM_VERDICT_SYNC_PUSH_ENABLED=true", "PM_VERDICT_SYNC_INTERVAL=1h")
				}
				fleet = append(fleet, runtime{id, b, startVerdict(t, studioURL+"/v1/bundles/latest", env...)})
				found++
			}
		}
	}
	version := func(rt *verdict.Runtime) int {
		s, out := call(t, "POST", "http://"+rt.Addr(verdict.InterfaceHTTP)+"/v1/decide", "",
			map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}})
		if s != 200 {
			return 0
		}
		v, _ := out["trace"].(map[string]any)["version"].(float64)
		return int(v)
	}
	// The propagation target is 5 s with notification and 30 s with
	// polling (NFR-4); these runtimes poll every 100 ms, so 5 s holds for
	// all of them.
	const target = 5 * time.Second
	// settle waits until every runtime below the share decides with one
	// version and the others with another, and says how long it took.
	settle := func(what string, share, inShare, outside int) time.Duration {
		t.Helper()
		began := time.Now()
		for {
			wrong := ""
			for _, r := range fleet {
				want := outside
				if r.bucket < share {
					want = inShare
				}
				if got := version(r.rt); got != want {
					wrong = fmt.Sprintf("%s (bucket %d) decides with version %d, want %d", r.id, r.bucket, got, want)
					break
				}
			}
			if wrong == "" {
				took := time.Since(began)
				t.Logf("%s: after %s", what, took.Round(time.Millisecond))
				return took
			}
			if time.Since(began) > target {
				t.Fatalf("%s: not there after %s: %s", what, target, wrong)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	// holds checks that the picture stays as it is: nobody outside the
	// share picks the new bundle up a little later.
	holds := func(what string, share, inShare, outside int) {
		t.Helper()
		time.Sleep(500 * time.Millisecond) // five polls
		if took := settle(what+" (still)", share, inShare, outside); took > 100*time.Millisecond {
			t.Errorf("%s: the runtimes moved after they had settled", what)
		}
	}
	rollout := func() map[string]any {
		t.Helper()
		_, m := call(t, "GET", studioURL+"/v1/environments", token, nil)
		r, _ := m["environments"].([]any)[0].(map[string]any)["rollout"].(map[string]any)
		return r
	}
	doc := example(t, "guardrail-agent-tool.yaml")
	delete(doc, "version")
	release := func(n int) {
		t.Helper()
		doc["description"] = fmt.Sprintf("release %d", n)
		publish(t, studioURL, doc)
	}

	// The first version goes to everyone.
	release(1)
	settle("version 1 everywhere", 100, 1, 1)

	// Version 2 reaches a quarter of the runtimes, and stays there.
	release(2)
	settle("version 2 on 25 percent", 25, 2, 1)
	holds("version 2 on 25 percent", 25, 2, 1)
	eventually(t, "Studio to count the runtimes on each side", func() bool {
		r := rollout()
		return r != nil && r["share"] == float64(25) && r["runtimesInShare"] == float64(2) && r["runtimesOutside"] == float64(6)
	})

	// One step raises the share: half the runtimes, the notified ones
	// included, although their bundle hash was announced before.
	if s, m := call(t, "POST", studioURL+"/v1/environments/prod/rollout", token, map[string]any{"share": 50}); s != 200 {
		t.Fatalf("raise: %d %v", s, m)
	}
	settle("version 2 on 50 percent", 50, 2, 1)
	holds("version 2 on 50 percent", 50, 2, 1)

	// One step withdraws it: every runtime is back on the content of
	// version 1, those that had version 2 included.
	if s, m := call(t, "POST", studioURL+"/v1/environments/prod/rollback", token, nil); s != 200 {
		t.Fatalf("rollback: %d %v", s, m)
	}
	if took := settle("rolled back to version 1", 100, 1, 1); took > target {
		t.Errorf("a rollback must reach every runtime within %s, took %s", target, took)
	}
	if r := rollout(); r != nil {
		t.Fatalf("a rollback ends the rollout: %v", r)
	}
	eventually(t, "every runtime to report the bundle of the rollback", func() bool {
		_, m := call(t, "GET", studioURL+"/v1/runtimes", token, nil)
		runtimes, _ := m["runtimes"].([]any)
		for _, r := range runtimes {
			if r := r.(map[string]any); r["bundle"] != r["expectedBundle"] || r["rollout"] != nil {
				return false
			}
		}
		return len(runtimes) == len(fleet)
	})

	// The next change is rolled out again, and this time to the end.
	release(3)
	settle("version 3 on 25 percent", 25, 3, 1)
	if s, m := call(t, "POST", studioURL+"/v1/environments/prod/rollout", token, map[string]any{"share": 100}); s != 200 {
		t.Fatalf("complete: %d %v", s, m)
	}
	settle("version 3 everywhere", 100, 3, 3)
}
