// Command mirror is the bundle mirror: it serves the bundle endpoint of
// an upstream Studio to the runtimes of a region (FR-3.7, ADR-036). It is
// configured from outside like the other components: defaults, then a
// config file, then PM_MIRROR_* environment variables, then flags. See
// docs/configuration.md and docs/mirror.md.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/mirror"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mirror:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(config.Mirror, config.FromProcess())
	if err != nil {
		return err
	}
	rt, err := mirror.New(cfg, mirror.Options{})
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
