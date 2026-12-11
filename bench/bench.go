// Package bench is the benchmark harness of README section 5.10. It measures
// one decision at three levels and reports them separately (NFR-14, NFR-15):
//
//   - in-process: request decoding, input validation and conversion, the
//     whole decision, and response encoding, on one goroutine;
//   - the Verdict HTTP and gRPC interfaces with one caller, which gives the
//     latency each interface adds;
//   - the same interfaces under concurrent load while the bundle is being
//     reloaded, which gives throughput and the error rate.
//
// Percentiles come from every recorded sample, never from averages.
package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/registry"
	"github.com/bassemZohdy/policy-manager/core/service"
	pb "github.com/bassemZohdy/policy-manager/spec/decisionpb"
	"github.com/bassemZohdy/policy-manager/verdict"
)

// Options selects what to run.
type Options struct {
	Sizes       []int         // rules per policy
	Duration    time.Duration // measured time per case
	Warmup      time.Duration
	Concurrency int           // callers in the load runs
	Reload      time.Duration // bundle reload period in the load runs
	ProfileDir  string        // CPU profiles of cases that miss a p99 target; "" disables
	Progress    io.Writer
}

// Targets of README section 5.10.
const (
	TargetInProcessP50 = 200 * time.Microsecond
	TargetInProcessP99 = time.Millisecond
	TargetAddedP99     = 5 * time.Millisecond
	TargetAddedP999    = 10 * time.Millisecond
	TargetErrorRate    = 0.0001
	TargetThroughput   = 10000.0
	TargetPerCoreLow   = 5000.0
)

// Samples is a set of latencies.
type Samples []time.Duration

// Percentile returns the q-th percentile (0 < q <= 100) of sorted samples.
func (s Samples) Percentile(q float64) time.Duration {
	if len(s) == 0 {
		return 0
	}
	i := int(float64(len(s))*q/100+0.999999) - 1
	if i < 0 {
		i = 0
	}
	if i >= len(s) {
		i = len(s) - 1
	}
	return s[i]
}

func (s Samples) sorted() Samples {
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s
}

// InProcess is the result of one in-process case.
type InProcess struct {
	Engine, Language string
	Rules            int
	Decode           Samples // request body to a validated request
	Convert          Samples // input schema validation and conversion for the engine
	Decide           Samples // the whole decision, which includes Convert
	Encode           Samples // decision to response JSON
	PerCore          float64 // decisions per second on one core (decode + decide + encode)
	ResponseBytes    int
}

// Endpoint is the result of one interface case.
type Endpoint struct {
	Interface   string
	Rules       int
	Concurrency int
	Latency     Samples
	Requests    int
	Errors      int
	Reloads     int
	Throughput  float64 // requests per second
	FirstError  string
	Profile     string // file of the CPU profile, when one was recorded
}

// Report is everything one run measured.
type Report struct {
	Options   Options
	Started   time.Time
	InProcess []InProcess
	Latency   []Endpoint // one caller
	Load      []Endpoint // Options.Concurrency callers with bundle reloads
}

// Policy builds a first-match policy with n rules in which only the last
// rule matches the benchmark input, so every rule is evaluated and traced:
// the worst case for a policy of that size.
func Policy(language string, n, version int) map[string]any {
	rules := make([]any, n)
	for i := range rules {
		var when string
		switch language {
		case "cel@1":
			when = fmt.Sprintf(`(input.amount >= %d.0 && input.tier == "premium") || input.country == "c%d"`, 1000+i, i)
		case "scripted@1":
			when = "conditions.no"
			if i == n-1 {
				when = "conditions.yes"
			}
		default:
			panic("bench: no policy generator for " + language)
		}
		rules[i] = map[string]any{"id": fmt.Sprintf("rule-%04d", i), "when": when, "then": map[string]any{"outcome": "DENY", "reason": "Matched the last rule"}}
	}
	schema := map[string]any{"type": "object", "required": []any{"amount", "tier", "country"}, "properties": map[string]any{
		"amount": map[string]any{"type": "number"}, "tier": map[string]any{"type": "string"}, "country": map[string]any{"type": "string"},
	}}
	if language == "scripted@1" {
		schema = map[string]any{"type": "object", "required": []any{"conditions"}, "properties": map[string]any{"conditions": map[string]any{"type": "object"}}}
	}
	return map[string]any{
		"id": "bench", "version": version, "description": fmt.Sprintf("Benchmark policy, %d rules, version %d", n, version),
		"scope": map[string]any{"kind": "benchmark"}, "inputSchema": schema, "language": language,
		"outcomeType": map[string]any{"kind": "enum", "values": []any{"ALLOW", "DENY"}, "closed": "DENY", "open": "ALLOW"},
		"body":        map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": rules},
		"default":     map[string]any{"outcome": "ALLOW"}, "onIndeterminate": "fail-closed", "mode": "enforce",
	}
}

