# Policy model and evaluation semantics

This document completes `policy.schema.json`. The schema fixes the shape of a
policy; this page fixes what the schema cannot express and what evaluating a
policy means. Core implements it, and the conformance vectors in
`conformance/` test it. Decisions behind it: ADR-006, ADR-009, ADR-010,
ADR-011, ADR-013.

## Document

A policy is a JSON or YAML document. Required fields: `id`, `scope`,
`inputSchema`, `outcomeType`, `language`, `body`, `default`,
`onIndeterminate`, `mode`. Optional: `description`, `owner`, and `version`,
which Studio assigns on publish. Unknown fields are rejected.

| Field | Meaning |
|---|---|
| `inputSchema` | JSON Schema 2020-12 of the input. The input is always an object. |
| `outcomeType` | `{ kind: enum, values, closed?, open? }` for a decision enum, or `{ kind: value, schema }` for a typed JSON value. `closed` and `open` name the values that `fail-closed` and `fail-open` map to; `closed` is also the value `deny-overrides` ranks first. `ref` names a shared outcome type; see [Shared outcome types](#shared-outcome-types). |
| `language` | Condition language and major version, `cel@1`. Semantic configuration: it travels in the bundle (ADR-015). |
| `body` | A node. `kind: rule` (the default kind) is a leaf: `id`, `when`, `then`. `kind: ruleSet` has a `combinator` and child `rules`. `kind: table` is a decision table: `hitPolicy`, `columns` and `rows`. A child of a rule set can be `kind: policy`, which asks another policy; see [References](#references). |
| `then` | `outcome` (a literal) or `outcomeExpr` (an expression), plus optional `reason` and `obligations`. |
| `default` | `none`, or `{ outcome, reason? }`. Required and explicit (ADR-006). |
| `onIndeterminate` | `error`, `{ outcome, reason? }`, `escalate`, or for decision enums the aliases `fail-closed` and `fail-open`. |
| `mode` | `enforce`, `shadow` or `advisory`. See [Modes](#modes). |
| `namespace` | Optional. The namespace the policy belongs to (ADR-024). Fixed when the policy is created. It does not change a decision; Studio uses it for access and for the constraints of the namespace, which are checked with every validation (`UNKNOWN_NAMESPACE`, `NAMESPACE_CONSTRAINT`). |
| `log` | Optional. `redact` lists what the policy keeps out of the decision log; see "Decision log" below. |

## Semantic rules

A document that passes the schema is still invalid when it breaks one of
these. Core reports each with a stable code. The files under
`examples/invalid/` marked `semantic` in `expect.yaml` cover them.

| Code | Rule |
|---|---|
| `SCHEMA` | The document matches `policy.schema.json`. Reported once per violation, with the JSON pointer of the offending value. |
| `UNSUPPORTED_LANGUAGE` | An engine must be registered for `language` (FR-6.11). |
| `UNSUPPORTED_ON_INDETERMINATE` | `onIndeterminate` is one of the values above. |
| `OUTCOME_TYPE_NOT_FOUND` | An outcome type given by name alone is one that is registered. |
| `REFERENCE_NOT_FOUND`, `REFERENCE_INVALID`, `REFERENCE_CYCLE`, `REFERENCE_TOO_DEEP`, `REFERENCE_OUTCOME_TYPE`, `REFERENCE_MODE`, `REFERENCE_AS_BODY` | The rules for a reference to another policy; see [References](#references). |
| `EVALUATOR_NOT_FOUND`, `EVALUATOR_TYPE`, `EVALUATOR_PARAMS`, `EVALUATOR_TIMEOUT`, `EVALUATOR_AS_BODY`, `CLASSIFY_TYPE`, `AGENT_MODE`, `AGENT_ORDER`, `AGENT_APPROVAL` | The rules for an evaluator leaf; see [Evaluator leaves](#evaluator-leaves). |
| `NESTING_NOT_SUPPORTED` | Phase 1 accepts one rule, or one rule set over leaf rules (ADR-013). The schema already admits deeper trees. |
| `DUPLICATE_RULE_ID` | Node ids are unique within a policy. |
| `INVALID_OUTCOME_TYPE` | `closed` and `open` are members of `values` and differ. `outcomeType.schema` is a valid JSON Schema. |
| `PRIORITY_NOT_USED` | `priority` appears only on children of a rule set whose combinator is `priority`, and on rows of a table whose hit policy is `priority`. |
| `COMBINATOR_NEEDS_NUMBER` | With `sum` or `max`, `outcomeType.schema` has `type: number` or `type: integer`. |
| `UNKNOWN_COLUMN` | Every key of a table row's `when` is the id of one of the table's `columns`, and column ids are unique. |
| `COLLECT_NEEDS_ARRAY` | With `hitPolicy: collect`, `outcomeType.schema` has `type: array`. |
| `INVALID_OUTCOME` | Every literal outcome (in a rule, in `default`, in `onIndeterminate`) conforms to `outcomeType`. An outcome is never null. |
| `INVALID_INPUT_SCHEMA` | `inputSchema` is a valid JSON Schema. |
| `EXPRESSION` | Every `when` and `outcomeExpr` compiles in the policy's language, and a `when` is a boolean expression. Only the variable `input` is in scope. |
| `TOO_MANY_RULES` | The policy is within the configured safety limit (operational, ADR-007). |

`onChildIndeterminate: skip` is valid and produces the warning
`SKIP_CHILD_INDETERMINATE` (ADR-011).

### Analysis warnings

A valid document can still hold rules that do not do what was meant. Studio
reports these as warnings before publish (FR-2.10); they never block a
publish and Verdict does not compute them.

| Code | Finding | Path |
|---|---|---|
| `RULE_NEVER_MATCHES` | The conditions of a rule or row contradict each other, so no input matches it. | the `when` of the rule, or the row |
| `UNREACHABLE_RULE` | Where order decides (combinator `first-match` or `priority`, hit policy `first` or `priority`), every input that matches the rule also matches one that is tried before it. | the later rule or row |
| `OVERLAP` | With hit policy `unique`, two rows can match the same input and give the same outcome. Such a request is INDETERMINATE. | the later row |
| `CONFLICT` | The same, with different outcomes. | the later row |
| `GAP` | With `default: none`, some input matches no row of the table. | `/body/rows` |

The analysis is sound but not complete: it reads conditions that are
comparisons of an input field with a constant (`==`, `!=`, `<`, `<=`, `>`,
`>=`, `in`) joined by `&&`, over fields whose type or `enum` the input
schema declares, and says nothing about anything else. Every finding names
an example input where one exists, and that example is checked by
evaluating the rules on it, so a finding is never a guess. A policy with
more than 20,000 combinations of field ranges is not analysed for gaps, and
at most 50 findings are reported.

The schema itself enforces that `fail-closed` needs a decision enum with
`closed`, that `fail-open` needs one with `open`, and that `deny-overrides`
needs one with `closed`.

## Input schema

`inputSchema` is JSON Schema, draft 2020-12, with these limits, so that
every implementation validates the same inputs the same way:

- **Self-contained.** `$ref` may point inside the same schema only
  (`#/$defs/...`). A reference to anything else, a file or a URL, is refused
  at validation with `INVALID_INPUT_SCHEMA`; nothing is ever fetched.
- **`format` is an annotation**, as the draft defines by default. It never
  fails an input: `{ type: string, format: date-time }` accepts
  `"tomorrow"`. A rule that needs a real timestamp converts the string in
  its condition, and a failed conversion is `EXPRESSION_ERROR`.
- **`pattern` uses RE2 syntax** (no backreferences or lookaround), the same
  dialect as `matches` in `cel@1`. A pattern outside it is refused with
  `INVALID_INPUT_SCHEMA`.
- `contentEncoding`, `contentMediaType` and `contentSchema` are annotations.

## Input value model

Values reach the condition language as plain data: null, boolean, integer,
double, string, list and map. JSON has one number type and the languages do
not (in CEL, `int * double` is an error, ADR-009), so the mapping is fixed
here and is the same on every interface:

1. A number in a field that `inputSchema` declares `type: number` is a
   double, also when its value is integral.
2. A number in a field declared `type: integer` is an integer when its
   value fits a signed 64-bit integer. (A value that does not fit, or is
   not integral, already fails input validation or falls under rule 3.)
3. Any other number is an integer when its value is integral and its
   magnitude is at most 2^53 (9007199254740992, inclusive), and a double
   otherwise.

A `type` written as a list counts as `number` when the list contains
`number`, and otherwise as `integer` when it contains `integer`:
`type: [number, "null"]` is rule 1.

The schema is followed through `properties` and `items` only. Composition
keywords (`$ref`, `allOf`, `oneOf`, …) do not type a field, so rule 3
applies there. The mapping depends on the value, never on how it was
written: `5`, `5.0` and `5e0` are the same input. Integers beyond ±2^53
cannot be carried exactly by every transport; send such identifiers as
strings.

Outcomes leave the language as the same plain data. A value with no plain
form (a timestamp, a duration, bytes, a type, NaN, an infinity, a map with
non-string keys) is not an outcome.

## Evaluation

`F(x)` is `FIRED` with outcome x, `N` is `NOT_APPLICABLE`, `I` is
`INDETERMINATE`. Evaluation has no side effects and no access to a clock,
randomness or I/O (FR-1.7).

**1. Input.** The input is validated against `inputSchema`. If it does not
match, the result is `I` with cause `INVALID_INPUT` and no rule is
evaluated.

**2. Rule.**

| `when` | Result |
|---|---|
| evaluation error, or a result that is not a boolean (including null) | `I`, cause `EXPRESSION_ERROR` |
| `false` | `N` |
| `true` | the outcome: the literal, or `outcomeExpr` evaluated. An error in `outcomeExpr` is `I` with cause `EXPRESSION_ERROR`; a computed value that does not conform to `outcomeType` is `I` with cause `INVALID_OUTCOME`. Otherwise `F(outcome)` with the rule's `reason` and `obligations`. |

`outcomeExpr` is not evaluated when `when` is false.

**3. Rule set.** Children are evaluated in document order.

`first-match`: the first child that is not `N` is the result, and
evaluation stops there. An `I` child stops evaluation, because it cannot be
known whether it would have matched. No such child: `N`.

`deny-overrides`: a maximum over `F(closed)` > `I` > other `F(x)` > `N`.
Evaluation stops at the first `F(closed)`, since nothing outranks it.
Otherwise every child is evaluated, then:

- any `I` child: `I`, reporting the first one;
- else, any `F(x)`: the one whose outcome ranks highest. A value earlier in
  `outcomeType.values` outranks a later one, except that `closed` always
  ranks first and `open` always ranks last. With `values: [LOW, HIGH]` and
  neither declared, `LOW` wins over `HIGH`. Children with equal outcomes
  keep the first;
- else `N`.

`permit-overrides` is the mirror of `deny-overrides`: a maximum over
`F(open)` > `I` > other `F(x)` > `N`. Evaluation stops at the first
`F(open)`. Otherwise every child is evaluated, then: any `I` child gives `I`,
reporting the first one; else the `F(x)` whose outcome ranks highest, where a
value earlier in `outcomeType.values` outranks a later one, except that `open`
always ranks first and `closed` always ranks last; else `N`. It needs an enum
outcome type that declares `open`. Note what this means: one rule that
allows wins over another rule that fails to evaluate.

`priority`: the children are tried from the highest `priority` to the lowest,
in document order among children of equal priority; a child without
`priority` has priority 0. In that order it behaves as `first-match`: the
first child that is not `N` is the result and evaluation stops, and an `I`
child stops evaluation. The trace lists the children in the order they were
tried. `priority` on a child of any other rule set is an error
(`PRIORITY_NOT_USED`), because it would be ignored.

`sum` and `max` combine numbers. They need a value outcome type whose schema
has `type: number` or `type: integer`. Every child is evaluated, then:

- any `I` child: `I`, reporting the first one;
- else, no `F` child: `N`;
- else `max`: the `F(x)` with the greatest outcome, with its reason and
  obligations; children with equal outcomes keep the first;
- else `sum`: `F(total)`, where the total is the outcomes added in document
  order. The reason is the reasons of the fired children joined with `; `,
  and the obligations are theirs in document order. A total that does not
  conform to `outcomeType`, or is not a finite number that a JSON number can
  hold exactly (an integer total beyond 2^53), is `I` with cause
  `INVALID_OUTCOME`.

With `onChildIndeterminate: skip`, an `I` child counts as `N` in every
combinator. The trace still shows it as `INDETERMINATE`, with
`skipped: true`.

**4. Decision table.** A table is rows of cells under named columns. A cell
is a boolean expression in the policy's language, with `input` in scope like
any `when`; the column says what the cell is about and has no other meaning.
A row and a rule share the same `then`, and row ids share the id space of
rule ids.

A row is evaluated like a rule whose condition is its cells joined by "and",
in the order of `columns`:

| Cells | Row result |
|---|---|
| a cell fails to evaluate, or is not a boolean, before any cell is false | `I`, cause `EXPRESSION_ERROR` |
| a cell is `false` | `N`; the cells after it are not evaluated |
| every cell is `true`, or the row has no cells | the row's outcome, as for a rule |

The hit policy says which rows decide:

- `first`: rows are tried in document order; the first row that is not `N`
  is the result and evaluation stops. An `I` row stops evaluation.
- `priority`: as `first`, with the rows tried from the highest `priority` to
  the lowest, in document order among equals; a row without `priority` has
  priority 0.
- `unique`: every row is evaluated. Any `I` row: `I`, reporting the first
  one, because it cannot be known whether that row would have matched. More
  than one `F` row: `I` with cause `AMBIGUOUS_MATCH`; a table never picks
  one of several matching rows silently. Exactly one `F` row: that row. None:
  `N`.
- `collect`: every row is evaluated. Any `I` row: `I`, reporting the first
  one. No `F` row: `N`. Otherwise `F(list)`, where the list holds the
  outcomes of the matching rows in document order; the reason is their
  reasons joined with `; `, and the obligations are theirs in document
  order. `collect` needs a value outcome type whose schema has
  `type: array`. The outcome of a single row is not checked on its own: the
  list is checked against `outcomeType`, and a list that does not conform is
  `I` with cause `INVALID_OUTCOME`.

The trace lists the rows that were evaluated, in the order they were tried,
by row id. A table is valid as the body of a policy, not inside a rule set
(ADR-013). Aggregating a collected list (a sum, a maximum, a count) is not
part of the table: use the `sum` or `max` combinator, or aggregate in the
caller.

**5. Policy root.**

| Body result | Output |
|---|---|
| `F(x)` | `status: FIRED`, the outcome, the rule's reason and obligations. |
| `N`, `default: none` | `status: NOT_APPLICABLE`. |
| `N`, `default: { outcome }` | `status: FIRED` with the default's outcome and reason, `trace.defaultApplied: true`. |
| `I`, `onIndeterminate: error` | `status: INDETERMINATE`, the standard reason of the cause. |
| `I`, `onIndeterminate: escalate` | `status: ESCALATE`, no outcome, and the reason "The policy could not be evaluated and asks for the decision to be escalated". |
| `I`, `onIndeterminate: { outcome }` or an alias | `status: FIRED` with that outcome, `trace.onIndeterminateApplied: true`, and the configured reason or else the standard reason of the cause. |

In every `I` row `trace.indeterminate` records the cause and, for a rule,
its id. The default is never applied to an `I` result, and `onIndeterminate`
is never applied to an `N` result.

Standard reasons, part of the contract:

| Cause | Reason |
|---|---|
| `INVALID_INPUT` | Input does not match the input schema |
| `EXPRESSION_ERROR` | A rule could not be evaluated |
| `INVALID_OUTCOME` | A rule produced an outcome that does not match the outcome type |
| `AMBIGUOUS_MATCH` | More than one row of a unique decision table matched |

**6. Output.** `obligations` is always present, and empty unless the rule
that produced the outcome declares some. A default or an `onIndeterminate`
outcome carries none. `trace.evaluated` lists the rules that were evaluated,
in order, each with its status; rules that were not reached are absent.
`trace.indeterminate.message` and `trace.evaluated[].error` hold detail
whose text depends on the engine and is not part of the contract.

`ESCALATE` (FR-4.8, ADR-028) tells the caller that the policy could not
decide and that its author wants the decision handed on, to a person or to
another system, and not treated as a failure of the caller's request. Like
`INDETERMINATE` it carries no outcome, so it can never be read as an allow.
It is produced only by `onIndeterminate: escalate`; a rule cannot return
it, and a default cannot.

## Shared outcome types

An outcome type can be defined once in Studio and named by policies
(FR-1.9, ADR-028): `outcomeType: { ref: decision }`. Callers of every
policy that names it know what to expect.

- A draft may give the name alone. Whenever a draft is checked or tried,
  the registered definition is used. A draft that also writes a definition
  that differs gets the warning `OUTCOME_TYPE_REPLACED`; a name that is
  not registered is the error `OUTCOME_TYPE_NOT_FOUND`.
- On publish Studio writes the definition next to the name. A published
  version therefore says what it returns wherever it is read, and a later
  change to the shared type, or its removal, does not change it. Verdict
  reads the definition in the version and has no registry.
- A shared type is changed by saving it again. Drafts take the new
  definition; published versions keep theirs until the policy is
  published again.

## References

A child of a rule set can ask another policy (FR-1.10, ADR-028):

```yaml
body:
  kind: ruleSet
  combinator: deny-overrides
  rules:
    - { kind: policy, id: company-rules, policy: company-guardrail, use: rules }
    - { id: no-shell, when: 'input.tool == "shell"', then: { outcome: DENY } }
```

The other policy gets the same input, validated against its own input
schema, and its result takes the place of a rule's result in the
combinator. `use` is required and says which result:

| `use` | The node's result |
|---|---|
| `rules` | What the other policy's rules decide: `F`, `N` or `I`. Its `default` and `onIndeterminate` are not applied, so when none of its rules applies the referring policy goes on to its next rule. |
| `answer` | What the other policy would answer a caller, with its `default` and `onIndeterminate` applied. An answer of `INDETERMINATE` or `ESCALATE` is `I` at the node. |

Rules, each with its code:

| Code | Rule |
|---|---|
| `REFERENCE_NOT_FOUND` | The other policy has a version that answers callers in the same bundle. A policy that only has a shadow version is not found. |
| `REFERENCE_INVALID` | The other policy is itself valid. |
| `REFERENCE_CYCLE` | References do not lead back to the policy they start from, directly or through others. |
| `REFERENCE_TOO_DEEP` | A chain of references is at most five policies long. |
| `REFERENCE_OUTCOME_TYPE` | Both policies have the same outcome type definition. |
| `REFERENCE_MODE` | A policy in mode `enforce` does not refer to an advisory one. |
| `REFERENCE_AS_BODY` | A reference is a child of a rule set, not the whole body. |
| `REFERENCE_NAMESPACE` | Studio only: a policy refers to policies of its own namespace or to policies without a namespace (ADR-024). |

A reference names a policy, not a version: it resolves to the version
that answers in the same bundle, so promoting the other policy changes
what the referring one decides, and the bundle hash in every decision
says which combination ran. Studio builds no bundle in which a reference
cannot be resolved; a change that would leave one is refused. The rules
of the other policy count toward the rule limit of the referring one.

In the trace the node carries `policy`, `version`, `defaultApplied`,
`onIndeterminateApplied` and, in `evaluated`, the trace of the other
policy's rules.

## Evaluator leaves

A child of a rule set can ask an evaluator outside the policy (FR-1.11,
FR-4.10, ADR-030): an external decision engine, a classifier or an agent.

```yaml
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - { id: block-shell, when: 'input.tool == "shell"', then: { outcome: DENY } }
    - kind: evaluator
      id: risk-check
      evaluator: risk-engine      # the name the runtime knows it by
      type: engine                # engine | classifier | agent
      timeout: 200ms              # required; at most 30s
      params: { package: tools/risk }
      breaker: { failures: 5, cooldown: 10s }
```

The evaluator gets the input of the decision and the leaf's `params`, and
answers what a rule answers: an outcome with an optional reason and
obligations (`F`), or that it does not apply (`N`). The result takes the
place of a rule's result in the combinator, so a leaf is only asked when
the combinator gets to it: under `first-match`, not when a rule before it
fired.

The policy says which evaluator, of which type, and how long to wait.
Where the evaluator runs and how it is reached is configuration of the
runtime: its evaluators file ([evaluator-protocol.md](evaluator-protocol.md)). This keeps the line of ADR-007: what can change a decision is in
the policy, and the timeout and the circuit breaker can.

A leaf that does not answer is `I` at the node, with one of these causes.
The rule set's `onChildIndeterminate` and the policy's `onIndeterminate` then
apply as they do for a rule that fails:

| Cause | When | Standard reason |
|---|---|---|
| `EVALUATOR_ERROR` | The evaluator returned an error, or an answer that is not a result. | An evaluator failed |
| `EVALUATOR_TIMEOUT` | No answer within `timeout`. The decision does not wait longer, also when the evaluator ignores the deadline. | An evaluator did not answer in time |
| `EVALUATOR_UNAVAILABLE` | The circuit is open, or the runtime has no evaluator bound to the leaf. | An evaluator is not available |
| `INVALID_OUTCOME` | The outcome it returned is not of the policy's outcome type. | as for a rule |

Circuit breaker: after `failures` failed calls in a row (default 5) the
leaf is not called for `cooldown` (default 10s) and is `I` at once. After
the cooldown one call is let through; if it answers, the leaf is called
again as before, otherwise the cooldown starts again. The state is kept
per leaf and per loaded bundle, in the memory of the runtime.

Rules, each with its code:

| Code | Rule |
|---|---|
| `EVALUATOR_NOT_FOUND` | The runtime has an evaluator of that name. Verdict checks this when it loads a bundle and refuses a bundle that fails it, keeping the one in use. |
| `EVALUATOR_TYPE` | The evaluator the runtime has is of the type the leaf states. |
| `EVALUATOR_TIMEOUT` | `timeout` and `breaker.cooldown` are durations such as `200ms` or `2s`; `timeout` is at most 30s. |
| `EVALUATOR_AS_BODY` | A leaf is a child of a rule set, not the whole body, so that the policy says what happens when the evaluator does not decide. |
| `EVALUATOR_PARAMS` | The leaf's `params` are ones the evaluator can work with. What each kind of evaluator takes is in [evaluator-protocol.md](evaluator-protocol.md). |
| `AGENT_MODE`, `AGENT_ORDER`, `AGENT_APPROVAL` | The rules for a leaf of type `agent`; see [Agent leaves](#agent-leaves). |

### Agent leaves

A leaf of type `agent` is answered by something that judges and is not
deterministic. Two rules keep it from being the only thing that decides
(FR-6.4, ADR-033):

- **Deterministic first.** An agent leaf is a child of a `first-match`
  rule set, and only other agent leaves come after it (`AGENT_ORDER`). So
  the agent is asked only when no rule, reference, engine or classifier
  before it decided.
- **Enforcing only after a review.** A policy with an agent leaf runs in
  mode `shadow` or `advisory`. In mode `enforce` it is valid only with
  `agentEnforcement: { requestedBy, approvedBy, review }`, the record that
  a second person approved the publish of exactly that version
  (`AGENT_MODE` without it). Studio adds the record when the review is
  approved and takes no draft that brings its own; the next version needs
  its own review. The record on a policy that has no agent leaf in mode
  enforce, or with the same person in both places, is `AGENT_APPROVAL`.

Where a policy is written and waits for its review, an enforcing agent
without the record is a warning, `AGENT_NEEDS_REVIEW`; a runtime refuses
it. Core checks that the record is there. That a second person made it is
Studio's doing, and for a bundle built another way, the doing of whoever
signs the bundle.

### Classifier leaves

A leaf of type `classifier` can decide by thresholds (FR-6.3, ADR-032):

```yaml
- kind: evaluator
  id: screen-prompt
  evaluator: content-classifier
  type: classifier
  timeout: 500ms
  classify:
    text: prompt                       # the input field with the text; dots for a nested one
    labels:
      - { label: toxicity, atLeast: 0.9, then: { outcome: DENY, reason: The prompt is abusive } }
      - { label: toxicity, atLeast: 0.6, then: { outcome: REVIEW } }
```

The classifier is sent the text and the labels, and nothing else of the
input. It returns a score from 0 to 1 for each label. The entries of
`labels` are read in order and the first whose score is at least `atLeast`
fires its `then`; when none does the leaf is `N`. What a score means is
therefore in the policy: the same classifier can serve a strict and a
lenient policy, and changing a threshold is a new version.

| Case | The leaf |
|---|---|
| The text is absent or empty | `N`; the classifier is not asked |
| The text is not a string | `I`, cause `INVALID_INPUT` |
| A label asked about has no score, or a score outside 0 to 1 | `I`, cause `EVALUATOR_ERROR`. A missing score is never read as 0. |
| The classifier fails or is late | as for any leaf |

The trace node carries `scores`: the score of each label the policy asks
about, also when no threshold was reached. Scores of other labels the
classifier returned are dropped. `CLASSIFY_TYPE`: only a leaf of type
`classifier` has a `classify` part. Without it, a classifier leaf answers
with an outcome itself, like any evaluator.

A runtime without a list of evaluators, which is how Studio validates and
test-runs by default, checks a leaf for its form only; evaluated there, the
leaf is `I` with `EVALUATOR_UNAVAILABLE`.

In the trace the node carries `evaluator` and `evaluatorType`. A decision
with a leaf is as reproducible as the evaluator is: the trace says that
one was asked, and replaying such a decision asks it again.

## Modes

The mode says what a caller may do with the result (FR-4.9, ADR-023). It is
part of the version, so changing it is a publish.

| Mode | The caller receives | The decision log holds |
|---|---|---|
| `enforce` | the output | the output |
| `advisory` | the output, with `trace.mode: advisory`: it is to be shown or recorded and not enforced | the output |
| `shadow` | nothing of what the version computed | the output, marked `shadow` |

A bundle may hold several versions of a policy. For a request that names no
version:

- the version that answers is the highest one that is not in shadow mode;
- every shadow version of the policy in the bundle is evaluated on the same
  input and logged, whatever its number;
- when all versions are in shadow mode, the highest is evaluated and logged,
  and the answer is the placeholder below.

A request that names a version gets that version alone; if it is a shadow
version, the answer is the placeholder.

The placeholder has status `NOT_APPLICABLE`, no `outcome`, empty
`obligations`, a `reason` saying that the policy is in shadow mode, and a
trace with `mode: shadow` and an empty `evaluated`. Input validation and
the errors of the error model apply as for any request.

Studio puts the last version that was active in an environment and not in
shadow mode into the bundle next to an active shadow version, so that
publishing a shadow version changes what is logged and not what is
answered.

The record of a shadow evaluation carries `shadow: true`, and `answered`
when another version answered the caller: that version, its status and
outcome, and `differs` (status or outcome not equal).

## Decision log

`log.redact` is a list of JSON pointers to values that must not leave the
runtime in a decision record (FR-5.3). It belongs to the policy because the
author knows which fields are sensitive, and it travels in the bundle, so
every runtime that decides with the policy hides the same values.

- A pointer starts with `/input/`, or is `/output/outcome`, `/output/reason`
  or `/output/obligations`, or a path below `outcome` or `obligations`.
  Status and trace cannot be redacted: a record always says what was
  decided and by which rule.
- The segment `*` stands for every key of an object and every element of a
  list: `/input/items/*/token`.
- The value is replaced by the string `[REDACTED]`, whatever its type. A
  pointer to something that is not in a given record changes nothing.
- When a policy redacts anything, the free-text detail of the trace
  (`trace.indeterminate.message`, `trace.evaluated[].error`) is replaced too,
  because an engine may quote input values in an error message.

Redaction applies to the record handed to a decision sink, and to nothing
else: the decision, and the output the caller receives, are never changed.

## The language `cel@1`

CEL as specified by the CEL language definition: the standard functions and
macros (`has`, `all`, `exists`, `exists_one`, `map`, `filter`), plus the
strings extension (`charAt`, `indexOf`, `lastIndexOf`, `join`, `lowerAscii`,
`upperAscii`, `replace`, `split`, `substring`, `trim`, `reverse`, `format`,
`strings.quote`). One variable is in scope: `input`, a map from string to dynamic
values.

- There is no clock and no randomness. Time arrives in the input as an
  RFC 3339 string and is converted with `timestamp()`.
- Iterating a map visits its keys in sorted order.
- Evaluation of one expression has a budget of 1,000,000 CEL cost units.
  Exceeding it is an evaluation error. The budget belongs to the language
  version: it is the same in every implementation and deployment.
- `string()` of a timestamp keeps the offset the timestamp was written
  with. Give timestamps in UTC when the text matters.

The language vectors under `conformance/language/cel@1/` are the executable
form of this section.
