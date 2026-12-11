package config

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func reloadable(t *testing.T, content string) (*Config, string, *slog.Logger, *syncBuffer) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(Verdict, Source{File: file})
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuffer{}
	return cfg, file, slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: cfg.LogLevel()})), out
}

func reloadFile(interval, level string) string {
	return strings.NewReplacer("%i", interval, "%l", level).Replace("verdict:\n  sync: { url: \"http://studio/v1/bundles/latest\", interval: %i }\n  log: { level: %l }\n")
}

// FR-7.9: the log level changes in a running process, the change is
// logged, and a setting that cannot change says so.
func TestReload(t *testing.T) {
	cfg, file, log, out := reloadable(t, reloadFile("10s", "warn"))
	if cfg.File() != file {
		t.Errorf("file: %q", cfg.File())
	}
	log.Info("hidden")
	if out.String() != "" {
		t.Fatalf("info is not logged at warn: %s", out)
	}

	os.WriteFile(file, []byte(reloadFile("10s", "debug")), 0o600)
	restart, err := cfg.Reload(Source{File: file}, log)
	if err != nil || len(restart) != 0 {
		t.Fatalf("reload: %v %v", restart, err)
	}
	log.Debug("now visible")
	if s := out.String(); !strings.Contains(s, `the log level changed`) || !strings.Contains(s, "from=warn to=debug") || !strings.Contains(s, "option=verdict.log.level") || !strings.Contains(s, "now visible") {
		t.Errorf("the level changed and the change is logged: %s", s)
	}

	// From one quiet level to another the change is still logged.
	os.WriteFile(file, []byte(reloadFile("10s", "error")), 0o600)
	cfg.Reload(Source{File: file}, log)
	log.Warn("hidden again")
	if s := out.String(); !strings.Contains(s, "from=debug to=error") || strings.Contains(s, "hidden again") {
		t.Errorf("to error: %s", s)
	}
	os.WriteFile(file, []byte(reloadFile("10s", "warn")), 0o600)
	cfg.Reload(Source{File: file}, log)
	if s := out.String(); !strings.Contains(s, "from=error to=warn") {
		t.Errorf("from error to warn: %s", s)
	}

	// A setting that cannot change at run time says so and keeps its value.
	os.WriteFile(file, []byte(reloadFile("99s", "warn")), 0o600)
	restart, err = cfg.Reload(Source{File: file}, log)
	if err != nil || len(restart) != 1 || restart[0] != "verdict.sync.interval" {
		t.Errorf("restart only: %v %v", restart, err)
	}
	if s := out.String(); !strings.Contains(s, "this setting changes only at a restart") || !strings.Contains(s, "option=verdict.sync.interval") {
		t.Errorf("it is logged: %s", s)
	}
	if cfg.Duration("sync.interval") != 10*time.Second {
		t.Errorf("the running value is kept: %v", cfg.Duration("sync.interval"))
	}

	// A configuration that is not valid changes nothing.
	os.WriteFile(file, []byte(reloadFile("10s", "loud")), 0o600)
	if _, err := cfg.Reload(Source{File: file}, log); err == nil || !strings.Contains(out.String(), "is not valid; nothing changed") {
		t.Errorf("an invalid file: %v %s", err, out)
	}
	if cfg.LogLevel().Level() != slog.LevelWarn {
		t.Errorf("the level stays: %v", cfg.LogLevel().Level())
	}

	// The environment wins over the file on a reload as it does at startup.
	os.WriteFile(file, []byte(reloadFile("10s", "warn")), 0o600)
	cfg.Reload(Source{File: file, Env: []string{"PM_VERDICT_LOG_LEVEL=info"}}, log)
	if cfg.LogLevel().Level() != slog.LevelInfo {
		t.Errorf("from the environment: %v", cfg.LogLevel().Level())
	}
}

func TestReloadLoop(t *testing.T) {
	cfg, file, log, out := reloadable(t, reloadFile("10s", "info"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	signals := make(chan os.Signal, 1)
	done := make(chan struct{})
	go func() {
		cfg.ReloadLoop(ctx, signals, 10*time.Millisecond, func() Source { return Source{File: file} }, log)
		close(done)
	}()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; i < 500; i++ {
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s: %s", what, out)
	}

	// A change of the file is picked up.
	os.WriteFile(file, []byte(reloadFile("10s", "debug")), 0o600)
	wait("the file changed", func() bool { return cfg.LogLevel().Level() == slog.LevelDebug })
	if !strings.Contains(out.String(), "the config file changed") {
		t.Errorf("why it reloaded: %s", out)
	}
	// A signal reloads without a change, and says that nothing changed.
	signals <- os.Interrupt
	wait("the signal", func() bool { return strings.Contains(out.String(), "nothing changed") })
	// A file that is not there for a moment is not an error.
	os.Remove(file)
	time.Sleep(50 * time.Millisecond)
	if strings.Contains(out.String(), "not valid") {
		t.Errorf("a missing file is looked at again later: %s", out)
	}
	os.WriteFile(file, []byte(reloadFile("10s", "error")), 0o600)
	wait("the file is back", func() bool { return cfg.LogLevel().Level() == slog.LevelError })
	cancel()
	<-done
}
