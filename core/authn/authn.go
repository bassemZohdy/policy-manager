// Package authn verifies the JSON Web Tokens that Verdict's decision
// interfaces (FR-8.6) and the Studio API (FR-2.14) accept as credentials
// (ADR-019). Signature checking is the work of github.com/golang-jwt/jwt;
// this package finds the issuer's keys and fixes what a token must carry.
package authn

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Algorithms are the signature algorithms accepted. All are asymmetric:
// a shared-secret algorithm would let anyone who can verify a token also
// make one, and "none" is no signature at all.
var Algorithms = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "EdDSA"}

// Leeway is the clock difference tolerated when checking exp and nbf.
const Leeway = 30 * time.Second

const maxDocumentBytes = 1 << 20

// Config says whose tokens are accepted.
type Config struct {
	Issuer   string // required: the exact value of the iss claim
	Audience string // required: one of the values of the aud claim
	// Where the issuer's public keys come from, first match wins: JWKSFile
	// (a JWKS document on disk, read once), JWKSURL, or the jwks_uri of
	// the OpenID Connect discovery document at Issuer.
	JWKSFile string
	JWKSURL  string

	Client *http.Client     // nil: a client with a 10 s timeout
	Now    func() time.Time // nil: time.Now
	// MinRefresh is the shortest time between two key downloads, so that
	// tokens with made-up key ids cannot make Verdict or Studio flood the
	// issuer. Zero means one minute.
	MinRefresh time.Duration
}

// Claims are the verified claims of a token.
type Claims map[string]any

// Subject is the sub claim.
func (c Claims) Subject() string { s, _ := c["sub"].(string); return s }

// Expiry is the exp claim, or the zero time.
func (c Claims) Expiry() time.Time {
	t, err := jwt.MapClaims(c).GetExpirationTime()
	if err != nil || t == nil {
		return time.Time{}
	}
	return t.Time
}

// String reads a string claim by a dotted path, for example
// "preferred_username" or "realm_access.name".
func (c Claims) String(path string) string { s, _ := c.at(path).(string); return s }

// Strings reads a claim that lists values, by a dotted path: a JSON array
// of strings, or one string with the values separated by spaces or commas.
func (c Claims) Strings(path string) []string {
	switch v := c.at(path).(type) {
	case []any:
		var out []string
		for _, e := range v {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		return strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == ',' })
	}
	return nil
}

func (c Claims) at(path string) any {
	// A claim name may itself contain dots (namespaced claims such as
	// "https://example.com/roles"), so the whole path is tried first.
	if v, ok := c[path]; ok {
		return v
	}
	var cur any = map[string]any(c)
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[part]
	}
	return cur
}

// Verifier checks tokens of one issuer. It is safe for concurrent use.
type Verifier struct {
	cfg    Config
	parser *jwt.Parser
	static bool // keys came from a file and are never refreshed

	mu        sync.Mutex
	keys      map[string]any // key id -> public key
	jwksURL   string
	lastFetch time.Time
	lastErr   error
	inflight  chan struct{} // closed when the download in progress ends
}

// ErrKeysUnavailable wraps a failure to get the issuer's keys, as opposed
// to a token that is wrong.
var ErrKeysUnavailable = errors.New("the issuer's signing keys are not available")

// New prepares a verifier. Keys in a file are read now, so a bad file
// stops startup; keys behind a URL are fetched at the first token, so an
// issuer that is down does not.
func New(cfg Config) (*Verifier, error) {
	if cfg.Issuer == "" {
		return nil, errors.New("issuer is required")
	}
	if cfg.Audience == "" {
		return nil, errors.New("audience is required")
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 10 * time.Second}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.MinRefresh == 0 {
		cfg.MinRefresh = time.Minute
	}
	v := &Verifier{cfg: cfg, jwksURL: cfg.JWKSURL}
	v.parser = jwt.NewParser(
		jwt.WithValidMethods(Algorithms),
		jwt.WithIssuer(cfg.Issuer),
		jwt.WithAudience(cfg.Audience),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(Leeway),
		jwt.WithTimeFunc(func() time.Time { return v.cfg.Now() }),
	)
	if cfg.JWKSFile != "" {
		raw, err := os.ReadFile(cfg.JWKSFile)
		if err != nil {
			return nil, fmt.Errorf("jwksFile: %w", err)
		}
		keys, err := ParseJWKS(raw)
		if err != nil {
			return nil, fmt.Errorf("jwksFile: %w", err)
		}
		if len(keys) == 0 {
			return nil, errors.New("jwksFile: the document holds no usable signing key")
		}
		v.keys, v.static = keys, true
	}
	return v, nil
}