// RequestBody is the decide request that makes only the last of n rules match.
func RequestBody(language string, n int) []byte {
	input := map[string]any{"amount": 500, "tier": "standard", "country": fmt.Sprintf("c%d", n-1)}
	if language == "scripted@1" {
		input = map[string]any{"conditions": map[string]any{"no": false, "yes": true}}
	}
	j, _ := json.Marshal(map[string]any{"policy": "bench", "input": input})
	return j
}

func (o *Options) progress(format string, a ...any) {
	if o.Progress != nil {
		fmt.Fprintf(o.Progress, format+"\n", a...)
	}
}

// Run runs every case.
func Run(o Options) (*Report, error) {
	if o.Concurrency <= 0 {
		o.Concurrency = 32
	}
	if o.Reload <= 0 {
		o.Reload = 500 * time.Millisecond
	}
	reg, err := registry.Default()
	if err != nil {
		return nil, err
	}
	rep := &Report{Options: o, Started: time.Now().UTC()}
	for _, lang := range reg.Languages() {
		for _, n := range o.Sizes {
			o.progress("in-process %s, %d rules", lang, n)
			r, err := runInProcess(reg, lang, n, o)
			if err != nil {
				return nil, err
			}
			rep.InProcess = append(rep.InProcess, r)
		}
	}
	for _, n := range o.Sizes {
		for _, iface := range []string{verdict.InterfaceHTTP, verdict.InterfaceGRPC} {
			o.progress("%s interface, %d rules, 1 caller", iface, n)
			one, err := runEndpoint(iface, n, 1, false, o)
			if err != nil {
				return nil, err
			}
			rep.Latency = append(rep.Latency, one)
			o.progress("%s interface, %d rules, %d callers, reloading", iface, n, o.Concurrency)
			load, err := runEndpoint(iface, n, o.Concurrency, true, o)
			if err != nil {
				return nil, err
			}
			rep.Load = append(rep.Load, load)
		}
	}
	return rep, nil
}

func loadBundle(reg *registry.Registry, lang string, n, version int) ([]byte, *bundle.Loaded, error) {
	raw, _, err := bundle.Build("bench", []map[string]any{Policy(lang, n, version)})
	if err != nil {
		return nil, nil, err
	}
	b, err := bundle.Load(raw, reg, bundle.LoadOptions{})
	return raw, b, err
}

func runInProcess(reg *registry.Registry, lang string, n int, o Options) (InProcess, error) {
	res := InProcess{Language: lang, Engine: reg.Selected(lang), Rules: n}
	_, b, err := loadBundle(reg, lang, n, 1)
	if err != nil {
		return res, err
	}
	svc := service.New()
	svc.Swap(b)
	p, _ := b.Policy("bench", 0)
	body := RequestBody(lang, n)
	var spent time.Duration
	once := func(record bool) error {
		t0 := time.Now()
		req, perr := service.ParseRequest(body)
		t1 := time.Now()
		if perr != nil {
			return perr
		}
		cerr := p.ConvertInput(req.Input)
		t2 := time.Now()
		out, derr := svc.Decide(req)
		t3 := time.Now()
		j, jerr := json.Marshal(out)
		t4 := time.Now()
		switch {
		case cerr != nil:
			return cerr
		case derr != nil:
			return derr
		case jerr != nil:
			return jerr
		case out.Outcome != "DENY" || len(out.Trace.Evaluated) != n:
			return fmt.Errorf("unexpected decision %s", j)
		}
		if record {
			res.Decode = append(res.Decode, t1.Sub(t0))
			res.Convert = append(res.Convert, t2.Sub(t1))
			res.Decide = append(res.Decide, t3.Sub(t2))
			res.Encode = append(res.Encode, t4.Sub(t3))
			spent += t1.Sub(t0) + t4.Sub(t2)
			res.ResponseBytes = len(j)
		}
		return nil
	}
	for end := time.Now().Add(o.Warmup); time.Now().Before(end); {
		if err := once(false); err != nil {
			return res, err
		}
	}
	runtime.GC()
	for end := time.Now().Add(o.Duration); time.Now().Before(end); {
		if err := once(true); err != nil {
			return res, err
		}
	}
	res.PerCore = float64(len(res.Decide)) / spent.Seconds()
	res.Decode.sorted()
	res.Convert.sorted()
	res.Decide.sorted()
	res.Encode.sorted()
	return res, nil
}

