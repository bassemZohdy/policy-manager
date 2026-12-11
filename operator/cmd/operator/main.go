// Command operator is the Kubernetes operator: it brings the Policy
// objects of a cluster into Studio (FR-6.8, ADR-039). It is configured
// from outside like the other components: defaults, then a config file,
// then PM_OPERATOR_* environment variables, then flags. See
// docs/configuration.md and docs/kubernetes.md.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/operator"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "operator:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(config.Operator, config.FromProcess())
	if err != nil {
		return err
	}
	rt, err := operator.New(cfg, operator.Options{})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := rt.Start(ctx); err != nil {
		return err
	}
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go cfg.ReloadLoop(ctx, hup, 5*time.Second, config.FromProcess, rt.Log())
	var failed error
	select {
	case <-ctx.Done():
	case failed = <-rt.Errors():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := rt.Shutdown(sctx); err != nil && failed == nil {
		failed = err
	}
	return failed
}
