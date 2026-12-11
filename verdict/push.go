package verdict

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Push states, as reported to Studio and in verdict_bundle_push_connected.
const (
	pushOff int32 = iota
	pushDisconnected
	pushConnected
)

// The headers Verdict describes itself with on a bundle request, for
// Studio's fleet view (FR-2.12, ADR-021; spec/studio-api.openapi.yaml).
const (
	headerInstance = "X-Verdict-Instance"
	headerBundle   = "X-Verdict-Bundle"
	headerStarted  = "X-Verdict-Started"
	headerInterval = "X-Verdict-Interval"
	headerError    = "X-Verdict-Error"
	headerPush     = "X-Verdict-Push"
)

// describe is what this instance reports with a bundle request. Nothing
// about decisions or callers is in it.
func (r *Runtime) describe() map[string]string {
	h := map[string]string{
		headerInstance: r.instance,
		headerStarted:  r.started.UTC().Format(time.RFC3339),
		headerInterval: strconv.Itoa(int(r.syncInterval / time.Second)),
	}
	if b := r.svc.Bundle(); b != nil {
		h[headerBundle] = b.Hash
	}
	r.sync.mu.Lock()
	if e := r.sync.lastError; e != "" {
		// Header values are one line of visible ASCII.
		h[headerError] = strings.Map(func(c rune) rune {
			if c < 0x20 || c > 0x7e {
				return ' '
			}
			return c
		}, e)
		if len(h[headerError]) > 300 {
			h[headerError] = h[headerError][:300]
		}
	}
	r.sync.mu.Unlock()
	switch r.pushState.Load() {
	case pushConnected:
		h[headerPush] = "connected"
	case pushDisconnected:
		h[headerPush] = "disconnected"
	}
	return h
}

func instanceName(configured string) string {
	if configured != "" {
		return configured
	}
	host, _ := os.Hostname()
	clean := strings.Map(func(c rune) rune {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-', c == ':':
			return c
		}
		return '-'
	}, host)
	clean = strings.TrimLeft(clean, "._:-")
	if clean == "" {
		return "verdict"
	}
	if len(clean) > 128 {
		clean = clean[:128]
	}
	return clean
}

// pushLoop keeps the notification stream open (FR-3.4, FR-8.13). The
// stream only says that there is a new bundle; the bundle comes through
// the same pull and the same checks as always. Whatever happens to the
// stream, the poll loop goes on, so a lost stream costs time and nothing
// else.
func (r *Runtime) pushLoop(ctx context.Context) {
	defer close(r.pushDone)
	const maxWait = 30 * time.Second
	wait := time.Second
	failing := false
	for ctx.Err() == nil {
		connected, err := r.listen(ctx)
		r.setPush(pushDisconnected)
		if ctx.Err() != nil {
			return
		}
		if connected {
			wait, failing = time.Second, false
			r.log.Warn("the bundle notification stream ended; polling continues and the stream is opened again", "error", errText(err))
		} else if !failing {
			failing = true
			r.log.Warn("the bundle notification stream cannot be opened; polling continues and the attempt is repeated", "url", r.pushURL, "error", errText(err))
		}
		// Jitter keeps a fleet from reconnecting in step after Studio
		// restarts.
		pause := wait/2 + rand.N(wait/2+1)
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
		if wait *= 2; wait > maxWait {
			wait = maxWait
		}
	}
}

func errText(err error) string {
	if err == nil {
		return "the stream was closed"
	}
	return err.Error()
}

func (r *Runtime) setPush(state int32) {
	r.pushState.Store(state)
	v := 0.0
	if state == pushConnected {
		v = 1
	}
	r.metrics.set("verdict_bundle_push_connected", "", v)
}

// listen opens the stream and reads it until it ends. connected says
// whether the stream was open at all.
func (r *Runtime) listen(ctx context.Context) (connected bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	target := r.pushURL
	if r.environment != "" {
		u, err := url.Parse(target)
		if err != nil {
			return false, err
		}
		q := u.Query()
		q.Set("environment", r.environment)
		u.RawQuery = q.Encode()
		target = u.String()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "text/event-stream")
	if key := r.cfg.String("sync.apiKey"); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := r.pushClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		if strings.Contains(string(body), "ENDPOINT_DISABLED") {
			return false, fmt.Errorf("notification is switched off on the other side (studio.distribution.push.sse.enabled)")
		}
		return false, fmt.Errorf("the notification stream answered %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		return false, fmt.Errorf("the notification stream answered with content type %q, not text/event-stream", ct)
	}
	// A stream that goes quiet, with not even a keep-alive, is a broken
	// connection that nobody reported; it is closed and opened again.
	idle := time.AfterFunc(r.pushIdle, cancel)
	defer idle.Stop()
	r.setPush(pushConnected)
	r.log.Info("listening for bundle notifications", "url", r.pushURL)

	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(make([]byte, 0, 4096), 64<<10)
	event := ""
	for lines.Scan() {
		idle.Reset(r.pushIdle)
		line := lines.Text()
		switch {
		case line == "":
			event = ""
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(line[len("event:"):])
		case strings.HasPrefix(line, "data:") && event == "bundle":
			var msg struct {
				Hash string `json:"hash"`
			}
			if json.Unmarshal([]byte(strings.TrimSpace(line[len("data:"):])), &msg) == nil && msg.Hash != "" {
				r.notified(msg.Hash)
			}
		}
	}
	return true, lines.Err()
}

// notified handles one notification: when it names another bundle than
// the active one, the poll loop is woken. The hash is a hint and nothing
// more; what gets activated is decided by the pull.
func (r *Runtime) notified(hash string) {
	r.metrics.inc("verdict_bundle_push_events_total", "")
	if b := r.svc.Bundle(); b != nil && b.Hash == hash {
		return
	}
	select {
	case r.wake <- struct{}{}:
	default: // a poll is already due
	}
}
