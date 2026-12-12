package authn_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/core/authn"
	"github.com/bassemZohdy/policy-manager/core/authn/authntest"
)

type gate struct {
	open    chan struct{}
	entered chan struct{}
	armed   bool
}

func (g *gate) RoundTrip(r *http.Request) (*http.Response, error) {
	if g.armed {
		select {
		case g.entered <- struct{}{}:
		default:
		}
		select {
		case <-g.open:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return http.DefaultTransport.RoundTrip(r)
}

// Anyone can send a token with an invented key id, which makes the
// verifier ask the issuer for its keys. While a slow issuer answers, the
// tokens whose key is already known are still verified (review finding 10).
func TestSlowIssuerDoesNotHoldUpKnownKeys(t *testing.T) {
	iss := authntest.New("verdict")
	defer iss.Close()
	g := &gate{open: make(chan struct{}), entered: make(chan struct{}, 1)}
	now := time.Now()
	v := verifier(t, iss, func(c *authn.Config) {
		c.Client = &http.Client{Transport: g}
		c.MinRefresh = time.Minute
		c.Now = func() time.Time { return now }
	})
	ctx := context.Background()
	good := iss.Token("a", nil)
	if _, err := v.Verify(ctx, good); err != nil {
		t.Fatal(err)
	}
	other := authntest.New("verdict") // signs with a key the verifier has never seen
	defer other.Close()
	other.Rotate("invented-key")
	forged := other.Token("a", nil)

	now = now.Add(2 * time.Minute) // past MinRefresh, so the unknown key id starts a download
	g.armed = true
	waiting := make(chan error, 2)
	for range 2 {
		go func() { _, err := v.Verify(ctx, forged); waiting <- err }()
	}
	<-g.entered // the download is in progress and will not finish until the gate opens

	done := make(chan error, 1)
	go func() { _, err := v.Verify(ctx, good); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("a token with a known key during the download: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a token with a known key waited for the issuer")
	}
	close(g.open)
	for range 2 {
		if err := <-waiting; err == nil {
			t.Error("a token with an invented key was accepted")
		}
	}
	if n := iss.Fetches(); n != 2 {
		t.Errorf("both waiting tokens share one download: %d downloads in all, want 2", n)
	}
}
