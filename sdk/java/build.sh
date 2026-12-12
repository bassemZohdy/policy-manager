#!/usr/bin/env bash
# Compiles the SDK and its test programs with nothing but a JDK, into
# build/. Used by the checks and by the conformance driver; Maven
# (pom.xml) is for packaging.
set -eu
cd "$(dirname "$0")"
rm -rf build
javac --release 11 -Xlint:all -Werror -d build/classes $(find src/main -name '*.java')
javac --release 11 -Xlint:all -Werror -cp build/classes -d build/test-classes $(find src/test -name '*.java')
