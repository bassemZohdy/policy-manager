package config

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListenOnUnixSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "verdict.sock")
	l, err := Listen("unix:"+path, "0600")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("the socket file: %v %v", info, err)
	}
	// A socket that answers is in use, as an occupied port would be.
	if _, err := Listen("unix:"+path, "0600"); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Errorf("a second listener on the same socket: %v", err)
	}
	l.Close()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("closing the listener removes the socket file: %v", err)
	}

	// A socket file left behind by a process that is gone is replaced.
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()
	l, err = Listen("unix:"+path, "0660")
	if err != nil {
		t.Fatalf("a stale socket file: %v", err)
	}
	l.Close()

	// Anything else at that path is left alone.
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen("unix:"+path, "0660"); err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Errorf("a regular file at the socket path: %v", err)
	}
}

func TestSocketAddressesInConfiguration(t *testing.T) {
	base := "PM_VERDICT_SYNC_URL=http://studio:8081/v1/bundles/latest"
	// A socket needs no acknowledgment with mode none: it is not
	// reachable from the network.
	cfg, err := Load(Verdict, Source{Env: []string{base, "PM_VERDICT_INTERFACES_HTTP_LISTEN=unix:/run/verdict/http.sock"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.String("interfaces.socketMode"); got != "0660" {
		t.Errorf("socketMode default: %q", got)
	}
	_, err = Load(Verdict, Source{Env: []string{base, "PM_VERDICT_INTERFACES_GRPC_ENABLED=true",
		"PM_VERDICT_INTERFACES_HTTP_LISTEN=unix:/run/verdict/v.sock", "PM_VERDICT_INTERFACES_GRPC_LISTEN=unix:/run/verdict/v.sock"}})
	if err == nil || !strings.Contains(err.Error(), "both listen on unix:/run/verdict/v.sock") {
		t.Errorf("two interfaces on one socket: %v", err)
	}
	if _, err = Load(Verdict, Source{Env: []string{base, "PM_VERDICT_INTERFACES_HTTP_LISTEN=unix:relative.sock"}}); err == nil {
		t.Error("a relative socket path must be refused")
	}
	for in, want := range map[string]string{
		"http://studio:8081/v1/bundles/latest":                 "http://studio:8081/v1/bundles/events",
		"https://studio/v1/bundles/latest?environment=staging": "https://studio/v1/bundles/events?environment=staging",
		"http://other/current":                                 "",
	} {
		if got := PushURL(in); got != want {
			t.Errorf("PushURL(%q) = %q, want %q", in, got, want)
		}
	}
}
