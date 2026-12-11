#!/usr/bin/env bash
# The SDKs' own tests. The conformance harness (sdk/harness_test.go) runs
# with the Go tests of the main module; this script runs what belongs to
# each SDK. An SDK whose toolchain is not installed is skipped with a
# line that says so, unless PM_SDK_REQUIRE names it (or is "all").
set -eu
cd "$(dirname "$0")"

required() {
  case ",${PM_SDK_REQUIRE:-}," in *",$1,"* | ",all,") return 0 ;; esac
  return 1
}
have() {
  if command -v "$2" >/dev/null 2>&1; then return 0; fi
  if required "$1"; then
    echo "sdk: $2 is not installed and the $1 SDK must be tested (PM_SDK_REQUIRE)" >&2
    exit 1
  fi
  echo "sdk: $2 is not installed: the $1 SDK is NOT tested"
  return 1
}

if have go go; then
  (cd go && test -z "$(gofmt -l .)" && go vet ./... && go test ./...)
fi
if have python python3; then
  (cd python && python3 -m unittest discover -s tests -q)
fi
echo "sdk checks passed"
