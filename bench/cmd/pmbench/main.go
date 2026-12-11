// Command pmbench runs the benchmark of README section 5.10 and prints the
// measured tables as Markdown:
//
//	go run ./bench/cmd/pmbench -duration 10s -hardware "4 vCPU, 16 GB" > tables.md
//
// It exits with status 1 when a target is missed, after printing the tables.
package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/bassemZohdy/policy-manager/bench"
)

func main() {
	sizes := flag.String("rules", "10,100,1000", "rules per policy, comma separated")
	duration := flag.Duration("duration", 10*time.Second, "measured time per case")
	warmup := flag.Duration("warmup", 2*time.Second, "warm-up time per case")
	callers := flag.Int("callers", 32, "concurrent callers in the load runs")
	reload := flag.Duration("reload", 500*time.Millisecond, "bundle reload period in the load runs")
	profiles := flag.String("profiles", "", "directory for CPU profiles of cases that miss a p99 target")
	hardware := flag.String("hardware", "Hardware not named", "one line naming the machine")
	flag.Parse()
	o := bench.Options{Duration: *duration, Warmup: *warmup, Concurrency: *callers, Reload: *reload, ProfileDir: *profiles, Progress: os.Stderr}
	for _, s := range strings.Split(*sizes, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n < 1 {
			fmt.Fprintf(os.Stderr, "pmbench: -rules: %q is not a positive number\n", s)
			os.Exit(2)
		}
		o.Sizes = append(o.Sizes, n)
	}
	rep, err := bench.Run(o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pmbench:", err)
		os.Exit(2)
	}
	fmt.Print(rep.Markdown(*hardware))
	if misses := rep.Misses(); len(misses) > 0 {
		fmt.Fprintln(os.Stderr, "targets missed:")
		for _, m := range misses {
			fmt.Fprintln(os.Stderr, "  "+m)
		}
		os.Exit(1)
	}
}