// caller sends one request and reports whether the decision was the
// expected one.
type caller func() error

func runEndpoint(iface string, n, callers int, reload bool, o Options) (Endpoint, error) {
	const lang = "cel@1"
	res := Endpoint{Interface: iface, Rules: n, Concurrency: callers}
	cfg, err := config.Load(config.Verdict, config.Source{Env: []string{
		"PM_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest", "PM_VERDICT_SYNC_INTERVAL=1h",
		"PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_GRPC_ENABLED=true",
		"PM_VERDICT_INTERFACES_GRPC_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0",
	}})
	if err != nil {
		return res, err
	}
	src := &verdict.MemorySource{}
	rt, err := verdict.New(cfg, verdict.Options{Source: src, Decisions: verdict.Discard{}, Log: io.Discard})
	if err != nil {
		return res, err
	}
	bundles := make([][]byte, 2)
	for i := range bundles {
		if bundles[i], _, err = bundle.Build("bench", []map[string]any{Policy(lang, n, i+1)}); err != nil {
			return res, err
		}
	}
	src.Set(bundles[0])
	if err := rt.Start(context.Background()); err != nil {
		return res, err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rt.Shutdown(ctx)
	}()
	if _, err := rt.SyncOnce(context.Background()); err != nil {
		return res, err
	}

	body := RequestBody(lang, n)
	var newCaller func() (caller, func(), error)
	switch iface {
	case verdict.InterfaceHTTP:
		tr := &http.Transport{MaxIdleConns: callers, MaxIdleConnsPerHost: callers}
		hc := &http.Client{Transport: tr, Timeout: 10 * time.Second}
		url := "http://" + rt.Addr(iface) + "/v1/decide"
		newCaller = func() (caller, func(), error) {
			return func() error {
				resp, err := hc.Post(url, "application/json", bytes.NewReader(body))
				if err != nil {
					return err
				}
				raw, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if err != nil {
					return err
				}
				var out struct {
					Outcome string `json:"outcome"`
				}
				if resp.StatusCode != http.StatusOK {
					return fmt.Errorf("status %d: %s", resp.StatusCode, raw)
				}
				if err := json.Unmarshal(raw, &out); err != nil || out.Outcome != "DENY" {
					return fmt.Errorf("unexpected decision: %.200s", raw)
				}
				return nil
			}, tr.CloseIdleConnections, nil
		}
	case verdict.InterfaceGRPC:
		var req pb.DecideRequest
		if err := protojson.Unmarshal(body, &req); err != nil {
			return res, err
		}
		newCaller = func() (caller, func(), error) {
			conn, err := grpc.NewClient(rt.Addr(iface), grpc.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				return nil, nil, err
			}
			client := pb.NewDecisionServiceClient(conn)
			return func() error {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				out, err := client.Decide(ctx, &req)
				if err != nil {
					return err
				}
				if out.GetOutcome().GetStringValue() != "DENY" {
					return fmt.Errorf("unexpected decision: %v", out)
				}
				return nil
			}, func() { conn.Close() }, nil
		}
	}

	next := 0 // which of the two bundles the next reload activates
	run := func(d time.Duration, record bool) error {
		var wg sync.WaitGroup
		var stop atomic.Bool
		perCaller := make([]Samples, callers)
		var errs, reloads atomic.Int64
		var firstErr atomic.Value
		setup := make(chan error, callers)
		for c := 0; c < callers; c++ {
			wg.Add(1)
			go func(c int) {
				defer wg.Done()
				call, done, err := newCaller()
				setup <- err
				if err != nil {
					return
				}
				defer done()
				for !stop.Load() {
					t0 := time.Now()
					err := call()
					took := time.Since(t0)
					if err != nil {
						errs.Add(1)
						firstErr.CompareAndSwap(nil, err.Error())
					}
					perCaller[c] = append(perCaller[c], took)
				}
			}(c)
		}
		for c := 0; c < callers; c++ {
			if err := <-setup; err != nil {
				stop.Store(true)
				wg.Wait()
				return err
			}
		}
		start := time.Now()
		deadline := start.Add(d)
		if reload {
			for time.Now().Add(o.Reload).Before(deadline) {
				time.Sleep(o.Reload)
				next++
				src.Set(bundles[next%2])
				if result, err := rt.SyncOnce(context.Background()); err != nil || result != "updated" {
					stop.Store(true)
					wg.Wait()
					return fmt.Errorf("bundle reload: %s %v", result, err)
				}
				reloads.Add(1)
			}
		}
		time.Sleep(time.Until(deadline))
		stop.Store(true)
		wg.Wait()
		elapsed := time.Since(start)
		if record {
			for _, s := range perCaller {
				res.Latency = append(res.Latency, s...)
			}
			res.Latency.sorted()
			res.Requests = len(res.Latency)
			res.Errors = int(errs.Load())
			res.Reloads = int(reloads.Load())
			res.Throughput = float64(res.Requests) / elapsed.Seconds()
			if e, ok := firstErr.Load().(string); ok {
				res.FirstError = e
			}
		}
		return nil
	}
	if err := run(o.Warmup, false); err != nil {
		return res, err
	}
	runtime.GC()
	if err := run(o.Duration, true); err != nil {
		return res, err
	}
	// A case that misses the p99 target is run again under the CPU profiler,
	// so the report can say where the time goes before anyone blames the
	// language (README section 5.10, ADR-017).
	if o.ProfileDir != "" && callers == 1 && res.Latency.Percentile(99) > TargetAddedP99 {
		if err := os.MkdirAll(o.ProfileDir, 0o755); err != nil {
			return res, err
		}
		name := filepath.Join(o.ProfileDir, fmt.Sprintf("%s-%d-rules.pprof", iface, n))
		f, err := os.Create(name)
		if err != nil {
			return res, err
		}
		keep := res
		if err := pprof.StartCPUProfile(f); err != nil {
			f.Close()
			return res, err
		}
		err = run(o.Duration, false)
		pprof.StopCPUProfile()
		f.Close()
		res = keep
		res.Profile = name
		if err != nil {
			return res, err
		}
	}
	return res, nil
}