// Source says where the keys come from, for the startup log.
func (v *Verifier) Source() string {
	switch {
	case v.static:
		return "file " + v.cfg.JWKSFile
	case v.cfg.JWKSURL != "":
		return v.cfg.JWKSURL
	}
	return "discovery at " + discoveryURL(v.cfg.Issuer)
}

// Verify checks the signature, the issuer, the audience and the validity
// period of a token and returns its claims. The error says what was wrong
// in terms safe to show the caller.
func (v *Verifier) Verify(ctx context.Context, token string) (Claims, error) {
	claims := jwt.MapClaims{}
	_, err := v.parser.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return v.key(ctx, kid, t.Method.Alg())
	})
	if err != nil {
		if errors.Is(err, ErrKeysUnavailable) {
			return nil, err
		}
		return nil, errors.New(reason(err))
	}
	return Claims(claims), nil
}

func reason(err error) string {
	switch {
	case errors.Is(err, jwt.ErrTokenMalformed):
		return "the token is not a well-formed JWT"
	case errors.Is(err, jwt.ErrTokenExpired):
		return "the token has expired"
	case errors.Is(err, jwt.ErrTokenNotValidYet):
		return "the token is not valid yet"
	case errors.Is(err, jwt.ErrTokenInvalidIssuer):
		return "the token is from another issuer"
	case errors.Is(err, jwt.ErrTokenInvalidAudience):
		return "the token is for another audience"
	case errors.Is(err, jwt.ErrTokenRequiredClaimMissing):
		return "the token lacks a required claim (exp, aud or iss)"
	case errors.Is(err, errUnknownKey):
		return "the token is signed with a key the issuer does not publish"
	case errors.Is(err, jwt.ErrTokenSignatureInvalid):
		return "the token's signature is not valid or its algorithm is not accepted"
	}
	return "the token is not valid"
}

var errUnknownKey = errors.New("unknown key")

// key finds the public key for a key id. An unknown id triggers one
// download of the key set, at most every MinRefresh: that is how a key
// rotation at the issuer is picked up.
//
// The download runs without the lock, so a slow issuer delays only the
// tokens whose key is not known yet: anyone can send a token with an
// invented key id, and that must not hold up the callers with a good one.
func (v *Verifier) key(ctx context.Context, kid, alg string) (any, error) {
	for {
		v.mu.Lock()
		if k := v.pick(kid, alg); k != nil {
			v.mu.Unlock()
			return k, nil
		}
		if v.static {
			v.mu.Unlock()
			return nil, errUnknownKey
		}
		if wait := v.inflight; wait != nil {
			v.mu.Unlock()
			select {
			case <-wait:
				continue // look again with what the download brought
			case <-ctx.Done():
				return nil, fmt.Errorf("%w: %v", ErrKeysUnavailable, ctx.Err())
			}
		}
		now := v.cfg.Now()
		if !v.lastFetch.IsZero() && now.Sub(v.lastFetch) < v.cfg.MinRefresh {
			defer v.mu.Unlock()
			if v.keys == nil && v.lastErr != nil {
				return nil, fmt.Errorf("%w: %v", ErrKeysUnavailable, v.lastErr)
			}
			return nil, errUnknownKey
		}
		v.lastFetch = now
		done := make(chan struct{})
		v.inflight = done
		v.mu.Unlock()

		keys, err := v.fetch(ctx) // only one download runs at a time
		v.mu.Lock()
		v.inflight = nil
		close(done)
		v.lastErr = err
		if err == nil {
			v.keys = keys
		}
		known := v.keys != nil
		v.mu.Unlock()
		if err != nil {
			if !known {
				return nil, fmt.Errorf("%w: %v", ErrKeysUnavailable, err)
			}
			return nil, errUnknownKey // keep serving with the keys already known
		}
	}
}

// pick returns the key with this id. A token without a key id is matched
// only when the issuer publishes exactly one key of a fitting type.
func (v *Verifier) pick(kid, alg string) any {
	if kid != "" {
		if k, ok := v.keys[kid]; ok && fits(k, alg) {
			return k
		}
		return nil
	}
	var found any
	for _, k := range v.keys {
		if fits(k, alg) {
			if found != nil {
				return nil
			}
			found = k
		}
	}
	return found
}

func fits(key any, alg string) bool {
	switch key.(type) {
	case *rsa.PublicKey:
		return strings.HasPrefix(alg, "RS") || strings.HasPrefix(alg, "PS")
	case *ecdsa.PublicKey:
		return strings.HasPrefix(alg, "ES")
	case ed25519.PublicKey:
		return alg == "EdDSA"
	}
	return false
}

