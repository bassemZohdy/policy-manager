package verdict

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
)

// A client that starts a request and never finishes it does not keep its
// connection: without a read timeout, anyone who can reach the port could
// hold connections open at no cost (review finding 4).
func TestStalledRequestIsCutOff(t *testing.T) {
	t.Parallel()
	rt, _, _ := start(t, "PM_VERDICT_INTERFACES_HTTP_REQUEST_TIMEOUT=100ms")
	conn, err := net.Dial("tcp", rt.Addr(InterfaceHTTP))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Complete headers, then one byte of a body that never continues.
	fmt.Fprintf(conn, "POST /v1/decide HTTP/1.1\r\nHost: verdict\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{")
	began := time.Now()
	conn.SetReadDeadline(began.Add(20 * time.Second))
	// Whatever Verdict answers, it must end the connection by itself.
	_, err = bufio.NewReader(conn).Discard(1 << 20)
	if nerr, ok := err.(net.Error); ok && nerr.Timeout() {
		t.Fatal("the stalled connection was still open after 20s")
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("the stalled connection was held for %s", took)
	}
}

// FR-7.9: the runtime logs through the level of the configuration, so a
// reload changes what it logs.
func TestLogLevelFollowsAReload(t *testing.T) {
	rt, _, _ := start(t)
	ctx := context.Background()
	if rt.Log().Enabled(ctx, slog.LevelDebug) {
		t.Fatal("debug is off by default")
	}
	if _, err := rt.cfg.Reload(config.Source{Env: []string{"PM_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest", "PM_VERDICT_LOG_LEVEL=debug"}}, rt.Log()); err != nil {
		t.Fatal(err)
	}
	if !rt.Log().Enabled(ctx, slog.LevelDebug) {
		t.Error("debug is on after the reload")
	}
}
