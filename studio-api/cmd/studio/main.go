// Command studio is the control plane: the management API, the web UI and
// the bundle endpoint. It is configured entirely from outside: defaults,
// then a config file, then PM_STUDIO_* environment variables, then flags
// (ADR-007). See docs/configuration.md.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	studio "github.com/bassemZohdy/policy-manager/studio-api"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "studio:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load("studio", config.FromProcess())
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	rt, err := studio.New(ctx, cfg, studio.Options{UIFiles: studio.BuiltInUI()})
	if err != nil {
		return err
	}
	if err := rt.Start(); err != nil {
		return err
	}
	// The log level follows the configuration without a restart: on
	// SIGHUP, and when the config file changes (FR-7.9).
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
