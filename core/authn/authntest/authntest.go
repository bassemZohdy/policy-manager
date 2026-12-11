// Package authntest is a token issuer for tests: it serves an OpenID
// Connect discovery document and a key set, and signs tokens.
package authntest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Issuer is a running test issuer.
type Issuer struct {
	URL      string // the issuer identifier, also the base URL
	Audience string

	srv     *httptest.Server
	mu      sync.Mutex
	kid     string
	key     *ecdsa.PrivateKey
	grants  map[string]grant
	fetches atomic.Int64
	down    atomic.Bool
}

// New starts an issuer; Close stops it.
func New(audience string) *Issuer {
	i := &Issuer{Audience: audience}
	i.Rotate("key-1")
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		if i.down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"issuer": i.URL, "jwks_uri": i.URL + "/keys",
			"authorization_endpoint": i.URL + "/authorize", "token_endpoint": i.URL + "/token",
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		i.fetches.Add(1)
		if i.down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		w.Write(i.JWKS())
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		r.ParseForm()
		i.mu.Lock()
		g, ok := i.grants[r.PostForm.Get("code")]
		delete(i.grants, r.PostForm.Get("code")) // a code works once
		i.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("client_id") != i.Audience ||
			r.PostForm.Get("redirect_uri") != g.redirectURI || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id_token": g.token, "token_type": "Bearer"})
	})
	i.srv = httptest.NewServer(mux)
	i.URL = i.srv.URL
	return i
}

type grant struct{ token, challenge, redirectURI string }

// Grant registers an authorization code, as if a user had signed in:
// redeeming it at the token endpoint with the verifier behind the PKCE
// challenge (S256) and the same redirect URI yields the token.
func (i *Issuer) Grant(code, challenge, redirectURI, token string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.grants == nil {
		i.grants = map[string]grant{}
	}
	i.grants[code] = grant{token, challenge, redirectURI}
}

// Close stops the issuer.
func (i *Issuer) Close() { i.srv.Close() }

// SetDown makes the issuer answer 503, or work again.
func (i *Issuer) SetDown(down bool) { i.down.Store(down) }

// Fetches counts downloads of the key set.
func (i *Issuer) Fetches() int { return int(i.fetches.Load()) }

// Rotate replaces the signing key with a new one under this key id.
func (i *Issuer) Rotate(kid string) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	i.mu.Lock()
	i.kid, i.key = kid, key
	i.mu.Unlock()
}

// JWKS is the key set document with the current public key.
func (i *Issuer) JWKS() []byte {
	i.mu.Lock()
	defer i.mu.Unlock()
	raw, err := i.key.PublicKey.Bytes() // 0x04 || X || Y
	if err != nil {
		panic(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	doc, _ := json.Marshal(map[string]any{"keys": []any{map[string]any{
		"kty": "EC", "crv": "P-256", "use": "sig", "alg": "ES256", "kid": i.kid,
		"x": enc(raw[1:33]), "y": enc(raw[33:]),
	}}})
	return doc
}

// Token signs a token for subject that is valid for five minutes. extra
// adds claims or replaces the standard ones (iss, aud, sub, iat, exp).
func (i *Issuer) Token(subject string, extra map[string]any) string {
	now := time.Now()
	claims := jwt.MapClaims{
		"iss": i.URL, "aud": i.Audience, "sub": subject,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
	for k, v := range extra {
		if v == nil {
			delete(claims, k)
			continue
		}
		claims[k] = v
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	t := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	t.Header["kid"] = i.kid
	s, err := t.SignedString(i.key)
	if err != nil {
		panic(err)
	}
	return s
}
