# Policy Manager SDK for Java

A client of Verdict's HTTP decision interface. No dependencies: Java 11 or later, `java.net.http` and a small JSON reader of its own.

The artifact is not published to a repository. Build it from a checkout:

```bash
cd sdk/java && mvn -B package     # target/policy-manager-0.1.0.jar
```

```java
import io.github.bassemzohdy.policymanager.Client;
import io.github.bassemzohdy.policymanager.Decision;
import io.github.bassemzohdy.policymanager.PolicyManagerException;

Client pm = Client.builder("https://verdict.internal:8181")
        .apiKey(System.getenv("VERDICT_API_KEY"))
        .build();

try {
    Decision d = pm.decide("refund-approval", Map.of("amount", 40));
    if (d.is("APPROVE") && !d.advisory()) {
        // refund, and carry out d.obligations()
    }
} catch (PolicyManagerException e) {
    // No decision. Do not refund.
}
```

Create one `Client` and share it: it is safe for use by several threads and keeps its connections.

## Errors are never decisions

`decide` returns a `Decision` or throws `PolicyManagerException`, which is a checked exception on purpose: the compiler makes the caller say what happens when there is no decision. A failed connection, a timeout, a refused key, an unknown policy and an answer that is not a decision all throw. The exception has `code()` (a code of the runtime's error model, or `TRANSPORT` or `BAD_RESPONSE`), `detail()`, and `status()` (the HTTP status, 0 when there was no answer).

A decision is not always a yes. `d.status()` is `FIRED`, `NOT_APPLICABLE`, `INDETERMINATE` or `ESCALATE`; `d.outcome()` is `null` unless it is `FIRED`. `d.is(v)` is true only for a fired decision with that outcome; numbers are compared by value (`250`, `250L` and `250.0` are the same), and `true` is not `1`.

## Values

Inputs are maps with string keys whose values are strings, numbers, booleans, `null`, lists, arrays and maps of the same. Anything else (a `Date`, your own class) is refused before a request is sent: convert it yourself, so that what the policy sees is what you meant.

What comes back (`outcome()`, `obligations()`, `trace()`) uses `String`, `Boolean`, `Long` for an integer that fits (otherwise `BigInteger`), `BigDecimal` for other numbers, `List` and `Map`.

## Batches

```java
List<BatchResult> results = pm.decideBatch(List.of(
        DecideRequest.of("refund-approval", Map.of("amount", 40)),
        DecideRequest.of("refund-approval", Map.of("amount", 4000)).version(3)));
for (BatchResult r : results) {
    if (r.error() != null) {
        continue; // no decision for this one
    }
    Decision d = r.decision();
}
```

The call throws when the whole request failed. Otherwise each entry holds a decision or an error, in the order of the requests; `decision()` of a failed entry throws its error. The runtime must have its batch endpoint enabled.

## Options

| Builder method | Default | |
|---|---|---|
| `apiKey(key)` | none | Sent as a bearer token. |
| `timeout(duration)` | 2 seconds | For one call, from connecting to the last byte of the answer. |
| `httpClient(client)` | a client of the SDK | For your own TLS configuration, proxy or executor. One that follows redirects is refused. |

The default client uses HTTP/1.1, follows no redirects, and uses **no proxy, also when the JVM has proxy properties**: the key and the input go to the address given. To go through a proxy, pass your own `HttpClient`. Nothing is retried, and at most 16 MiB of an answer is read.

## Tests

The tests are programs without a test framework, so a JDK is all they need:

```bash
bash ../check.sh                  # all SDKs; for this one: build.sh, then ClientTest
go test -count=1 -v ./sdk/        # the conformance harness, from the repository
```
