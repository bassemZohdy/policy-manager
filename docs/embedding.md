# Embedding Policy Manager in a Go program

Package `github.com/bassemZohdy/policy-manager/embedded` is the decision
runtime as a library (FR-4.11, ADR-035). A program loads a bundle and asks
for decisions with function calls. There is no Verdict process, no
listener and no network hop.

Use it when a decision has to cost microseconds, or when the program
cannot depend on another process being up. Use Verdict when callers are
not written in Go, when several programs should share one runtime, or
when you want its operations (sync, health, metrics, decision log) without
writing them.

## The same decisions

The library is the decision service that every interface of Verdict is
built on (ADR-016). The same bundle and the same input give the same
output, trace included. The test suite of the package runs every
transport-neutral conformance vector through its public API.

## Use

```go
pm, err := embedded.New(embedded.Options{
    TrustedKeys: os.Getenv("POLICY_TRUSTED_KEYS"), // the public keys of Studio
    Environment: "prod",
})
if err != nil { return err }
if err := pm.LoadFile("/var/lib/app/bundle.tar.gz"); err != nil { return err }

d, err := pm.Decide(embedded.Request{Policy: "refund-approval", Input: input})
if err != nil {
    // The request could not be answered (*embedded.Error with a code:
    // NO_BUNDLE, POLICY_NOT_FOUND, …). Never treat this as a yes.
    return err
}
switch d.Outcome { … }      // the full output contract: Status, Outcome, Reason, Obligations, Trace
if d.Allowed() { … }        // or the yes/no reading
```

`embedded/example_test.go` has runnable examples.

| Call | |
|---|---|
| `New(Options)` | A manager without a bundle. Every request is `NO_BUNDLE` until a load succeeds. |
| `Load(raw, signature)`, `LoadFile(path)` | Checks a bundle completely and makes it active in one step. `LoadFile` reads the signature from `path + ".sig"`. When it fails, the active bundle stays. |
| `Decide(Request)` | One decision. A decision of any status is a success. |
| `DecideJSON(body)` | The same for a request in the JSON form of `/v1/decide`. |
| `Decision.Allowed()` | Yes or no by the rule of the adapters (ADR-034): the open decision of the outcome type or the value `true`. An advisory policy is always a yes; `Advisory()` says what it said. |
| `Bundle()` | Hash, environment, sequence and size of the active bundle. |
| `Unload()` | Drops the bundle. |

A `Manager` is safe for concurrent use. A decision is made entirely by one
bundle, also while another is being loaded.

## What a bundle has to pass

The same checks as in Verdict, in this order:

1. **Signature** against `TrustedKeys`, before the archive is opened
   (ADR-018). Without `TrustedKeys` signatures are not checked, which is
   for development only.
2. **Integrity and validity**: every file matches the manifest, every
   policy compiles, every language has an engine.
3. **Evaluators**: every evaluator leaf names an evaluator in
   `Options.Evaluators`, with the right type (ADR-030).
4. **Environment**, when `Options.Environment` is set (ADR-020).
5. **Not older** than the active bundle, when signatures are checked
   (ADR-022). `AcceptOlderBundles` turns this off.

## What the program does itself

Verdict does these; the library does not.

- **Getting bundles.** Fetch the bundle (from Studio's bundle endpoint, a
  file a deployment step writes, an object store) and call `Load`. To
  follow changes, do it again when the source changes. Keep the last good
  file so the program can start without the source (`LoadFile`).
- **The decision log.** Set `Options.Decisions`. It is called with a
  record of every evaluation, shadow versions included (`Record.Shadow`),
  with what the policy redacts (`log.redact`) already removed. It runs on
  the goroutine that asked for the decision, so hand the record to a queue
  if writing is slow. Shadow and advisory modes are only useful with it:
  the caller of a shadow policy gets no verdict, and what it would have
  said is in the record.
- **Metrics and health.** `Bundle()` says whether there is a bundle and
  which; count decisions in the hook.
- **Authentication.** Whoever can make the program call `Decide` can ask
  for decisions.
- **Enforcing.** As with every interface, the caller carries out the
  decision and its obligations.

## Evaluators

`Options.Evaluators` is an `evaluator.Registry`. It can hold evaluators
written in Go that run in the process (implement `evaluator.Evaluator`),
or the HTTP, OPA and DMN evaluators of an evaluators file:

```go
reg, err := evaluators.Load("/etc/app/evaluators.yaml", nil)
pm, err := embedded.New(embedded.Options{Evaluators: reg})
```

An in-process evaluator is code that can change a decision. It is subject
to the same timeout and circuit breaker as any other, and its answers are
in the trace.

## Limits

- Go only. Other languages use Verdict over HTTP or gRPC; SDKs are Phase 5.
- The library is this module, so the program takes its dependencies (the
  CEL engine among them).
- The API may still change before a 1.0 of the project.
