# SDKs

Client libraries for Verdict's HTTP decision interface (FR-6.6, [ADR-037](../docs/adr/037-client-sdks.md)).

| Language | Directory | Needs | Dependencies |
|---|---|---|---|
| Go | [go](go/README.md) | Go 1.21 | none |
| Python | [python](python/README.md) | Python 3.9 | none |
| TypeScript and JavaScript | [typescript](typescript/README.md) | Node.js 18, Deno, Bun or a browser | none |
| Java | [java](java/README.md) | Java 11 | none |

An SDK is a thin client: it sends a request to a Verdict and hands back the decision. It evaluates nothing. To decide inside a Go process without a network call, use the in-process library ([docs/embedding.md](../docs/embedding.md)).

## The one rule

**Only a decision is a decision.** Every SDK returns either a decision that the runtime made or an error, and never both. A failed connection, a timeout, a refused key, an unknown policy, and an answer that does not have the shape of a decision are all errors. No SDK has a default outcome, and none retries by itself.

Where the language can help, it does: the Java error is a checked exception, a Python decision cannot be used as a bare condition, and a failed entry of a batch cannot be read as a decision. JavaScript cannot refuse `if (decision)`, so its README says so in bold.

What the caller does with an error is the caller's choice, and the safe choice is to not do the thing that was asked about. A decision can still be something other than a yes: check the status (`FIRED`, `NOT_APPLICABLE`, `INDETERMINATE`, `ESCALATE`) and compare the outcome with the value you expect.

## The conformance harness

`harness_test.go` in this directory starts a Verdict and runs the policy conformance vectors of [`/spec`](../spec/README.md) through every SDK, once with single requests and once with the batch call. It also checks that a wrong key and an unreachable runtime come back as errors with the right code.

```bash
go test -count=1 -v ./sdk/
```

An SDK whose toolchain is not installed is skipped, and the test output says so. Set `PM_SDK_REQUIRE` to a list of SDK names (`go,python,typescript,java`) or to `all` to make a missing toolchain a failure; CI does.

`bash sdk/check.sh` runs each SDK's own tests, and is part of `.todo/check.sh`. The harness and the tests of the TypeScript SDK need Node.js 22.18 or later, because they run the TypeScript source directly.

### The driver protocol

Each SDK has a driver: a small program that the harness starts, and that uses the SDK the way a caller would.

- The harness sets `PM_SDK_BASE_URL` and `PM_SDK_API_KEY` in the driver's environment.
- The driver writes one line when it is ready: `{"ready":true,"sdk":"<name>"}`.
- The harness writes one JSON document per line to the driver's standard input:
  `{"op":"decide","request":{...}}` or `{"op":"batch","request":{...}}`, where `request` is the request of a vector (`policy`, `input`, and `version` when the vector has one). `apiKey` and `baseUrl` may be present and replace the values of the environment for that one request.
- The driver answers with one line:
  - `{"output":{...}}`: the decision the SDK returned, in the form of the output contract;
  - `{"error":{"code":"..."}}`: the error the SDK returned;
  - `{"notExpressible":true}`: the SDK's types cannot express this request (for example, a version that is not a number). The harness allows a small, fixed number of these, so a driver cannot pass by declining.
- For `batch`, the driver sends the request as a batch of one and answers with that entry's result.
- The driver ends when its standard input closes.

### Adding an SDK

1. Write the client. It must follow the one rule above, must not follow redirects, and must bound the size of an answer.
2. Write a driver for the protocol above.
3. Add the SDK to the `sdks` list in `harness_test.go`, with the command that starts the driver and the program that must be installed for it.
4. Add its own tests to `check.sh`, and its name to `PM_SDK_REQUIRE` in the CI workflow.

## What is not here

- No retries, no caching of decisions, no circuit breaker. A decision may depend on data that changed.
- No gRPC client: Verdict's gRPC interface has a published proto file (`spec/decision.proto`) to generate one from.
- None of the SDKs is published to a package registry. Publishing is the owner's decision.
