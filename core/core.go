// Package core is the shared evaluation library placeholder, per ADR-002
// (control plane / data plane separation) and ADR-008 (Go stack for Core,
// Verdict and Studio API). The real evaluation core — loader/validator,
// compile-once conditions, rule evaluation, combinators, output contract —
// is FEAT-004.1. Only scaffolding lives here so the test harness in
// TASK-002.1 has something real to run.
package core

// Version is placeholder scaffolding added by TASK-002.1. It returns a
// constant development version and defines no evaluation API; replace it
// when FEAT-004.1 lands.
func Version() string {
	return "0.0.0-dev"
}