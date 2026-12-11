package verdict

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/sign"
)

// ADR-022: a bundle that was signed once stays validly signed for ever, so
// a Verdict that verifies signatures also refuses a bundle that is not
// newer than the one it has. Otherwise whoever can answer for the bundle
// address, or write the bundle file, could bring back withdrawn rules.
func TestOlderBundleIsRefused(t *testing.T) {
	private, public, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := sign.ParsePrivateKey(private)
	sequenced := func(sequence int64, version int) []byte {
		raw, _, err := bundle.BuildSequenced("test", sequence, []map[string]any{examplePolicy(t, "guardrail-agent-tool.yaml", version)})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	first, second, third := sequenced(1, 1), sequenced(2, 2), sequenced(3, 3)
	unsequenced := buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 9))
	sameSequence := sequenced(2, 7) // another bundle that claims the place of the second
	file := filepath.Join(t.TempDir(), "bundle.tar.gz")

	run := func(src *MemorySource, env ...string) *Runtime {
		t.Helper()
		base := []string{"PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0", "PM_VERDICT_SYNC_INTERVAL=1h",
			"PM_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest", "PM_VERDICT_SYNC_BUNDLE_FILE=" + file, "PM_VERDICT_SYNC_SAVE_BUNDLE=true"}
		cfg, err := config.Load(config.Verdict, config.Source{Env: append(base, env...)})
		if err != nil {
			t.Fatal(err)
		}
		rt, err := New(cfg, Options{Source: src, Decisions: Discard{}, Log: io.Discard})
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
		rt.SyncOnce(context.Background()) // the first poll; what it did shows in what is served
		return rt
	}
	serving := func(rt *Runtime) int64 { return rt.svc.Bundle().Sequence }
	offer := func(rt *Runtime, src *MemorySource, raw []byte) (string, error) {
		src.SetSigned(raw, signer.Sign(raw))
		return rt.SyncOnce(context.Background())
	}
	trust := "PM_VERDICT_SYNC_TRUSTED_KEYS=" + public

	src := &MemorySource{}
	src.SetSigned(second, signer.Sign(second))
	rt := run(src, trust)
	if serving(rt) != 2 {
		t.Fatalf("serving sequence %d, want 2", serving(rt))
	}
	for name, old := range map[string][]byte{"an older bundle": first, "a bundle without a sequence": unsequenced, "another bundle with the same sequence": sameSequence} {
		result, err := offer(rt, src, old)
		if result != "rejected" || err == nil || serving(rt) != 2 {
			t.Errorf("%s: %s %v, serving sequence %d", name, result, err, serving(rt))
		}
		if err != nil && !strings.Contains(err.Error(), "sync.acceptOlderBundles") {
			t.Errorf("%s: the message must name the way out: %v", name, err)
		}
	}
	if saved, _ := os.ReadFile(file); !bytes.Equal(saved, second) {
		t.Error("a refused bundle must not replace the saved one")
	}
	if _, body := mgmtRaw(t, rt, "/metrics"); !strings.Contains(body, "verdict_bundle_sequence 2") {
		t.Error("the sequence of the active bundle is a metric")
	}
	if _, body := mgmtRaw(t, rt, "/readyz"); !strings.Contains(body, `"sequence":2`) {
		t.Errorf("readiness names the sequence: %s", body)
	}
	// The same bundle again is not a replay, and a newer one is taken.
	if result, err := offer(rt, src, second); err != nil || result == "rejected" {
		t.Errorf("the active bundle offered again: %s %v", result, err)
	}
	if result, err := offer(rt, src, third); result != "updated" || err != nil || serving(rt) != 3 {
		t.Fatalf("a newer bundle: %s %v", result, err)
	}

	// After a restart the saved bundle is the memory: the endpoint
	// cannot hand an older one to a Verdict that had the third.
	src = &MemorySource{}
	src.SetSigned(first, signer.Sign(first))
	again := run(src, trust)
	if serving(again) != 3 {
		t.Errorf("after a restart with an old bundle at the endpoint: serving sequence %d, want 3", serving(again))
	}

	// The way out after the Registry was restored from a backup.
	src = &MemorySource{}
	src.SetSigned(first, signer.Sign(first))
	if recovered := run(src, trust, "PM_VERDICT_SYNC_ACCEPT_OLDER_BUNDLES=true"); serving(recovered) != 1 {
		t.Errorf("with sync.acceptOlderBundles: serving sequence %d, want 1", serving(recovered))
	}

	// Without trusted keys nothing vouches for a sequence, so it decides nothing.
	os.Remove(file)
	os.Remove(file + sign.FileSuffix)
	src = &MemorySource{}
	src.Set(second)
	open := run(src)
	src.Set(first)
	if result, err := open.SyncOnce(context.Background()); result != "updated" || err != nil || serving(open) != 1 {
		t.Errorf("without trusted keys: %s %v", result, err)
	}
}