func discoveryURL(issuer string) string {
	return strings.TrimSuffix(issuer, "/") + "/.well-known/openid-configuration"
}

func (v *Verifier) fetch(ctx context.Context) (map[string]any, error) {
	if v.jwksURL == "" {
		raw, err := v.get(ctx, discoveryURL(v.cfg.Issuer))
		if err != nil {
			return nil, err
		}
		var doc struct {
			Issuer  string `json:"issuer"`
			JWKSURI string `json:"jwks_uri"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("the discovery document is not JSON: %v", err)
		}
		if doc.Issuer != v.cfg.Issuer {
			return nil, fmt.Errorf("the discovery document names issuer %q, expected %q", doc.Issuer, v.cfg.Issuer)
		}
		if doc.JWKSURI == "" {
			return nil, errors.New("the discovery document has no jwks_uri")
		}
		v.jwksURL = doc.JWKSURI
	}
	raw, err := v.get(ctx, v.jwksURL)
	if err != nil {
		return nil, err
	}
	keys, err := ParseJWKS(raw)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, errors.New("the key set holds no usable signing key")
	}
	return keys, nil
}

func (v *Verifier) get(ctx context.Context, url string) ([]byte, error) {
	// The download must not die with the request that happened to need
	// it, and must not outlive the client's timeout either.
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := v.cfg.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d", url, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxDocumentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxDocumentBytes {
		return nil, fmt.Errorf("%s is larger than %d bytes", url, maxDocumentBytes)
	}
	return raw, nil
}

// ParseJWKS reads a JSON Web Key Set (RFC 7517) and returns its signing
// keys by key id. Keys of a type this package does not verify, keys marked
// for encryption and keys that carry private parts are skipped or refused:
// a private key in a key set is a configuration mistake worth stopping on.
func ParseJWKS(raw []byte) (map[string]any, error) {
	var set struct {
		Keys []map[string]any `json:"keys"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, fmt.Errorf("the key set is not JSON: %v", err)
	}
	if set.Keys == nil {
		return nil, errors.New(`the key set has no "keys" list`)
	}
	out := map[string]any{}
	for i, k := range set.Keys {
		str := func(name string) string { s, _ := k[name].(string); return s }
		if _, private := k["d"]; private {
			return nil, fmt.Errorf("key %d holds a private key; a key set lists public keys only", i)
		}
		if use := str("use"); use != "" && use != "sig" {
			continue
		}
		b64 := func(name string) ([]byte, error) {
			b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(str(name), "="))
			if err != nil || len(b) == 0 {
				return nil, fmt.Errorf("key %d: %q is missing or not base64url", i, name)
			}
			return b, nil
		}
		var key any
		switch str("kty") {
		case "RSA":
			n, err := b64("n")
			if err != nil {
				return nil, err
			}
			e, err := b64("e")
			if err != nil {
				return nil, err
			}
			if len(n)*8 < 2040 {
				return nil, fmt.Errorf("key %d: RSA keys shorter than 2048 bits are not accepted", i)
			}
			exp := new(big.Int).SetBytes(e)
			if !exp.IsInt64() || exp.Int64() < 3 || exp.Int64() > 1<<31-1 {
				return nil, fmt.Errorf("key %d: the RSA exponent is out of range", i)
			}
			key = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(exp.Int64())}
		case "EC":
			var curve elliptic.Curve
			switch str("crv") {
			case "P-256":
				curve = elliptic.P256()
			case "P-384":
				curve = elliptic.P384()
			default:
				continue
			}
			x, err := b64("x")
			if err != nil {
				return nil, err
			}
			y, err := b64("y")
			if err != nil {
				return nil, err
			}
			size := (curve.Params().BitSize + 7) / 8
			if len(x) != size || len(y) != size {
				return nil, fmt.Errorf("key %d: the coordinates do not fit the curve", i)
			}
			pub, err := ecdsa.ParseUncompressedPublicKey(curve, append(append([]byte{4}, x...), y...))
			if err != nil {
				return nil, fmt.Errorf("key %d: the point is not on the curve", i)
			}
			key = pub
		case "OKP":
			if str("crv") != "Ed25519" {
				continue
			}
			x, err := b64("x")
			if err != nil {
				return nil, err
			}
			if len(x) != ed25519.PublicKeySize {
				return nil, fmt.Errorf("key %d: an Ed25519 key has %d bytes", i, ed25519.PublicKeySize)
			}
			key = ed25519.PublicKey(x)
		default:
			continue
		}
		kid := str("kid")
		if _, dup := out[kid]; dup {
			return nil, fmt.Errorf("key %d: the key id %q appears twice", i, kid)
		}
		out[kid] = key
	}
	return out, nil
}
