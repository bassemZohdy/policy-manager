# Phase 1 benchmark baseline

The first measured baseline of Policy Manager against the performance targets
of [README section 5.10](../README.md#510-performance-targets). It was produced
by the harness in this folder; [README.md](README.md) explains how to run it and
what each figure means.

## Result

- **Policies of 10 and 100 rules meet every target**, in process and through
  both interfaces.
- **A 1,000-rule policy evaluated to its last rule misses** the in-process
  latency targets (p50 2.51 ms against 0.2 ms) and the throughput targets.
- **Both interfaces meet the added-latency target at every size.** HTTP and
  gRPC are close to each other; neither is the bottleneck.
- **No request failed** in more than 900,000 requests sent while the bundle
  was replaced twice a second (105 reloads).
- **The miss is in expression evaluation, not in the Go runtime.** The profile
  below does not meet the condition of ADR-017 for considering a second
  runtime.

The machine is a shared cloud VM with 4 virtual cores, and the load generator
ran on the same cores as Verdict. Treat the figures as a floor to compare later
runs against on the same machine, not as capacity numbers.

## Measurements

Run on 2026-12-11. Cloud VM, 4 vCPU Intel Xeon 2.10 GHz, 15 GB RAM, Linux 6.18. go1.26.0, linux/amd64, GOMAXPROCS 4.

Settings: 10s measured per case after 2s of warm-up; load runs use 32 callers on kept-alive connections and reload the bundle every 500ms; the decision log is on with a sink that discards.

### In-process evaluation, one core

Every rule of the policy is evaluated and traced (only the last one matches). "Decide" is the whole decision and includes "Input conversion".

| Engine | Rules | Decide p50 | Decide p99 | Decide p99.9 | Input conversion p50 | Request decode p50 | Response encode p50 | Response size | Decisions/s per core | p50 under 0.2 ms | p99 under 1 ms |
|---|---|---|---|---|---|---|---|---|---|---|---|
| cel-go (cel@1) | 10 | 12 µs | 61 µs | 268 µs | 1.4 µs | 2.7 µs | 1.9 µs | 753 B | 47,338 | met | met |
| cel-go (cel@1) | 100 | 103 µs | 488 µs | 948 µs | 1.7 µs | 3.5 µs | 11 µs | 4,983 B | 7,215 | met | met |
| cel-go (cel@1) | 1,000 | 2.51 ms | 4.26 ms | 7.05 ms | 4.1 µs | 13 µs | 110 µs | 47,283 B | 368 | **missed** | **missed** |
| scripted (scripted@1) | 10 | 2.0 µs | 9.7 µs | 40 µs | 0.9 µs | 2.4 µs | 1.8 µs | 753 B | 131,843 | met | met |
| scripted (scripted@1) | 100 | 9.5 µs | 33 µs | 142 µs | 1.0 µs | 2.8 µs | 11 µs | 4,983 B | 37,250 | met | met |
| scripted (scripted@1) | 1,000 | 67 µs | 180 µs | 469 µs | 1.3 µs | 4.3 µs | 98 µs | 47,283 B | 5,313 | met | met |

### Interface latency, one caller

Added latency is the interface percentile minus the in-process decide percentile for the same policy: what transport, framing and serialization cost on top of the decision.

| Interface | Rules | p50 | p99 | p99.9 | Added p99 | Added p99.9 | Added p99 under 5 ms | Added p99.9 under 10 ms |
|---|---|---|---|---|---|---|---|---|
| http | 10 | 218 µs | 631 µs | 1.64 ms | 570 µs | 1.38 ms | met | met |
| grpc | 10 | 188 µs | 518 µs | 2.76 ms | 457 µs | 2.49 ms | met | met |
| http | 100 | 662 µs | 1.27 ms | 2.95 ms | 780 µs | 2.00 ms | met | met |
| grpc | 100 | 639 µs | 1.18 ms | 2.34 ms | 692 µs | 1.39 ms | met | met |
| http | 1,000 | 3.38 ms | 5.36 ms | 8.19 ms | 1.10 ms | 1.14 ms | met | met |
| grpc | 1,000 | 3.68 ms | 7.06 ms | 10.23 ms | 2.80 ms | 3.18 ms | met | met |

### Interface under load, 32 callers, with bundle reloads

The load generator runs in the same process and shares the cores with Verdict, so these figures understate a dedicated instance.

| Interface | Rules | Requests/s | p50 | p99 | p99.9 | Requests | Errors | Bundle reloads | 10,000 requests/s | Error rate under 0.01 % |
|---|---|---|---|---|---|---|---|---|---|---|
| http | 10 | 35,584 | 782 µs | 2.95 ms | 5.08 ms | 355,863 | 0 | 19 | met | met |
| grpc | 10 | 26,399 | 940 µs | 6.72 ms | 14.55 ms | 264,035 | 0 | 19 | met | met |
| http | 100 | 13,540 | 2.07 ms | 7.69 ms | 13.55 ms | 135,417 | 0 | 19 | met | met |
| grpc | 100 | 12,644 | 2.20 ms | 7.91 ms | 12.33 ms | 126,470 | 0 | 19 | met | met |
| http | 1,000 | 1,067 | 26.01 ms | 89.19 ms | 161 ms | 10,692 | 0 | 14 | **missed** | met |
| grpc | 1,000 | 1,015 | 27.23 ms | 87.04 ms | 103 ms | 10,166 | 0 | 15 | **missed** | met |

## Against the targets

| Target (README 5.10) | 10 rules | 100 rules | 1,000 rules |
|---|---|---|---|
| In-process p50 under 0.2 ms | met (12 µs) | met (103 µs) | **missed** (2.51 ms) |
| In-process p99 under 1 ms | met (61 µs) | met (488 µs) | **missed** (4.26 ms) |
| 5,000 to 20,000 decisions per second per core | met (47,338) | met (7,215) | **missed** (368) |
| Interface adds p99 under 5 ms | met (HTTP 0.57 ms, gRPC 0.46 ms) | met (0.78 ms, 0.69 ms) | met (1.10 ms, 2.80 ms) |
| Interface adds p99.9 under 10 ms | met (1.38 ms, 2.49 ms) | met (2.00 ms, 1.39 ms) | met (1.14 ms, 3.18 ms) |
| 10,000 requests per second per instance | met (HTTP 35,584, gRPC 26,399) | met (13,540, 12,644) | **missed** (1,067, 1,015) |
| Error rate under 0.01 % | met (0) | met (0) | met (0) |
| A new bundle activates without failing requests | met | met | met |

## Where the cost is

Reported separately, as NFR-14 and NFR-15 ask:

- **Input conversion** (schema validation and conversion for the engine) is
  1.4 to 4.1 µs. It is 12 % of a 10-rule decision and under 1 % of a
  1,000-rule one. The engine boundary is not the dominant cost.
- **Request decoding** is 2.7 to 13 µs and **response encoding** 1.9 to 110 µs.
  Encoding grows with the trace: a 1,000-rule decision returns 47 kB because
  the trace lists every evaluated rule.
- **The interfaces** add about 0.2 ms at the median with one caller, at any
  policy size. gRPC is within 15 % of HTTP at the median; under load HTTP
  served more requests on this machine (35,584 against 26,399 per second at
  10 rules), and the two converge as the policy grows.
- **The core without an expression language** is fast at every size: the
  scripted engine, whose conditions are preset results, decides a 1,000-rule
  policy in 67 µs. The combinators, the trace and the output contract are not
  the bottleneck.
- **Expression evaluation is the cost that grows.** With cel-go a rule costs
  about 1 µs at 10 and 100 rules and 2.5 µs at 1,000 rules.

## Profile of the miss

The harness re-ran the 1,000-rule interface cases under the CPU profiler
(10 s each, one caller). Share of CPU time of the whole process, which
includes the caller:

| Where | HTTP run | gRPC run |
|---|---|---|
| Evaluating conditions in cel-go | 68 % | 65 % |
| of which cel-go's per-node cost accounting (`costTrackerFactory.Observe`) | 20 % | 18 % |
| Memory allocation | 12 % | 14 % |
| HTTP or gRPC serving, including serialization | 8 % | 5 % (plus 4 % protobuf decoding) |
| Garbage collector background work | 4 % | 3 % |

Reading:

1. The time goes to the expression engine walking 1,000 conditions one after
   another. That is work a different implementation language would also have
   to do; garbage collection is 4 % and serialization under 10 %.
2. A fifth of all CPU time is cel-go's cost accounting. The engine enables it
   so that a runaway expression is stopped (`COST_LIMIT` in the conformance
   vectors), and it makes cel-go observe every node of every expression. The
   conformance gate refuses the engine with the accounting turned off, as it
   should.
3. The per-rule cost more than doubles between 100 and 1,000 rules. The cause
   has not been isolated; candidates are cache misses across 1,000 separate
   compiled programs and allocation per evaluation.

## What this means

- **ADR-017, decision 4:** the trigger for considering a second runtime is a
  missed p99 target *where the profile points at the runtime itself*. The
  target is missed for 1,000-rule policies, but the profile points at
  expression evaluation and its cost accounting. The condition is not met.
- **The 1,000-rule target is not reachable by evaluating every rule.** Meeting
  0.2 ms needs 200 ns per rule including its trace entry. Even the scripted
  engine, which evaluates nothing, takes 67 µs. Large policies need the rule
  indexing planned for Phase 5 (FEAT-008), so that most rules are never
  evaluated, or a target stated per rule evaluated. This is a question for the
  owner and is recorded in README section 5.10.
- **Candidates to try before Phase 5,** in order of expected gain: skip
  runtime cost accounting for expressions whose worst-case cost is known at
  compile time to be under the limit; find the cause of the per-rule growth at
  1,000 rules; offer a shorter trace for large policies.

## How this run was made

```bash
go build -o pmbench ./bench/cmd/pmbench
```

```bash
./pmbench -duration 10s -warmup 2s -profiles profiles -hardware "Cloud VM, 4 vCPU Intel Xeon 2.10 GHz, 15 GB RAM, Linux 6.18" > tables.md
```

The profiles are not committed; the command above reproduces them.

Limits of this run: one machine, shared virtual cores, load generator and
Verdict in one process, 10 s per case, policies whose conditions are all of
one shape, the decision log writing to a sink that discards, no TLS and no
authentication. A run on dedicated reference hardware with a separate load
generator is still to be done before the figures are used for sizing.