func dur(d time.Duration) string {
	switch {
	case d < 10*time.Microsecond:
		return fmt.Sprintf("%.1f µs", float64(d.Nanoseconds())/1e3)
	case d < time.Millisecond:
		return fmt.Sprintf("%.0f µs", float64(d.Nanoseconds())/1e3)
	case d < 100*time.Millisecond:
		return fmt.Sprintf("%.2f ms", float64(d.Nanoseconds())/1e6)
	}
	return fmt.Sprintf("%.0f ms", float64(d.Nanoseconds())/1e6)
}

func verdictOf(ok bool) string {
	if ok {
		return "met"
	}
	return "**missed**"
}

func count(n float64) string {
	s := fmt.Sprintf("%.0f", n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// inProcessDecide finds the in-process decision of the reference engine for
// a policy size, to subtract from the endpoint latency.
func (r *Report) inProcessDecide(n int) (InProcess, bool) {
	for _, p := range r.InProcess {
		if p.Language == "cel@1" && p.Rules == n {
			return p, true
		}
	}
	return InProcess{}, false
}

// Misses lists every target the run did not meet.
func (r *Report) Misses() []string {
	var m []string
	for _, p := range r.InProcess {
		if p.Language != "cel@1" {
			continue
		}
		if p.Decide.Percentile(50) > TargetInProcessP50 {
			m = append(m, fmt.Sprintf("in-process p50, %d rules: %s", p.Rules, dur(p.Decide.Percentile(50))))
		}
		if p.Decide.Percentile(99) > TargetInProcessP99 {
			m = append(m, fmt.Sprintf("in-process p99, %d rules: %s", p.Rules, dur(p.Decide.Percentile(99))))
		}
		if p.PerCore < TargetPerCoreLow {
			m = append(m, fmt.Sprintf("decisions per second per core, %d rules: %s", p.Rules, count(p.PerCore)))
		}
	}
	for _, e := range r.Latency {
		base, _ := r.inProcessDecide(e.Rules)
		if a := e.Latency.Percentile(99) - base.Decide.Percentile(99); a > TargetAddedP99 {
			m = append(m, fmt.Sprintf("%s added latency p99, %d rules: %s", e.Interface, e.Rules, dur(a)))
		}
		if a := e.Latency.Percentile(99.9) - base.Decide.Percentile(99.9); a > TargetAddedP999 {
			m = append(m, fmt.Sprintf("%s added latency p99.9, %d rules: %s", e.Interface, e.Rules, dur(a)))
		}
	}
	for _, e := range r.Load {
		if e.Throughput < TargetThroughput {
			m = append(m, fmt.Sprintf("%s throughput, %d rules: %s requests per second", e.Interface, e.Rules, count(e.Throughput)))
		}
		if e.Requests > 0 && float64(e.Errors)/float64(e.Requests) > TargetErrorRate {
			m = append(m, fmt.Sprintf("%s error rate, %d rules: %d of %d", e.Interface, e.Rules, e.Errors, e.Requests))
		}
	}
	return m
}

// Markdown renders the measured tables. hardware is a free-form line that
// names the machine.
func (r *Report) Markdown(hardware string) string {
	var b strings.Builder
	o := r.Options
	fmt.Fprintf(&b, "Run on %s. %s. %s, %s/%s, GOMAXPROCS %d.\n\n", r.Started.Format("2006-01-02"), hardware, runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0))
	fmt.Fprintf(&b, "Settings: %s measured per case after %s of warm-up; load runs use %d callers on kept-alive connections and reload the bundle every %s; the decision log is on with a sink that discards.\n\n", o.Duration, o.Warmup, o.Concurrency, o.Reload)

	b.WriteString("### In-process evaluation, one core\n\n")
	b.WriteString("Every rule of the policy is evaluated and traced (only the last one matches). \"Decide\" is the whole decision and includes \"Input conversion\".\n\n")
	b.WriteString("| Engine | Rules | Decide p50 | Decide p99 | Decide p99.9 | Input conversion p50 | Request decode p50 | Response encode p50 | Response size | Decisions/s per core | p50 under 0.2 ms | p99 under 1 ms |\n|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, p := range r.InProcess {
		fmt.Fprintf(&b, "| %s (%s) | %s | %s | %s | %s | %s | %s | %s | %s B | %s | %s | %s |\n", p.Engine, p.Language, count(float64(p.Rules)),
			dur(p.Decide.Percentile(50)), dur(p.Decide.Percentile(99)), dur(p.Decide.Percentile(99.9)),
			dur(p.Convert.Percentile(50)), dur(p.Decode.Percentile(50)), dur(p.Encode.Percentile(50)), count(float64(p.ResponseBytes)), count(p.PerCore),
			verdictOf(p.Decide.Percentile(50) <= TargetInProcessP50), verdictOf(p.Decide.Percentile(99) <= TargetInProcessP99))
	}

	b.WriteString("\n### Interface latency, one caller\n\n")
	b.WriteString("Added latency is the interface percentile minus the in-process decide percentile for the same policy: what transport, framing and serialization cost on top of the decision.\n\n")
	b.WriteString("| Interface | Rules | p50 | p99 | p99.9 | Added p99 | Added p99.9 | Added p99 under 5 ms | Added p99.9 under 10 ms |\n|---|---|---|---|---|---|---|---|---|\n")
	for _, e := range r.Latency {
		base, _ := r.inProcessDecide(e.Rules)
		a99, a999 := e.Latency.Percentile(99)-base.Decide.Percentile(99), e.Latency.Percentile(99.9)-base.Decide.Percentile(99.9)
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", e.Interface, count(float64(e.Rules)),
			dur(e.Latency.Percentile(50)), dur(e.Latency.Percentile(99)), dur(e.Latency.Percentile(99.9)), dur(a99), dur(a999),
			verdictOf(a99 <= TargetAddedP99), verdictOf(a999 <= TargetAddedP999))
	}

	fmt.Fprintf(&b, "\n### Interface under load, %d callers, with bundle reloads\n\n", o.Concurrency)
	b.WriteString("The load generator runs in the same process and shares the cores with Verdict, so these figures understate a dedicated instance.\n\n")
	b.WriteString("| Interface | Rules | Requests/s | p50 | p99 | p99.9 | Requests | Errors | Bundle reloads | 10,000 requests/s | Error rate under 0.01 % |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, e := range r.Load {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %d | %d | %s | %s |\n", e.Interface, count(float64(e.Rules)), count(e.Throughput),
			dur(e.Latency.Percentile(50)), dur(e.Latency.Percentile(99)), dur(e.Latency.Percentile(99.9)), count(float64(e.Requests)), e.Errors, e.Reloads,
			verdictOf(e.Throughput >= TargetThroughput), verdictOf(e.Requests > 0 && float64(e.Errors)/float64(e.Requests) <= TargetErrorRate))
	}
	for _, e := range append(append([]Endpoint{}, r.Latency...), r.Load...) {
		if e.FirstError != "" {
			fmt.Fprintf(&b, "\nFirst error on %s with %d rules and %d callers: `%s`\n", e.Interface, e.Rules, e.Concurrency, e.FirstError)
		}
	}
	return b.String()
}
