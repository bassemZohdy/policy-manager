#!/usr/bin/env bash
# Starts the conformance driver of the Java SDK (sdk/README.md).
set -eu
cd "$(dirname "$0")"
bash build.sh >&2
exec java -cp build/classes:build/test-classes io.github.bassemzohdy.policymanager.ConformanceDriver
