package verdict

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// metrics is a small registry in the Prometheus text exposition format.
// It covers what NFR-9 and FR-8.9 ask for without a client library on the
// decision path.
type metrics struct {
	mu       sync.Mutex
	counters map[string]map[string]float64 // name -> label set -> value
	gauges   map[string]map[string]float64
	hists    map[string]map[string]*histogram
	help     map[string]string
}

var latencyBuckets = []float64{0.00005, 0.0001, 0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1}

type histogram struct {
	counts []uint64 // one per bucket, non-cumulative; the last is +Inf
	sum    float64
	total  uint64
}

func newMetrics() *metrics {
	return &metrics{
		counters: map[string]map[string]float64{},
		gauges:   map[string]map[string]float64{},
		hists:    map[string]map[string]*histogram{},
		help: map[string]string{
			"verdict_decisions_total":                       "Decisions returned, by interface, policy and status.",
			"verdict_decision_duration_seconds":             "Time to answer a decide request, by interface.",
			"verdict_request_errors_total":                  "Requests that could not be answered, by interface and error code.",
			"verdict_batches_total":                         "Batch calls answered, by interface. Their entries are counted as decisions or request errors.",
			"verdict_bundle_sync_total":                     "Bundle polls, by result: updated, unchanged, none, failed or rejected.",
			"verdict_bundle_info":                           "The active bundle; the value is always 1.",
			"verdict_shadow_decisions_total":                "Evaluations of shadow versions, by policy and by whether they agree with the answer the caller received (same, differs) or the policy has no answering version (no-verdict).",
			"verdict_bundle_policies":                       "Policy versions in the active bundle.",
			"verdict_bundle_sequence":                       "Sequence of the active bundle within its environment; 0 when the bundle has none.",
			"verdict_bundle_last_success_timestamp_seconds": "Time of the last poll that reached the bundle endpoint and left a valid bundle active.",
			"verdict_bundle_activated_timestamp_seconds":    "Time the active bundle was activated.",
			"verdict_bundle_push_connected":                 "1 while the bundle notification stream is open (sync.push.enabled).",
			"verdict_bundle_push_events_total":              "Bundle notifications received.",
			"verdict_ready":                                 "1 when a bundle is loaded and decisions are served.",
			"verdict_decision_log_dropped_total":            "Decision records dropped because the log buffer was full.",
			"verdict_decision_shipped_total":                "Decision records the decision store accepted (decisionLog.ship).",
			"verdict_decision_ship_dropped_total":           "Decision records not shipped, by reason: buffer-full, too-large, refused by the store, or unsent at shutdown.",
			"verdict_decision_ship_failures_total":          "Attempts to send a batch of decision records that failed.",
		},
	}
}

func labels(kv ...string) string {
	var b strings.Builder
	for i := 0; i+1 < len(kv); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s=%q", kv[i], kv[i+1])
	}
	return b.String()
}

func (m *metrics) inc(name, lbl string) { m.add(name, lbl, 1) }

func (m *metrics) add(name, lbl string, v float64) {
	m.mu.Lock()
	if m.counters[name] == nil {
		m.counters[name] = map[string]float64{}
	}
	m.counters[name][lbl] += v
	m.mu.Unlock()
}

func (m *metrics) set(name, lbl string, v float64) {
	m.mu.Lock()
	if m.gauges[name] == nil {
		m.gauges[name] = map[string]float64{}
	}
	m.gauges[name][lbl] = v
	m.mu.Unlock()
}

// setOnly sets a gauge and removes its other label sets (used for the
// info-style bundle metric).
func (m *metrics) setOnly(name, lbl string, v float64) {
	m.mu.Lock()
	m.gauges[name] = map[string]float64{lbl: v}
	m.mu.Unlock()
}

func (m *metrics) observe(name, lbl string, seconds float64) {
	m.mu.Lock()
	if m.hists[name] == nil {
		m.hists[name] = map[string]*histogram{}
	}
	h := m.hists[name][lbl]
	if h == nil {
		h = &histogram{counts: make([]uint64, len(latencyBuckets)+1)}
		m.hists[name][lbl] = h
	}
	i := sort.SearchFloat64s(latencyBuckets, seconds)
	h.counts[i]++
	h.sum += seconds
	h.total++
	m.mu.Unlock()
}

func (m *metrics) counter(name, lbl string) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.counters[name][lbl]
}

func (m *metrics) write(w io.Writer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	line := func(name, lbl string, v float64) {
		if lbl != "" {
			lbl = "{" + lbl + "}"
		}
		fmt.Fprintf(w, "%s%s %v\n", name, lbl, v)
	}
	series := func(kind string, all map[string]map[string]float64) {
		names := make([]string, 0, len(all))
		for n := range all {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", n, m.help[n], n, kind)
			keys := make([]string, 0, len(all[n]))
			for k := range all[n] {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				line(n, k, all[n][k])
			}
		}
	}
	series("counter", m.counters)
	series("gauge", m.gauges)
	names := make([]string, 0, len(m.hists))
	for n := range m.hists {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s histogram\n", n, m.help[n], n)
		keys := make([]string, 0, len(m.hists[n]))
		for k := range m.hists[n] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			h := m.hists[n][k]
			sep := ""
			if k != "" {
				sep = ","
			}
			var cum uint64
			for i, le := range latencyBuckets {
				cum += h.counts[i]
				fmt.Fprintf(w, "%s_bucket{%s%sle=\"%v\"} %d\n", n, k, sep, le, cum)
			}
			fmt.Fprintf(w, "%s_bucket{%s%sle=\"+Inf\"} %d\n", n, k, sep, h.total)
			line(n+"_sum", k, h.sum)
			fmt.Fprintf(w, "%s_count{%s} %d\n", n, k, h.total)
		}
	}
}
