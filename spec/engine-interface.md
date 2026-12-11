# Engine interface

The contract between Core and a condition engine (ADR-015, FR-6.9 to
FR-6.15). It is written against the Go definition in `core/engine`, which
is normative for the Go runtime; another runtime (ADR-017) implements the
same operations with the same meaning. Interface version: 1.

## Terms

- A **language** is what authors write: a name and a major version, such as
  `cel@1`. A policy declares its language, and the declaration travels in
  the bundle.
- An **implementation** is software that runs one language, such as
  `cel-go`. There can be several per language.
- An **engine** is one implementation behind this interface.

Different languages are not interchangeable for a policy. Implementations
of one language are, and the conformance gate below is what makes that true.

## Operations

### `capabilities()`

Reports, without side effects:

| Field | Meaning |
|---|---|
| `interfaceVersion` | The version of this contract the engine was built against. |
| `language` | The language and major version implemented. |
| `implementation`, `implementationVersion` | Name, unique per language, and an informational version. |
| `typedInputs` | Compile uses the input schema to type-check field access. |
| `staticResultCheck` | Informational: the language has static types, so compile can reject a condition whose type is known not to be boolean. Whether a given source is refused is part of the language, fixed by its language vectors (`kind: condition` cases), never a per-implementation choice. |
| `costLimit` | The evaluation budget in the language's units, 0 when evaluation is bounded by construction. |
| `fieldDependencies` | Compiled expressions report the input fields they read. |
| `serializableProgram` | The compiled form can be serialized. |

Capabilities describe an engine; they never change a result. The cost limit
is a property of the language version, the same in every implementation,
because exceeding it is an error and an error changes a decision.

### `compile(source, kind, inputSchema)`

Compiles one expression. `kind` is `condition` (a rule's `when`) or `value`
(a rule's `outcomeExpr`). `inputSchema` is the policy's input schema as
plain data; an engine without typed inputs may ignore it.

- Returns a compiled expression, or a non-empty list of compile errors,
  each with a message and, when known, a 1-based line and column.
- Runs when a policy is validated and when a bundle is loaded. It is never
  called on the decision path.
- Is deterministic: the same arguments give the same result.

### `prepare(input)`

Converts one decision input into the engine's own representation. Called
once per decision; the result is passed to every expression of the policy
and is opaque to Core. It must not keep or modify the input. Its cost is
reported separately from evaluation (NFR-14).

`prepare` receives values that already passed input validation and typing,
so it has nothing of its own to refuse. It may still return an error as a
value, for an input its representation cannot carry; Core then reports
`INDETERMINATE` with cause `INVALID_INPUT` and the standard reason of that
cause, exactly as for an input that fails `inputSchema`.

### `evaluate(compiled, prepared)`

Evaluates one compiled expression. ADR-015 sketches this call as
`evaluate(input, context)`. Version 1 of the interface has no separate
context argument: a Phase 1 expression reads the input and nothing else,
so there is nothing to pass. Request context (caller identity, time
source) would arrive as a new interface version, not as a hidden global.

- Returns a plain value or an error. **Errors are values**: nothing is
  thrown, and an engine fault must not escape as a crash. Core maps an
  error to `INDETERMINATE` (ADR-011).
- **Thread-safe**: one compiled expression is evaluated concurrently from
  many threads, with no locking by the caller.
- **Free of side effects and deterministic**: no I/O, no clock, no
  randomness, no state kept between calls. The same compiled expression and
  input always give the same result, including which error category
  (value or error) is returned. Error *text* is informational.
- A condition returns a boolean. Core, not the engine, treats any other
  result as an error, so the rule is the same for every engine.

### `fields(compiled)`

The input paths an expression reads, for example `input.user.role`, when
the engine reports `fieldDependencies`.

### `describe(compiled)` (optional)

An engine may report the structure of a condition so that Core can analyse
policies (the analysis warnings of `policy.md`). The answer is either
"not simple" or a list of comparisons that are all required: an input path,
an operator among `==`, `!=`, `<`, `<=`, `>`, `>=`, `in`, and constant
values; or the fact that the condition is the constant `false`. An engine
must answer "not simple" whenever the condition is anything else. An engine
without this operation gets no analysis, which is never an error. The
conformance gate does not cover it; Core checks every finding by evaluating.

## Value model

Values cross the interface as plain data only: null, boolean, 64-bit
integer, double, string, list, map with string keys. There is no shared
value type between engines. How JSON numbers become integers or doubles is
fixed by `policy.md` ("Input value model") and applied by Core before
`prepare`, so every engine sees the same input. A result with no plain form
is an error.

## Registry

One registry holds condition engines and, from Phase 4, evaluator leaves
(ADR-015 decision 1).

Evaluator leaves have their own contract, `core/evaluator` (ADR-030): an
evaluator reports its name, type and whether it is deterministic, and
answers a request with a result or an error. It is not a condition
engine and passes no conformance gate of its own: what Core does with
its answers, errors and silence is covered by the policy vectors in
`conformance/policy/evaluators.yaml`, which use scripted evaluators.

- Registration is at compile time: engines are linked into the binary.
  Loading plug-ins at runtime is out of scope.
- An engine is registered for its language only after it passes the
  conformance gate. Registration of an engine that fails is refused, with
  the failing vectors named. A deliberately broken implementation therefore
  cannot be registered.
- Several implementations of one language can be registered. Which one
  runs is operational configuration (for example
  `verdict.engines.cel.implementation`). Because all of them passed the
  same gate, the choice cannot change a decision (FR-6.12).
- A policy whose language has no registered engine fails validation, and a
  bundle containing one is refused as a whole while the bundle in use stays
  active (FR-6.11).

## Conformance gate

To be registered for a language an engine must pass, through this
interface and the real Core:

1. every **policy vector** in `conformance/policy/`, rendered in its
   language as `conformance/languages.yaml` says;
2. every **language vector** in `conformance/language/<language>/`.

A language used for production policies must have language vectors. The
scripted test language has none by design: its whole behaviour is the
lookup that the policy vectors already exercise.

The gate is the only way in. There is no flag that skips it.

## Differential runner

`core/conformance` can run the same policies and inputs through two
engines and report every difference in output or trace (FR-6.14). Two
implementations of one language are compared on that language's vectors
and on any extra corpus; two languages are compared on the neutral policy
vectors. It is a diagnostic tool: the gate decides registration, the
differential runner explains a failure and guards against gaps in the
vectors.

## The scripted test engine

`scripted@1` is a language with two expression forms, `conditions.<name>`
and `values.<name>`, which return the value preset under that name in the
input, and fail when the name is absent (FR-6.15). It exists so that
combinators, defaults and INDETERMINATE can be tested without a real
language. It is registered like any engine and passes the same policy
vectors.

## Versioning

This interface is a public contract. A change that an existing engine
would not satisfy increases the interface version, and the registry refuses
an engine built against another version.
