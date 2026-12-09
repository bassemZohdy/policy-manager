package core

import "testing"

// TestVersionNonEmpty is the harness smoke test for TASK-002.1: it proves
// `go test ./...` executes at least one real test in the root module.
func TestVersionNonEmpty(t *testing.T) {
	if v := Version(); v == "" {
		t.Fatal("Version() returned an empty string")
	}
}