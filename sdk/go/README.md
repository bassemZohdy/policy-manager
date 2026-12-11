# Policy Manager SDK for Go

A client of Verdict's HTTP decision interface. Standard library only, Go 1.21 or later.

```bash
go get github.com/bassemZohdy/policy-manager/sdk/go
```

```go
import policymanager "github.com/bassemZohdy/policy-manager/sdk/go"

pm, err := policymanager.New("https://verdict.internal:8181",
	policymanager.WithAPIKey(os.Getenv("VERDICT_API_KEY")))
if err != nil {
	return err
}

d, err := pm.Decide(ctx, policymanager.Request{
	Policy: "refund-approval",
	Input:  map[string]any{"amount": 40},
})
if err != nil {
	// No decision. Do not refund.
	return err
}
if d.Is("APPROVE") && !d.Advisory() {
	// refund, and carry out d.Obligations
}
```

## Errors are never decisions

`Decide` returns a decision or an error, never both. A failed connection, a timeout, a refused key, an unknown policy and an answer that is not a decision are all errors of type `*policymanager.Error`:

```go
var e *policymanager.Error
if errors.As(err, &e) {
	switch e.Code {
	case policymanager.CodeTransport: // no answer
	case "POLICY_NOT_FOUND":          // a code of the runtime's error model
	}
}
```

`e.Status` is the HTTP status, or 0 when there was no answer.

A decision is not always a yes. `d.Status` is `FIRED`, `NOT_APPLICABLE`, `INDETERMINATE` or `ESCALATE`; `d.Outcome` is set only when it is `FIRED`. `d.Is(v)` is true only for a fired decision with that outcome. `d.Advisory()` says that an advisory version answered, so the decision is advice.

## Batches

```go
results, err := pm.DecideBatch(ctx, []policymanager.Request{a, b})
```

`err` is set when the whole call failed. Otherwise each result has either a `Decision` or an `Err`, in the order of the requests. The runtime must have its batch endpoint enabled.

## Options

| Option | Default | |
|---|---|---|
| `WithAPIKey(key)` | none | Sent as a bearer token. |
| `WithTimeout(d)` | 2s | For one call, connection included. A context deadline that is sooner wins. |
| `WithHTTPClient(c)` | a client of the package | For your own TLS configuration or transport. Redirects are not followed either way. |

The client is safe for concurrent use. It does not retry, and it reads at most 16 MiB of an answer.

## Tests

```bash
go test ./...                       # in this directory
go test -count=1 -v ../             # the conformance harness, from the repository
```
