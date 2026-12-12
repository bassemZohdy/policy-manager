#!/usr/bin/env bash
# Backlog lint + tests. Single entrypoint for CI and local runs (TASK-002.1).
# Runs: backlog lint, Go unit tests, the SDKs' own tests, spec/config parse validation.
set -eu
cd "$(dirname "$0")/.."
bash .todo/todo-lint.sh TODO.md CHANGELOG.md
go test ./...
bash sdk/check.sh
bash spec/validate.sh
