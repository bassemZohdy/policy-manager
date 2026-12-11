package core_test

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/engine/celgo"
	"github.com/bassemZohdy/policy-manager/spec"
)

func analyze(t *testing.T, yaml string) core.Issues {
	t.Helper()
	doc, err := core.ParseDocument("policy.yaml", []byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	p, issues := core.Compile(doc, engine.Single{Engine: celgo.MustNew()}, core.Options{})
	if p == nil {
		t.Fatalf("the policy does not compile: %v", issues)
	}
	out := p.Analyze()
	for _, i := range out {
		if i.Severity != "warning" {
			t.Errorf("a finding of the analysis is never an error: %+v", i)
		}
	}
	return out
}

func codes(is core.Issues) string {
	var out []string
	for _, i := range is {
		out = append(out, i.Code+" "+i.Path)
	}
	return strings.Join(out, "; ")
}

const accessHead = `
id: access
scope: { kind: data-access }
inputSchema:
  type: object
  properties:
    action: { type: string, enum: [read, write, delete] }
    role: { type: string }
    level: { type: integer, minimum: 0, maximum: 10 }
    internal: { type: boolean }
    amount: { type: number, minimum: 0 }
    tag: {}
language: cel@1
outcomeType: { kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
default: { outcome: DENY }
onIndeterminate: fail-closed
mode: enforce
`

func rules(combinator string, whens ...string) string {
	var b strings.Builder
	b.WriteString(accessHead + "body:\n  kind: ruleSet\n  combinator: " + combinator + "\n  rules:\n")
	for i, w := range whens {
		outcome := "ALLOW"
		if i%2 == 1 {
			outcome = "DENY"
		}
		fmt.Fprintf(&b, "    - id: r%d\n      when: %q\n      then: { outcome: %s }\n", i, w, outcome)
	}
	return b.String()
}

func TestAnalyzeUnreachableAndNeverMatching(t *testing.T) {
	for name, tc := range map[string]struct {
		combinator string
		whens      []string
		want       string
	}{
		"nothing to report": {"first-match", []string{
			`input.action == "read" && input.role == "auditor"`, `input.action == "read"`, `input.action != "read" && input.level >= 5`}, ""},
		"a narrower rule after a wider one": {"first-match", []string{
			`input.action == "read"`, `input.action == "read" && input.role == "auditor"`}, "UNREACHABLE_RULE /body/rules/1"},
		"the same condition twice": {"first-match", []string{
			`input.role == "admin"`, `input.action == "write"`, `input.role == "admin"`}, "UNREACHABLE_RULE /body/rules/2"},
		"a range inside an earlier range": {"first-match", []string{
			`input.level >= 3`, `input.level > 5 && input.level < 9`}, "UNREACHABLE_RULE /body/rules/1"},
		"whole numbers: above 4 is at least 5": {"first-match", []string{
			`input.level >= 5`, `input.level > 4`}, "UNREACHABLE_RULE /body/rules/1"},
		"real numbers: above 4 is not at least 5": {"first-match", []string{
			`input.amount >= 5.0`, `input.amount > 4.0`}, ""},
		"a list inside an earlier list": {"first-match", []string{
			`input.action in ["read", "write"]`, `input.action == "write" && input.internal`}, "UNREACHABLE_RULE /body/rules/1"},
		"the enum makes two rules cover everything": {"first-match", []string{
			`input.action != "delete"`, `input.action in ["read", "write"] && input.level == 3`}, "UNREACHABLE_RULE /body/rules/1"},
		"after a rule that always matches": {"first-match", []string{
			`input.action == "read"`, `true`, `input.role.startsWith("a")`}, "UNREACHABLE_RULE /body/rules/2"},
		"only where the first match decides": {"deny-overrides", []string{
			`input.action == "read"`, `input.action == "read" && input.role == "auditor"`}, ""},
		"a wider rule after a narrower one is fine": {"first-match", []string{
			`input.action == "read" && input.internal`, `input.action == "read"`}, ""},
		"an earlier rule on a field the later one leaves open": {"first-match", []string{
			`input.action == "read" && input.role == "auditor"`, `input.action == "read"`}, ""},
		"a rule the analysis cannot follow hides nothing": {"first-match", []string{
			`input.action == "read" || input.internal`, `input.action == "read"`}, ""},
		"a field without a declared type is not followed": {"first-match", []string{
			`input.tag == "a"`, `input.tag == "a" && input.internal`}, ""},
		"contradicting conditions": {"deny-overrides", []string{
			`input.action == "read" && input.action == "write"`}, "RULE_NEVER_MATCHES /body/rules/0/when"},
		"a value outside the enum": {"deny-overrides", []string{
			`input.action == "approve"`}, "RULE_NEVER_MATCHES /body/rules/0/when"},
		"a value outside the bounds": {"deny-overrides", []string{
			`input.level > 10`, `input.amount < 0.0`, `input.level >= 10`}, "RULE_NEVER_MATCHES /body/rules/0/when; RULE_NEVER_MATCHES /body/rules/1/when"},
		"an empty range": {"deny-overrides", []string{
			`input.level > 3 && input.level < 4`, `input.amount > 3.0 && input.amount < 4.0`}, "RULE_NEVER_MATCHES /body/rules/0/when"},
		"the constant false": {"first-match", []string{
			`false`, `input.action == "read"`}, "RULE_NEVER_MATCHES /body/rules/0/when"},
		"a boolean both ways": {"deny-overrides", []string{
			`input.internal && !input.internal`}, "RULE_NEVER_MATCHES /body/rules/0/when"},
	} {
		if got := codes(analyze(t, rules(tc.combinator, tc.whens...))); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
	// By priority, the order of trying is not the order of writing.
	byPriority := accessHead + `body:
  kind: ruleSet
  combinator: priority
  rules:
    - { id: narrow, priority: 1, when: 'input.action == "read" && input.internal', then: { outcome: ALLOW } }
    - { id: wide, priority: 5, when: 'input.action == "read"', then: { outcome: DENY } }
`
	got := analyze(t, byPriority)
	if codes(got) != "UNREACHABLE_RULE /body/rules/0" || !strings.Contains(got[0].Message, "rule narrow is never reached: every request that matches it also matches rule wide") {
		t.Errorf("priority: %v", got)
	}
}

const feeHead = `
id: fee
scope: { kind: business-rule }
inputSchema:
  type: object
  required: [tier, amount]
  properties:
    tier: { enum: [standard, gold] }
    amount: { type: number, minimum: 0 }
    region: { type: string }
language: cel@1
outcomeType: { kind: value, schema: { type: number } }
onIndeterminate: error
mode: enforce
`

func table(hitPolicy, def string, rows ...string) string {
	var b strings.Builder
	b.WriteString(feeHead + "default: " + def + "\nbody:\n  kind: table\n  hitPolicy: " + hitPolicy +
		"\n  columns: [{ id: tier }, { id: amount }, { id: region }]\n  rows:\n")
	for i, r := range rows {
		fmt.Fprintf(&b, "    - id: row%d\n      when: { %s }\n      then: { outcome: %d }\n", i, r, i)
	}
	return b.String()
}

func TestAnalyzeTables(t *testing.T) {
	complete := []string{
		`tier: 'input.tier == "gold"'`,
		`tier: 'input.tier == "standard"', amount: 'input.amount < 1000.0'`,
		`tier: 'input.tier == "standard"', amount: 'input.amount >= 1000.0'`,
	}
	if got := analyze(t, table("unique", "none", complete...)); len(got) != 0 {
		t.Errorf("a complete table without overlaps: %v", got)
	}

	// Two rows that can both match where only one may.
	got := analyze(t, table("unique", "none",
		`tier: 'input.tier == "gold"'`,
		`amount: 'input.amount >= 5000.0'`,
		`tier: 'input.tier == "standard"', amount: 'input.amount < 5000.0'`))
	if codes(got) != "CONFLICT /body/rows/1" {
		t.Fatalf("overlapping rows: %v", got)
	}
	if m := got[0].Message; !strings.Contains(m, "row row0 and row row1 can both match, for example when input.amount is 5000 and input.tier is \"gold\"") || !strings.Contains(m, "INDETERMINATE") {
		t.Errorf("the finding names the rows and an example: %s", m)
	}
	// The example is real: the policy is indeterminate for it.
	doc, _ := core.ParseDocument("p.yaml", []byte(table("unique", "none",
		`tier: 'input.tier == "gold"'`, `amount: 'input.amount >= 5000.0'`, `tier: 'input.tier == "standard"', amount: 'input.amount < 5000.0'`)))
	p, _ := core.Compile(doc, engine.Single{Engine: celgo.MustNew()}, core.Options{})
	if out := p.Evaluate(map[string]any{"tier": "gold", "amount": 5000.0}); out.Status != core.Indeterminate || out.Trace.Indeterminate.Cause != core.CauseAmbiguousMatch {
		t.Errorf("the reported example evaluates to %+v", out)
	}

	// The same outcome in both rows is still an ambiguous match.
	same := feeHead + `default: none
body:
  kind: table
  hitPolicy: unique
  columns: [{ id: tier }, { id: amount }]
  rows:
    - { id: a, when: { tier: 'input.tier == "gold"' }, then: { outcome: 0 } }
    - { id: b, when: { amount: 'input.amount == 0.0' }, then: { outcome: 0 } }
    - { id: c, when: { tier: 'input.tier == "standard"', amount: 'input.amount > 0.0' }, then: { outcome: 1 } }
`
	if got := analyze(t, same); codes(got) != "OVERLAP /body/rows/1" {
		t.Errorf("overlap with one outcome: %v", got)
	}
	// Overlap matters only where exactly one row may match.
	for _, hp := range []string{"first", "collect"} {
		doc := table(hp, "none", `tier: 'input.tier == "gold"'`, `amount: 'input.amount >= 0.0'`)
		if hp == "collect" {
			doc = strings.Replace(doc, "schema: { type: number }", "schema: { type: array }", 1)
		}
		if got := codes(analyze(t, doc)); strings.Contains(got, "OVERLAP") || strings.Contains(got, "CONFLICT") {
			t.Errorf("hit policy %s: %s", hp, got)
		}
	}

	// A gap, and that the example of it is real.
	gappy := table("unique", "none",
		`tier: 'input.tier == "gold"'`,
		`tier: 'input.tier == "standard"', amount: 'input.amount < 1000.0'`,
		`tier: 'input.tier == "standard"', amount: 'input.amount > 1000.0'`)
	got = analyze(t, gappy)
	if codes(got) != "GAP /body/rows" || !strings.Contains(got[0].Message, `no row matches when input.amount is 1000 and input.tier is "standard".`) || !strings.Contains(got[0].Message, "NOT_APPLICABLE") {
		t.Fatalf("a gap: %v", got)
	}
	doc, _ = core.ParseDocument("p.yaml", []byte(gappy))
	p, _ = core.Compile(doc, engine.Single{Engine: celgo.MustNew()}, core.Options{})
	if out := p.Evaluate(map[string]any{"tier": "standard", "amount": 1000.0}); out.Status != core.NotApplicable {
		t.Errorf("the reported gap evaluates to %+v", out)
	}
	// Several gaps are counted; a field with any text has "another value".
	got = analyze(t, table("first", "none", `tier: 'input.tier == "gold"', region: 'input.region == "eu"'`))
	if codes(got) != "GAP /body/rows" || !strings.Contains(got[0].Message, "(and 2 more such cases)") {
		t.Errorf("several gaps: %v", got)
	}
	// With a default, what no row matches is decided: not a finding.
	if got := analyze(t, table("unique", "{ outcome: 9 }", `tier: 'input.tier == "gold"'`)); len(got) != 0 {
		t.Errorf("a table with a default: %v", got)
	}
	// A row the analysis cannot follow may cover anything: no gap claimed.
	if got := analyze(t, table("first", "none", `tier: 'input.tier == "gold"'`, `amount: 'input.amount * 2.0 > 10.0'`)); len(got) != 0 {
		t.Errorf("a row with arithmetic: %v", got)
	}
	// A first-hit table has unreachable rows like a first-match rule set.
	if got := codes(analyze(t, table("first", "{ outcome: 9 }", `amount: 'input.amount >= 0.0'`, `tier: 'input.tier == "gold"', amount: 'input.amount > 5.0'`))); got != "UNREACHABLE_RULE /body/rows/1" {
		t.Errorf("unreachable row: %s", got)
	}
}

// The shipped examples are clean, and an engine that cannot describe its
// conditions is simply not analyzed.
func TestAnalyzeExamplesAndOtherEngines(t *testing.T) {
	entries, _ := fs.ReadDir(spec.Files, "examples/valid")
	for _, e := range entries {
		p, issues := compileFile(t, "examples/valid/"+e.Name())
		if p == nil {
			t.Fatalf("%s: %v", e.Name(), issues)
		}
		if got := p.Analyze(); len(got) != 0 {
			t.Errorf("%s: %v", e.Name(), got)
		}
	}
	var none *core.Policy
	if got := none.Analyze(); got != nil {
		t.Errorf("no policy: %v", got)
	}
}

func TestDescribeConditions(t *testing.T) {
	e := celgo.MustNew()
	for src, want := range map[string]string{
		`input.tier == "gold"`:                               `input.tier == [gold]`,
		`"gold" == input.tier`:                               `input.tier == [gold]`,
		`5 < input.n`:                                        `input.n > [5]`,
		`input.a.b >= -2.5 && input.ok && !input.off`:        `input.a.b >= [-2.5] && input.ok == [true] && input.off == [false]`,
		`input.r in ["eu", "uk"] && true`:                    `input.r in [eu uk]`,
		`(input.x != 1 && input.y <= 2) && input.z == false`: `input.x != [1] && input.y <= [2] && input.z == [false]`,
		`true`:                  ``,
		`false && input.x == 1`: `never`,
	} {
		s, ok := e.Describe(src)
		var parts []string
		for _, c := range s.Terms {
			parts = append(parts, fmt.Sprintf("%s %s %v", c.Field, c.Op, c.Values))
		}
		got := strings.Join(parts, " && ")
		if s.Never {
			got = "never"
		}
		if !ok || got != want {
			t.Errorf("%s: got %q (%v), want %q", src, got, ok, want)
		}
	}
	for _, src := range []string{
		`input.a == "x" || input.b == "y"`, `input.a == input.b`, `input.n + 1 > 2`, `has(input.a)`, `input.a.startsWith("x")`,
		`input["a"] == 1`, `!(input.a == 1)`, `input.a in input.list`, `x == 1`, `input == 1`, `input.a ==`, `"a" == "a"`, `1`,
	} {
		if s, ok := e.Describe(src); ok {
			t.Errorf("%s is not a simple condition, got %+v", src, s)
		}
	}
}
