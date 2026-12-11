# Benchmarks and spikes

| Path | What it is |
| --- | --- |
| [`BASELINE.md`](BASELINE.md) | The measured Phase 1 baseline against the targets of README section 5.10 |
| `bench.go`, `cmd/pmbench` | The benchmark harness that produced it |
| [`language-spike.md`](language-spike.md), `spike/` | The condition-language comparison behind ADR-009 |
| [`cedar-spike.md`](cedar-spike.md), `cedar-spike/` | The cedar-go maturity and conformance spike behind ADR-017 |

## Running the benchmark

From the repository root:

```bash
go run ./bench/cmd/pmbench -duration 10s -hardware "name the machine here" > tables.md
```

It prints the three result tables as Markdown and exits with status 1 when a
target is missed, listing the misses. A full run with the defaults takes about
five minutes.

| Option | Default | Meaning |
| --- | --- | --- |
| `-rules` | `10,100,1000` | Rules per policy |
| `-duration` | `10s` | Measured time per case |
| `-warmup` | `2s` | Warm-up before each case |
| `-callers` | `32` | Concurrent callers in the load runs |
| `-reload` | `500ms` | How often the bundle is replaced during the load runs |
| `-profiles` | off | Folder for CPU profiles of cases that miss a p99 target |

What it measures, each reported separately (NFR-14, NFR-15):

1. **In-process**, one goroutine: request decoding, input validation and
   conversion, the whole decision, and response encoding, for every
   registered engine. The policy is the worst case for its size: only the
   last rule matches, so every rule is evaluated and traced.
2. **Each interface with one caller** (HTTP, gRPC). Subtracting the in-process
   decision gives the latency the interface adds.
3. **Each interface under load**, while the bundle is replaced twice a second:
   throughput, tail latency, and whether any request failed during a reload.

Percentiles come from every recorded sample, never from averages.

When a target is missed, profile before drawing a conclusion (ADR-017): run
with `-profiles <folder>` and read the result with
`go tool pprof -top <file>`. Record the outcome in `BASELINE.md`.

CI runs the harness for a fraction of a second per case to keep it working.
Those numbers mean nothing; only a run on named hardware goes in
`BASELINE.md`.
