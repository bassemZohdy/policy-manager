// Package sign signs and verifies bundles (ADR-018): a detached Ed25519
// signature over the identity of the bundle bytes. Studio signs, Verdict
// verifies, and a runtime never holds anything that could sign.
package sign

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Header is the HTTP response header that carries the signature of the
// bundle in the body. FileSuffix is added to the name of a bundle file to
// name the file that holds its signature.
const (
	Header     = "X-Bundle-Signature"
	FileSuffix = ".sig"
)

const (
	context   = "pm-bundle-v1:"
	algorithm = "ed25519"
)

// message is what is signed: a fixed context and the bundle identity
// ("sha256:" and the hex digest), so a signature means nothing elsewhere.
func message(raw []byte) []byte {
	sum := sha256.Sum256(raw)
	return []byte(context + "sha256:" + hex.EncodeToString(sum[:]))
}

// KeyID names a public key: the first 16 hex characters of its SHA-256. It
// only tells a verifier which trusted key to try.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

// PublicKeyText is the form of a public key in configuration:
// "ed25519:" and the base64 of its 32 bytes.
func PublicKeyText(pub ed25519.PublicKey) string {
	return algorithm + ":" + base64.StdEncoding.EncodeToString(pub)
}

// Signer signs bundles with one private key.
type Signer struct{ key ed25519.PrivateKey }

// ParsePrivateKey reads an Ed25519 private key in PKCS#8 PEM, as written by
// GenerateKey or by "openssl genpkey -algorithm ed25519".
func ParsePrivateKey(pemText string) (*Signer, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(pemText)))
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("the signing key must be a PEM block of type PRIVATE KEY (PKCS#8)")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("the signing key is not a valid PKCS#8 private key")
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("the signing key must be an Ed25519 key")
	}
	return &Signer{key: key}, nil
}

// GenerateKey makes a new key pair and returns the private key as PKCS#8
// PEM and the public key in its configuration form.
func GenerateKey() (privatePEM, publicText string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), PublicKeyText(pub), nil
}

// Public returns the public key of the signer.
func (s *Signer) Public() ed25519.PublicKey { return s.key.Public().(ed25519.PublicKey) }

// Sign returns the signature of bundle bytes, in the form carried in the
// header and the signature file: "ed25519:<key id>:<base64 signature>".
func (s *Signer) Sign(raw []byte) string {
	sig := ed25519.Sign(s.key, message(raw))
	return algorithm + ":" + KeyID(s.Public()) + ":" + base64.StdEncoding.EncodeToString(sig)
}

// Verifier accepts bundles signed by any of its trusted keys.
type Verifier struct{ keys map[string]ed25519.PublicKey }

// ParseTrustedKeys reads a list of public keys separated by commas or white
// space, each as "ed25519:<base64 of 32 bytes>". An empty list gives a nil
// Verifier: verification is off.
func ParseTrustedKeys(list string) (*Verifier, error) {
	fields := strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == '\r' })
	if len(fields) == 0 {
		return nil, nil
	}
	v := &Verifier{keys: map[string]ed25519.PublicKey{}}
	for i, f := range fields {
		alg, b64, ok := strings.Cut(f, ":")
		if !ok || alg != algorithm {
			return nil, fmt.Errorf("trusted key %d must have the form ed25519:<base64 public key>", i+1)
		}
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("trusted key %d is not the base64 of a 32-byte Ed25519 public key", i+1)
		}
		pub := ed25519.PublicKey(raw)
		v.keys[KeyID(pub)] = pub
	}
	return v, nil
}

// KeyIDs lists the ids of the trusted keys, for the startup log.
func (v *Verifier) KeyIDs() []string {
	ids := make([]string, 0, len(v.keys))
	for id := range v.keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Verify checks that signature was made over exactly these bundle bytes by
// a trusted key. Every failure is an error; there is no partial trust.
func (v *Verifier) Verify(raw []byte, signature string) error {
	signature = strings.TrimSpace(signature)
	if signature == "" {
		return errors.New("the bundle is not signed, and this runtime only accepts signed bundles")
	}
	parts := strings.Split(signature, ":")
	if len(parts) != 3 || parts[0] != algorithm {
		return errors.New("the bundle signature is not of the form ed25519:<key id>:<signature>")
	}
	pub, trusted := v.keys[parts[1]]
	if !trusted {
		return fmt.Errorf("the bundle is signed by key %s, which this runtime does not trust", parts[1])
	}
	sig, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("the bundle signature is damaged")
	}
	if !ed25519.Verify(pub, message(raw), sig) {
		return errors.New("the bundle signature does not match the bundle")
	}
	return nil
}
