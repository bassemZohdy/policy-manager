// Command configdoc regenerates docs/configuration.md from the
// configuration schema. Run it from the repository root:
//
//	go run ./config/cmd/configdoc
package main

import (
	"fmt"
	"os"

	"github.com/bassemZohdy/policy-manager/config"
)

func main() {
	out := "docs/configuration.md"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	doc, err := config.Reference()
	if err == nil {
		err = os.WriteFile(out, []byte(doc), 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
