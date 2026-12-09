# ADR-015: Pluggable engines and ports

- Status: Accepted
- Date: 2026-12-09
- Decision ID: D11
- Related: ADR-004, ADR-007, ADR-008, ADR-009, ADR-011, FR-6.9 to FR-6.15, NFR-14
- Settled by: TASK-001.9

## Context

Several things need to be tried and compared: CEL against alternatives, different implementations of the same language, in-process engines against external ones. Components also need to be tested without their real dependencies. This needs a well-defined boundary, one shared gate that any implementation has to pass, no meaningful cost on the decision path, and no way for a deployment choice to change what a decision means (ADR-007).

## Decision

**1. Two plug points, one registry.**
- **Condition engine.** In-process, pure and compiled once.
  - `compile(source, input types)` returns a compiled condition or a list of compile errors with locations. It runs when a policy is validated or a bundle is loaded, never on the decision path.
  - `evaluate(input, context)` returns a value or an error. Errors are values, not exceptions, so they map to `INDETERMINATE` (ADR-011). Evaluation is thread-safe, deterministic and free of side effects (ADR-004).
  - It reports its capabilities: language and version, typed inputs, cost limits, the list of input fields a condition depends on, and serialization of the compiled form.
- **Evaluator leaf** (Phase 4). The general case: `evaluate(input, context)` returns the full output contract. It declares whether it is deterministic. External engines (OPA, DMN), classifiers and agents are leaves. Leaves register in the same registry.

**2. Language versus implementation.**
- The **language** is what authors write, for example `cel@1`. Each policy declares its language. That is semantic configuration, so it travels in the bundle (ADR-007). Verdict refuses a bundle that needs a language it does not support, and keeps the bundle it has (ADR-005).
- An **implementation** is the software that runs a language. Several implementations of one language can exist.
- An implementation is registered for a language version only after it passes that language's conformance vectors. Because of this gate, choosing which implementation runs is operational configuration and cannot change a decision.
- Different languages are not interchangeable for the same policy. They coexist, and each policy uses one.

**3. Two layers of conformance vectors, one runner.**
- **Policy vectors** cover combinators, defaults, INDETERMINATE and the output contract. Conditions in them are described neutrally, and a generator renders them in each language's syntax. The same vectors then run against every engine.
- **Language vectors**, one set per language, cover what differs between languages and implementations: numeric limits and overflow, missing and null values, strings and Unicode, timestamps, and error behaviour.
- The runner takes the language and the implementation as parameters.

**4. Differential testing.** A runner executes the same policies and inputs through two implementations, or through two languages using the neutral corpus, and reports any difference in output or trace. It is used for validation and for the spike in ADR-009.

**5. Ports for every external dependency**, each with a test implementation:

| Port | Implementations |
|---|---|
| Condition engine | reference engine, scripted test engine, alternative implementations |
| Evaluator leaf | external engines, classifiers, agents (Phase 4) |
| Input validator | JSON Schema implementation, test double |
| Bundle source | HTTP polling, local file, push (Phase 2) |
| Decision sink | stdout, buffered shipper, in-memory |
| Registry repository | PostgreSQL, in-memory |

The choice of adapter for a port that does not change decisions is operational configuration (ADR-007).

**6. Combinators are not plug-ins.** They define what a decision means. New ones are added to Core with property tests (associativity, `NOT_APPLICABLE` as identity, `INDETERMINATE` behaviour as in ADR-011).

**7. A plain value model at the boundary.** Values cross the engine interface as plain JSON-like data (null, boolean, number, string, list, map). There is no shared value type between engines. Each adapter converts input into its own values, and that cost is measured.

**8. A scripted test engine.** It returns preset true, false or error results for named conditions, so combinators, defaults and INDETERMINATE can be tested without a real language. Phase 1 ships at least two engines through the interface: the reference engine and the scripted engine. Registration is at compile time. Dynamic loading of plug-ins is out of scope for Phase 1.

## Consequences

- The engine interface is a public contract. Changes to it need versioning.
- The interface adds one indirect call per condition. The benchmark reports the boundary cost and the input-conversion cost per engine, separately from evaluation (NFR-14). If the interface turns out to be a dominant cost, it can be coarsened so that a whole rule set is evaluated per call.
- The interface exposes only what every engine can do. Language-specific power stays in the language.
- Core implementations in different languages (ADR-008) can be validated against the same vectors without sharing code, which lowers the cost of revisiting that choice.
- Each additional engine costs an adapter and a set of language vectors, in exchange for a safe, comparable plug-in.

## Alternatives considered

- **Hard-wire one engine and abstract later.** Cheaper now, but the spike and the validation work need comparisons, and retrofitting an interface after conditions are embedded throughout Core is expensive.
- **One intermediate representation that every language compiles into.** Gives a single evaluator with uniform semantics, at a large cost and with a narrower choice of languages. Revisit if many languages appear.
- **Implementation choice as a field in the policy.** Puts an operational detail into semantic configuration. The conformance gate makes it unnecessary.
- **Plug-ins loaded dynamically at runtime** (shared libraries or WASM). More flexible, with a larger attack surface and a harder safety story. Revisit after Phase 1.

## Confirmation (2026-12-09)

- The requirement was already confirmed by the owner: different engine implementations must be pluggable, so they can be tested and validated against each other. The mechanism above is accepted as proposed (TASK-001.9), consistent with README FR-6.9 to FR-6.15 and NFR-14.
- Two plug points (condition engine and evaluator leaf) sharing one registry: confirmed.
- The language is declared in the policy; the implementation is chosen by operational configuration, behind the conformance gate: confirmed.
- Two conformance layers and a differential runner: confirmed.
- Phase 1 ships at least two engines through the interface, the reference engine and the scripted test engine, with compile-time registration only: confirmed. Dynamic loading stays out of scope for Phase 1.
