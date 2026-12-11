// Command pm is the Policy Manager command line: validate, test, diff and
// publish policy files, for use in CI (FR-6.1). See cli/README.md.
package main

import (
	"os"

	"github.com/bassemZohdy/policy-manager/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}
