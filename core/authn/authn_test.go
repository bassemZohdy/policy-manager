package authn_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/bassemZohdy/policy-manager/core/authn"
	"github.com/bassemZohdy/policy-manager/core/authn/authntest"
)

func verifier(t *testing.T, iss *authntest.Issuer, mod func(*authn.Config)) *authn.Verifier {
	t.Helper()
	cfg := authn.Config{Issuer: iss.URL, Audience: iss.Audience, MinRefresh: time.Millisecond}
	if mod != nil {
		mod(&cfg)
	}
	v, err := authn.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestVerify(t *testing.T) {
	iss := authntest.New("verdict")
	defer iss.Close()
	other := authntest.New("verdict")
	defer other.Close()
	v := verifier(t, iss, nil)
	ctx := context.Background()

	claims, err := v.Verify(ctx, iss.Token("svc-a", map[string]any{"roles": []any{"author", "viewer"}, "realm": map[string]any{"roles": "admin publisher"}}))
	if err != nil {
		t.Fatal(err)
	}
	if claims.Subject() != "svc-a" {
		t.Errorf("subject = %q", claims.Subject())
	}
	if got := strings.Join(claims.Strings("roles"), ","); got != "author,viewer" {
		t.Errorf("roles = %q", got)
	}
	if got := strings.Join(claims.Strings("realm.roles"), ","); got != "admin,publisher" {
		t.Errorf("nested roles = %q", got)
	}

	past := time.Now().Add(-time.Hour).Unix()
	future := time.Now().Add(time.Hour).Unix()
	hs := func() string {
		// A token "signed" with a shared secret: the public key as HMAC
		// key is the classic confusion attack.
		s, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iss": iss.URL, "aud": "verdict", "sub": "x", "exp": future}).SignedString(iss.JWKS())
		return s
	}()
	none := func() string {
		s, _ := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{"iss": iss.URL, "aud": "verdict", "sub": "x", "exp": future}).SignedString(jwt.UnsafeAllowNoneSignatureType)
		return s
	}()
	good := iss.Token("svc-a", nil)
	tampered := func() string {
		parts := strings.Split(good, ".")
		payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
		payload = []byte(strings.Replace(string(payload), "svc-a", "admin", 1))
		return parts[0] + "." + base64.RawURLEncoding.EncodeToString(payload) + "." + parts[2]
	}()
	for name, tc := range map[string]struct{ token, want string }{
		"expired":        {iss.Token("a", map[string]any{"exp": past}), "expired"},
		"no expiry":      {iss.Token("a", map[string]any{"exp": nil}), "required claim"},
		"not yet valid":  {iss.Token("a", map[string]any{"nbf": future}), "not valid yet"},
		"other audience": {iss.Token("a", map[string]any{"aud": "studio"}), "another audience"},
		"no audience":    {iss.Token("a", map[string]any{"aud": nil}), "required claim"},
		"other issuer":   {iss.Token("a", map[string]any{"iss": "https://elsewhere.example"}), "another issuer"},
		"foreign key":    {other.Token("a", map[string]any{"iss": iss.URL}), "signature"},
		"shared secret":  {hs, "signature"},
		"unsigned":       {none, "signature"},
		"tampered":       {tampered, "signature"},
		"not a token":    {"abc", "well-formed"},
		"empty":          {"", "well-formed"},
	} {
		if _, err := v.Verify(ctx, tc.token); err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q does not mention %q", name, err, tc.want)
		}
	}

	// An audience list is accepted when it contains ours.
	if _, err := v.Verify(ctx, iss.Token("a", map[string]any{"aud": []any{"other", "verdict"}})); err != nil {
		t.Errorf("audience list: %v", err)
	}
}

