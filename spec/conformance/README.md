# Conformance vectors

The shared acceptance test of the platform (ADR-015 decision 3). Any
evaluation core, any condition engine and any decision interface has to
produce exactly what these files say. They are data: nothing in them
assumes a programming language or a transport.

There are two layers, and one runner (`core/conformance`) that takes the
language and the implementation as parameters.

| Layer | Directory | Covers | Runs against |
|---|---|---|---|
| Policy vectors | `policy/` | Rules, combinators, defaults, INDETERMINATE, input validation, the output contract, request errors | every engine, and every decision interface end to end |
| Language vectors | `language/<language>/` | What differs between languages and implementations: numbers and overflow, missing and null, strings and Unicode, timestamps, errors, typing | every implementation of that language |

`vector.schema.json` and `language-vector.schema.json` define the two file
formats, and CI validates every file against them.

## Policy vectors

One file is a suite:

```yaml
suite: first-match              # equals the file name
description: ...
policies: [ ... ]               # the bundle for this suite, in neutral form
cases:
  - name: row 1: the first rule that fires wins
    covers: [adr-011/first-match/1]
    policy: fm                  # request: policy id
    version: 1                  # request: optional version
    conditions: { r1: true, r2: error }
    values: { fee: 12.5 }
    input: { amount: 10 }       # further input fields
    expect:
      output: { ... }           # or: error: POLICY_NOT_FOUND
```

**Neutral policies.** A policy in a vector is an ordinary policy document
with `language: neutral@1`, in which every `when` and `outcomeExpr` is not
source text but a *name*. The case presets what each name evaluates to, so
the vectors say nothing about any language's syntax:

- `conditions.<name>`: `true`, `false`, the word `error`, or any other
  value (which is not a boolean, and therefore also an error for a
  condition);
- `values.<name>`: the value an outcome expression returns. A name that is
  not listed is an error.

**Rendering.** To run the vectors in a language, replace `language` and
replace each name by source text as `languages.yaml` says. The rendered
expression reads the preset from the input: a condition named `r1` reads
`input.conditions.r1`, a value named `fee` reads `input.values.fee`. Reading
a name that is absent must be an evaluation error in the language. Adding a
language means adding one entry to `languages.yaml`.

**Request.** The request of a case is

```json
{ "policy": "<policy>", "version": <version, if given>,
  "input": { ...input, "conditions": { presets that are not error }, "values": { ...values } } }
```

A preset of `error` is sent by leaving the name out. A case with a
`request` field sends that value exactly as written instead; this is how
malformed requests are tested. A suite with `noBundle: true` runs against a
service that has no bundle loaded. A suite with `serviceOnly: true` is about
what the decision service does with the versions in a bundle (which one
answers, and that a shadow version gives no verdict); a target that
evaluates one document directly, such as Studio's test run, may leave it
out.

**Expectation.** `expect.output` is the complete output contract
(`../output.schema.json`) with three omissions that a runner must remove
from the actual output before comparing: `trace.bundle`,
`trace.indeterminate.message` and `trace.evaluated[].error` (also in the
nodes below a reference to another policy). Everything else
must be equal; numbers compare by value. `expect.error` is an error code of
`../error-model.yaml` with scope `decision`. How a code is carried (an HTTP
status and body, a gRPC status) is the transport's mapping in that file.

**Typed transports.** A transport with a typed envelope cannot send some
malformed requests at all: protobuf has no way to carry a policy id that is
a number. A runner may count such a case as not expressible, but only when
the case expects `MALFORMED_REQUEST`; every request that must be answered
has to be expressible on every interface.

**Coverage.** `covers` tags tie cases to requirements, and CI fails when a
tag has no case: every row of the ADR-011 tables
(`adr-011/deny-overrides/1` to `4`, `adr-011/first-match/1` to `3`,
`adr-011/root/default`, `adr-011/root/on-indeterminate`, and `adr-011/skip`
for `onChildIndeterminate: skip`), the default
postures (`default/allow`, `default/deny`, `default/none`) and the boundary
cases (`boundary/missing-field`, `boundary/wrong-type`,
`boundary/expression-error`); `escalate` (`fr-4.8/...`), references
between policies (`fr-1.10/...`) and a named shared outcome type
(`fr-1.9/named`).

**References.** A policy of a suite may refer to another policy of the same
suite. The other policy gets the same input, so the names of its conditions
are preset by the same case; suites use different names in each policy.

## Language vectors

One file is a suite for one language:

```yaml
language: cel@1
suite: numbers                  # equals the file name
category: numbers
description: ...
inputSchema: { ... }            # optional default for the cases
cases:
  - name: integer division by zero is an error
    expr: input.a / input.zero
    input: { a: 1, zero: 0 }
    expect: { error: true }     # or { value: ... } or { compileError: true }
```

A case with `kind: condition` is compiled as the `when` of a rule, so that
what an implementation refuses as a condition is pinned down too: every
implementation of a language must accept and refuse the same policies. All
other cases are compiled as a value expression. The expression is evaluated against the
input, after the input has been typed by `inputSchema` as `../policy.md`
describes ("Input value model"). `value` is the plain result, `error` an
evaluation error, `compileError` a refusal to compile.

## Running

```
go test ./spec/               # the files are well-formed and cover what they must
go test ./core/conformance/   # the reference and scripted engines pass them
```

Verdict runs the policy vectors through each enabled interface as part of
its tests (FR-8.8).
