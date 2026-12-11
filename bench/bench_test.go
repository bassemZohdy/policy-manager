package bench

import (
	"strings"
	"testing"
	"time"
)

// The harness itself is kept working by CI: a very short run of every case
// must finish without a failed request and produce all three tables. The
// numbers of such a run mean nothing; the measured baseline is BASELINE.md.
func TestHarness(t *testing.T) {
	if testing.Short() {
		t.Skip("runs real listeners for a few seconds")
	}
	rep, err := Run(Options{Sizes: []int{10}, Duration: 300 * time.Millisecond, Warmup: 50 * time.Millisecond, Concurrency: 4, Reload: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.InProcess) != 2 || len(rep.Latency) != 2 || len(rep.Load) != 2 {
		t.Fatalf("cases: %d in-process, %d latency, %d load", len(rep.InProcess), len(rep.Latency), len(rep.Load))
	}
	for _, e := range append(rep.Latency, rep.Load...) {
		if e.Requests == 0 || e.Errors != 0 {
			t.Errorf("%s, %d callers: %d requests, %d errors: %s", e.Interface, e.Concurrency, e.Requests, e.Errors, e.FirstError)
		}
	}
	for _, e := range rep.Load {
		if e.Reloads == 0 {
			t.Errorf("%s: the load run must reload the bundle while requests are in flight", e.Interface)
		}
	}
	md := rep.Markdown("test")
	for _, want := range []string{"In-process evaluation", "Interface latency, one caller", "Interface under load", "cel-go (cel@1)", "| grpc | 10 |"} {
		if !strings.Contains(md, want) {
			t.Errorf("the report lacks %q:\n%s", want, md)
		}
	}
}

func TestPercentile(t *testing.T) {
	s := Samples{}
	for i := 1; i <= 1000; i++ {
		s = append(s, time.Duration(i))
	}
	for q, want := range map[float64]time.Duration{50: 500, 99: 990, 99.9: 999, 100: 1000} {
		if got := s.Percentile(q); got != want {
			t.Errorf("p%v = %d, want %d", q, got, want)
		}
	}
	if (Samples{}).Percentile(99) != 0 {
		t.Error("no samples, no percentile")
	}
}
