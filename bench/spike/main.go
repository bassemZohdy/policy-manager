package main

// main.go drives the spike: build the corpus, render it per language, compile,
// check correctness and determinism, benchmark, and write the report.

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

type RowResult struct {
	Cond    Cond
	Outcome string // "true", "false", "error", "compile-reject", "unrenderable"
	Msg     string // first line of the error message, when error
}

type Deviation struct {
	ID     string
	Expect string
	Actual string
}

type EngineResult struct {
	Engine          Engine
	Cap             Capabilities
	Rows            []RowResult
	CompileMeanUs   float64
	EvalNsPerOp     int64
	AllocsPerOp     int64
	AllocBytesPerOp int64
	ConvertNsPerOp  int64 // -1: not separable from evaluation
	Expressible     int
	CompiledOk      int
	Matches         int
	CompileRejects  int
	Deviations      []Deviation
	Deterministic   bool
	UnrenderableIDs []string
}

func outcomeOf(ok bool, err error) (string, string) {
	if err != nil {
		msg := err.Error()
		if i := strings.IndexByte(msg, '\n'); i >= 0 {
			msg = msg[:i]
		}
		return "error", msg
	}
	if ok {
		return "true", ""
	}
	return "false", ""
}

func renderFor(e Engine, n Node) (string, bool) {
	switch e.(type) {
	case *celEngine:
		return celRender(n), true
	case *regoEngine:
		return regoRender(n), true
	case *starlarkEngine:
		return starlarkSource(n), true
	case *jsonlogicEngine:
		return jsonlRender(n)
	}
	panic("unknown engine")
}

func runEngine(e Engine, conds []Cond, base map[string]any) *EngineResult {
	res := &EngineResult{Engine: e, Cap: e.Capabilities(), ConvertNsPerOp: -1}
	var compiled []Compiled
	var compileTimes []time.Duration

	for _, cond := range conds {
		src, renderable := renderFor(e, cond.Expr)
		if !renderable {
			res.Rows = append(res.Rows, RowResult{Cond: cond, Outcome: "unrenderable"})
			res.UnrenderableIDs = append(res.UnrenderableIDs, cond.ID)
			continue
		}
		start := time.Now()
		cc, err := e.Compile(src)
		compileTimes = append(compileTimes, time.Since(start))
		if err != nil {
			res.Rows = append(res.Rows, RowResult{Cond: cond, Outcome: "compile-reject", Msg: firstLine(err.Error())})
			res.CompileRejects++
			continue
		}
		outcome, msg := outcomeOf(cc.Evaluate(base))
		res.Rows = append(res.Rows, RowResult{Cond: cond, Outcome: outcome, Msg: msg})
		res.CompiledOk++
		compiled = append(compiled, cc)
	}
	res.Expressible = len(conds) - len(res.UnrenderableIDs)

	if len(compileTimes) > 0 {
		var total time.Duration
		for _, t := range compileTimes {
			total += t
		}
		res.CompileMeanUs = float64(total.Microseconds()) / float64(len(compileTimes))
	}

	// Benchmark evaluation over the expressible, compiled rows (round-robin).
	if len(compiled) > 0 {
		inputs := make([]map[string]any, 0, len(res.Rows))
		var evals []Compiled
		for _, row := range res.Rows {
			if row.Outcome == "true" || row.Outcome == "false" || row.Outcome == "error" {
				evals = append(evals, compiled[len(evals)])
				inputs = append(inputs, base)
			}
		}
		b := testing.Benchmark(func(b *testing.B) {
			i := 0
			for n := 0; n < b.N; n++ {
				evals[i%len(evals)].Evaluate(inputs[i%len(inputs)])
				i++
			}
		})
		res.EvalNsPerOp = b.NsPerOp()
		res.AllocsPerOp = b.AllocsPerOp()
		res.AllocBytesPerOp = b.AllocedBytesPerOp()
	}

	// Input-conversion cost where it is a separate, measurable step.
	if len(compiled) > 0 {
		if cc, ok := compiled[0].(Converter); ok {
			b := testing.Benchmark(func(b *testing.B) {
				for n := 0; n < b.N; n++ {
					cc.Convert(base)
				}
			})
			res.ConvertNsPerOp = b.NsPerOp()
		}
	}

	// Correctness against the reference expectation. A compile-reject on a
	// row that expects an error counts as a match: the engine surfaces the
	// problem instead of passing it silently.
	for _, row := range res.Rows {
		if row.Outcome == row.Cond.Expect || (row.Cond.Expect == "error" && row.Outcome == "compile-reject") {
			res.Matches++
		} else if row.Outcome != "unrenderable" {
			res.Deviations = append(res.Deviations, Deviation{ID: row.Cond.ID, Expect: row.Cond.Expect, Actual: row.Outcome})
		}
	}

	// Determinism: run every row a second time; outcomes must match.
	det := true
	for _, row := range res.Rows {
		if row.Outcome == "unrenderable" || row.Outcome == "compile-reject" {
			continue
		}
		idx := indexOfCond(conds, row.Cond.ID)
		src, renderable := renderFor(e, conds[idx].Expr)
		if !renderable {
			continue
		}
		cc, err := e.Compile(src)
		if err != nil {
			det = false
			break
		}
		outcome, _ := outcomeOf(cc.Evaluate(base))
		if outcome != row.Outcome {
			det = false
			break
		}
	}
	res.Deterministic = det
	return res
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func indexOfCond(conds []Cond, id string) int {
	for i := range conds {
		if conds[i].ID == id {
			return i
		}
	}
	return -1
}

func main() {
	out := flag.String("out", "../language-spike.md", "report output path")
	flag.Parse()

	conds := BuildCorpus()
	base := baseInput()

	engines := []Engine{NewCELEngine(), NewStarlarkEngine(), NewRegoEngine(), NewJSONLogicEngine()}
	var results []*EngineResult
	for _, e := range engines {
		results = append(results, runEngine(e, conds, base))
	}

	// Interface boundary cost: one indirect call through Compiled versus a
	// direct call, with no engine behind either.
	bIface := testing.Benchmark(func(b *testing.B) {
		var c Compiled = NullCompiled{}
		for n := 0; n < b.N; n++ {
			c.Evaluate(nil)
		}
	})
	bDirect := testing.Benchmark(func(b *testing.B) {
		for n := 0; n < b.N; n++ {
			directNull(nil)
		}
	})

	report := writeReport(conds, results, bIface.NsPerOp(), bDirect.NsPerOp())
	if err := os.WriteFile(*out, []byte(report), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write report:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %s\n", *out)
	for _, r := range results {
		fmt.Printf("%-32s expressible %3d/100  compile-reject %d  matches %3d/%d  %6.1f µs/compile  %6d ns/eval\n",
			r.Engine.Name(), r.Expressible, r.CompileRejects, r.Matches, r.Expressible, r.CompileMeanUs, r.EvalNsPerOp)
	}
}
