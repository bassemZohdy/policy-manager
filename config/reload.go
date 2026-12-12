package config

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Settings that change in a running process (FR-7.9). An option marked
// x-reloadable in the schema is applied when the configuration is read
// again; every other option keeps the value the process started with, and
// a reload says so for each one that differs.

// File is the config file this configuration was read from, or "".
func (c *Config) File() string { return c.file }

// LogLevel is the log level in effect. Loggers of the process use it as
// their level, so that Reload can change it.
func (c *Config) LogLevel() *slog.LevelVar {
	c.levelOnce.Do(func() {
		c.level = &slog.LevelVar{}
		var l slog.Level
		l.UnmarshalText([]byte(c.String("log.level")))
		c.level.Set(l)
	})
	return c.level
}

type reloadState struct {
	levelOnce sync.Once
	level     *slog.LevelVar
	reloading sync.Mutex
	// loadedStamp identifies the config file as it was when it was read.
	loadedStamp string
}

// fileStamp changes when the file does; "" when it cannot be looked at.
func fileStamp(file string) string {
	info, err := os.Stat(file)
	if err != nil {
		return ""
	}
	return fmt.Sprint(info.ModTime().UnixNano(), " ", info.Size())
}

// Reload reads the configuration again from src and applies what can
// change without a restart. It returns the options that differ from the
// running process and were not applied. A configuration that is not valid
// changes nothing and is the error.
func (c *Config) Reload(src Source, log *slog.Logger) (restartOnly []string, err error) {
	c.reloading.Lock()
	defer c.reloading.Unlock()
	next, err := Load(c.component, src)
	if err != nil {
		log.Error("the configuration was read again and is not valid; nothing changed", "error", err.Error())
		return nil, err
	}
	applied := 0
	for path, o := range c.options {
		was, now := c.values[path], next.values[path]
		if !o.Reloadable {
			if fmt.Sprint(was) != fmt.Sprint(now) {
				restartOnly = append(restartOnly, path)
			}
			continue
		}
		switch strings.TrimPrefix(path, c.component+".") {
		case "log.level":
			var l slog.Level
			l.UnmarshalText([]byte(next.String("log.level")))
			if old := c.LogLevel().Level(); old != l {
				// Logged at the level that is visible both before and
				// after, whichever way the level moved.
				c.LogLevel().Set(slog.LevelDebug)
				log.Info("the log level changed", "option", path, "from", levelName(old), "to", levelName(l))
				c.LogLevel().Set(l)
				applied++
			}
		}
	}
	sort.Strings(restartOnly)
	for _, path := range restartOnly {
		log.Warn("this setting changes only at a restart; the running value is kept", "option", path)
	}
	if applied == 0 && len(restartOnly) == 0 {
		log.Info("the configuration was read again; nothing changed")
	}
	return restartOnly, nil
}

func levelName(l slog.Level) string {
	switch l {
	case slog.LevelDebug:
		return "debug"
	case slog.LevelWarn:
		return "warn"
	case slog.LevelError:
		return "error"
	}
	return "info"
}

// ReloadLoop reloads when a value arrives on signals and when the config
// file changes, until ctx ends. The file is looked at every interval; an
// interval of zero watches no file. src is asked each time, so a reload
// sees the environment and the arguments of the process as they are.
func (c *Config) ReloadLoop(ctx context.Context, signals <-chan os.Signal, interval time.Duration, src func() Source, log *slog.Logger) {
	var tick <-chan time.Time
	stamp := func() string { return fileStamp(c.file) }
	last := ""
	if c.file != "" && interval > 0 {
		t := time.NewTicker(interval)
		defer t.Stop()
		tick = t.C
		last = c.loadedStamp
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-signals:
			log.Info("reloading the configuration", "because", "signal")
			c.Reload(src(), log)
			if tick != nil {
				last = stamp()
			}
		case <-tick:
			// A file that is missing for a moment, as when it is being
			// replaced, is looked at again at the next tick.
			if now := stamp(); now != "" && now != last {
				last = now
				log.Info("reloading the configuration", "because", "the config file changed", "file", c.file)
				c.Reload(src(), log)
			}
		}
	}
}