func TestKeyRotationAndRefreshLimit(t *testing.T) {
	iss := authntest.New("verdict")
	defer iss.Close()
	now := time.Now()
	v := verifier(t, iss, func(c *authn.Config) {
		c.MinRefresh = time.Minute
		c.Now = func() time.Time { return now }
	})
	ctx := context.Background()
	if _, err := v.Verify(ctx, iss.Token("a", nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(ctx, iss.Token("a", nil)); err != nil {
		t.Fatal(err)
	}
	if iss.Fetches() != 1 {
		t.Fatalf("the key set is cached: %d downloads", iss.Fetches())
	}
	old := iss.Token("a", nil)
	iss.Rotate("key-2")
	// Within the refresh limit the new key is unknown and nothing is
	// downloaded, however many tokens ask.
	for range 5 {
		if _, err := v.Verify(ctx, iss.Token("a", nil)); err == nil {
			t.Fatal("a token with an unknown key was accepted")
		}
	}
	if iss.Fetches() != 1 {
		t.Fatalf("unknown key ids must not flood the issuer: %d downloads", iss.Fetches())
	}
	now = now.Add(2 * time.Minute)
	if _, err := v.Verify(ctx, iss.Token("a", nil)); err != nil {
		t.Fatalf("after the refresh limit the rotated key is picked up: %v", err)
	}
	if _, err := v.Verify(ctx, old); err == nil {
		t.Error("a token signed with the withdrawn key was accepted")
	}
}

func TestIssuerDown(t *testing.T) {
	iss := authntest.New("verdict")
	defer iss.Close()
	iss.SetDown(true)
	v := verifier(t, iss, nil)
	ctx := context.Background()
	_, err := v.Verify(ctx, iss.Token("a", nil))
	if !errors.Is(err, authn.ErrKeysUnavailable) {
		t.Fatalf("want ErrKeysUnavailable, got %v", err)
	}
	iss.SetDown(false)
	time.Sleep(5 * time.Millisecond)
	if _, err := v.Verify(ctx, iss.Token("a", nil)); err != nil {
		t.Fatalf("the verifier recovers when the issuer is back: %v", err)
	}
	// Once keys are known, an outage does not stop verification.
	iss.SetDown(true)
	if _, err := v.Verify(ctx, iss.Token("a", nil)); err != nil {
		t.Fatalf("known keys keep working during an outage: %v", err)
	}
}

func TestJWKSFileAndURL(t *testing.T) {
	iss := authntest.New("verdict")
	defer iss.Close()
	file := filepath.Join(t.TempDir(), "jwks.json")
	if err := os.WriteFile(file, iss.JWKS(), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	v := verifier(t, iss, func(c *authn.Config) { c.JWKSFile = file })
	if _, err := v.Verify(ctx, iss.Token("a", nil)); err != nil {
		t.Fatal(err)
	}
	if iss.Fetches() != 0 {
		t.Error("keys from a file need no network")
	}
	v = verifier(t, iss, func(c *authn.Config) { c.JWKSURL = iss.URL + "/keys" })
	if _, err := v.Verify(ctx, iss.Token("a", nil)); err != nil {
		t.Fatal(err)
	}
	// A discovery document that names another issuer is refused.
	v = verifier(t, iss, func(c *authn.Config) { c.Issuer = iss.URL + "/" })
	if _, err := v.Verify(ctx, iss.Token("a", map[string]any{"iss": iss.URL + "/"})); !errors.Is(err, authn.ErrKeysUnavailable) {
		t.Errorf("issuer mismatch in discovery: %v", err)
	}

	for name, doc := range map[string]string{
		"missing":     "",
		"not json":    "{",
		"no keys":     `{"keys":[]}`,
		"private key": privateJWKS(t),
	} {
		bad := filepath.Join(t.TempDir(), "bad.json")
		if doc != "" || name != "missing" {
			os.WriteFile(bad, []byte(doc), 0o600)
		}
		if _, err := authn.New(authn.Config{Issuer: "i", Audience: "a", JWKSFile: bad}); err == nil {
			t.Errorf("%s: a bad key file must stop startup", name)
		}
	}
	if _, err := authn.New(authn.Config{Audience: "a"}); err == nil {
		t.Error("issuer is required")
	}
	if _, err := authn.New(authn.Config{Issuer: "i"}); err == nil {
		t.Error("audience is required")
	}
}

func privateJWKS(t *testing.T) string {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := key.PublicKey.Bytes()
	priv, _ := key.Bytes()
	enc := base64.RawURLEncoding.EncodeToString
	doc, _ := json.Marshal(map[string]any{"keys": []any{map[string]any{"kty": "EC", "crv": "P-256", "kid": "k", "x": enc(pub[1:33]), "y": enc(pub[33:]), "d": enc(priv)}}})
	return string(doc)
}
