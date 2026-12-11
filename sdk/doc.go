// Package sdk holds the conformance harness of the client SDKs (FR-6.6,
// ADR-037). The SDKs themselves are in the directories next to this file,
// one per language, and none of them is part of this Go package: sdk/go
// is a module of its own, without dependencies.
//
// The harness is the test of this package. It starts a Verdict, and runs
// the policy conformance vectors of /spec through every SDK: each SDK has
// a small driver program that reads requests from the harness, sends them
// with the SDK, and writes back what the SDK returned. README.md describes
// the protocol and how to add an SDK.
package sdk
