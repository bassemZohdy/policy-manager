package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// SocketPath returns the path of a listen address of the form unix:/path
// (FR-8.12).
func SocketPath(listen string) (string, bool) {
	path, ok := strings.CutPrefix(listen, "unix:")
	return path, ok && strings.HasPrefix(path, "/")
}

// PushURL derives the address of Studio's notification stream from the
// address of its bundle endpoint: .../latest becomes .../events. It
// returns "" when bundleURL does not end in /latest.
func PushURL(bundleURL string) string {
	base, query, _ := strings.Cut(bundleURL, "?")
	head, ok := strings.CutSuffix(base, "/latest")
	if !ok {
		return ""
	}
	if query != "" {
		query = "?" + query
	}
	return head + "/events" + query
}

// DecisionsURL derives the address decision records are shipped to from
// the bundle URL of a Studio: .../v1/bundles/latest becomes
// .../v1/decisions. It returns "" when the URL does not have that form.
func DecisionsURL(bundleURL string) string {
	base, _, _ := strings.Cut(bundleURL, "?")
	head, ok := strings.CutSuffix(base, "/bundles/latest")
	if !ok {
		return ""
	}
	return head + "/decisions"
}

// Listen binds a listen address: host:port over TCP, or unix:/path as a
// Unix domain socket with the given file mode ("0660"). A socket file left
// behind by a process that is gone is replaced; one that still answers is
// an error, as an occupied port would be. The file is removed when the
// listener is closed.
func Listen(address, socketMode string) (net.Listener, error) {
	path, unix := SocketPath(address)
	if !unix {
		return net.Listen("tcp", address)
	}
	mode, err := strconv.ParseUint(socketMode, 8, 32)
	if err != nil {
		return nil, fmt.Errorf("socket mode %q is not an octal file mode", socketMode)
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		conn, derr := net.DialTimeout("unix", path, time.Second)
		if derr == nil {
			conn.Close()
			return nil, fmt.Errorf("%s is in use by another process", path)
		}
		if !errors.Is(derr, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("%s exists and could not be checked: %w", path, derr)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	// The process umask applies until the mode is set just below; with
	// the usual umask only the owner can connect in between.
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, os.FileMode(mode)); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}
