// Command pmdemo loads the demo policies into Studio and tries them on
// Verdict:
//
//	pmdemo seed -studio http://127.0.0.1:8081 -dir deploy/demo/policies
//	pmdemo try  -verdict http://127.0.0.1:8080 -requests deploy/demo/requests.yaml
//
// The Studio token is read from DEMO_STUDIO_TOKEN and the Verdict API key
// from DEMO_VERDICT_API_KEY, so neither appears on a command line. The
// defaults of the options come from DEMO_STUDIO_URL, DEMO_VERDICT_URL and
// DEMO_DIR (the folder holding policies/ and requests.yaml) when set.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bassemZohdy/policy-manager/deploy/demo"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: pmdemo seed|try [options]")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fs := flag.NewFlagSet("pmdemo "+os.Args[1], flag.ExitOnError)
	wait := fs.Duration("wait", 60*time.Second, "how long to wait for the component to be ready")
	c := &demo.Client{HTTP: &http.Client{Timeout: 10 * time.Second}, Out: os.Stdout}
	var err error
	switch os.Args[1] {
	case "seed":
		url := fs.String("studio", envOr("DEMO_STUDIO_URL", "http://127.0.0.1:8081"), "Studio base URL")
		dir := fs.String("dir", filepath.Join(envOr("DEMO_DIR", "deploy/demo"), "policies"), "directory of policy files")
		fs.Parse(os.Args[2:])
		c.Wait = *wait
		_, err = c.Seed(ctx, *url, os.Getenv("DEMO_STUDIO_TOKEN"), *dir)
	case "try":
		url := fs.String("verdict", envOr("DEMO_VERDICT_URL", "http://127.0.0.1:8080"), "Verdict base URL")
		file := fs.String("requests", filepath.Join(envOr("DEMO_DIR", "deploy/demo"), "requests.yaml"), "requests file")
		fs.Parse(os.Args[2:])
		c.Wait = *wait
		var reqs []demo.Request
		if reqs, err = demo.LoadRequests(*file); err == nil {
			var failed int
			if failed, err = c.Try(ctx, *url, os.Getenv("DEMO_VERDICT_API_KEY"), reqs); err == nil && failed > 0 {
				os.Exit(1)
			}
		}
	default:
		fmt.Fprintf(os.Stderr, "pmdemo: unknown command %q (use seed or try)\n", os.Args[1])
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "pmdemo:", err)
		os.Exit(1)
	}
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
