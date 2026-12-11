package verdict

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/bassemZohdy/policy-manager/core/authn"
)

// authenticator is the authentication mode of one decision interface
// (FR-8.6, ADR-019). The same one serves HTTP and gRPC: each transport
// hands over the bearer credential and the verified client certificates
// of the connection.
type authenticator struct {
	mode   string
	apiKey string
	jwt    *authn.Verifier
	pool   *x509.CertPool // mode mtls: the accepted client CAs
}

func (r *Runtime) newAuthenticator(prefix string) (*authenticator, error) {
	a := &authenticator{mode: r.cfg.String(prefix + ".auth.mode")}
	switch a.mode {
	case "apiKey":
		a.apiKey = r.cfg.String(prefix + ".auth.apiKey")
	case "jwt":
		p := prefix + ".auth.jwt"
		v, err := authn.New(authn.Config{
			Issuer: r.cfg.String(p + ".issuer"), Audience: r.cfg.String(p + ".audience"),
			JWKSURL: r.cfg.String(p + ".jwksUrl"), JWKSFile: r.cfg.String(p + ".jwksFile"),
		})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		a.jwt = v
	case "mtls":
		p := prefix + ".auth.mtls.clientCaFile"
		pem, err := os.ReadFile(r.cfg.String(p))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		a.pool = x509.NewCertPool()
		if !a.pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s: the file holds no PEM certificate", p)
		}
	}
	return a, nil
}

// describe is the line for the startup log.
func (a *authenticator) describe() string {
	switch a.mode {
	case "jwt":
		return "jwt, keys from " + a.jwt.Source()
	}
	return a.mode
}

// applyTLS makes the listener demand a client certificate in mode mtls.
// The TLS handshake does the checking, so a client without a valid
// certificate never reaches a route.
func (a *authenticator) applyTLS(tc *tls.Config) {
	if a.mode == "mtls" && tc != nil {
		tc.ClientAuth = tls.RequireAndVerifyClientCert
		tc.ClientCAs = a.pool
	}
}

var errKeysUnavailable = errors.New("the token could not be checked: the issuer's signing keys are not available; try again shortly")

// check returns who is calling, for the decision log, or why the
// credentials are not accepted.
func (a *authenticator) check(ctx context.Context, authorization []string, certs []*x509.Certificate) (string, error) {
	switch a.mode {
	case "apiKey":
		for _, h := range authorization {
			if bearerOK(h, a.apiKey) {
				return "apiKey", nil
			}
		}
		return "", errors.New("a valid API key is required")
	case "jwt":
		token := ""
		for _, h := range authorization {
			if t, ok := bearer(h); ok {
				token = t
				break
			}
		}
		if token == "" {
			return "", errors.New("a bearer token is required")
		}
		claims, err := a.jwt.Verify(ctx, token)
		if errors.Is(err, authn.ErrKeysUnavailable) {
			return "", fmt.Errorf("%w (%v)", errKeysUnavailable, err)
		}
		if err != nil {
			return "", err
		}
		return "jwt:" + claims.Subject(), nil
	case "mtls":
		// Reaching this point without a certificate means the listener
		// was built without TLS; refuse rather than trust the wiring.
		if len(certs) == 0 {
			return "", errors.New("a client certificate is required")
		}
		return "mtls:" + certName(certs[0]), nil
	}
	return "anonymous", nil
}

func certName(c *x509.Certificate) string {
	switch {
	case c.Subject.CommonName != "":
		return c.Subject.CommonName
	case len(c.DNSNames) > 0:
		return c.DNSNames[0]
	case len(c.URIs) > 0:
		return c.URIs[0].String()
	}
	return c.Subject.String()
}

func bearer(header string) (string, bool) {
	const p = "Bearer "
	if len(header) <= len(p) || !strings.EqualFold(header[:len(p)], p) {
		return "", false
	}
	return strings.TrimSpace(header[len(p):]), true
}

// verifiedLeaf is the client certificate of a connection, present only
// when the handshake verified it against the client CAs.
func verifiedLeaf(state tls.ConnectionState) []*x509.Certificate {
	if len(state.VerifiedChains) == 0 || len(state.VerifiedChains[0]) == 0 {
		return nil
	}
	return state.VerifiedChains[0][:1]
}
