package sign

import (
	"strings"
	"testing"
)

func TestSignAndVerify(t *testing.T) {
	privA, pubA, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	privB, pubB, _ := GenerateKey()
	a, err := ParsePrivateKey(privA)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := ParsePrivateKey(privB)
	if PublicKeyText(a.Public()) != pubA {
		t.Error("the public key of a parsed private key must be the generated one")
	}
	bundle := []byte("the bytes of a bundle")
	sig := a.Sign(bundle)
	if !strings.HasPrefix(sig, "ed25519:"+KeyID(a.Public())+":") {
		t.Errorf("signature form: %s", sig)
	}

	onlyA, err := ParseTrustedKeys(pubA)
	if err != nil {
		t.Fatal(err)
	}
	both, err := ParseTrustedKeys(" " + pubB + ",\n" + pubA + " ")
	if err != nil || len(both.KeyIDs()) != 2 {
		t.Fatalf("a list of two keys: %v", err)
	}
	if err := onlyA.Verify(bundle, sig); err != nil {
		t.Errorf("a valid signature: %v", err)
	}
	if err := both.Verify(bundle, b.Sign(bundle)); err != nil {
		t.Errorf("rotation: any trusted key is accepted: %v", err)
	}
	damaged := sig[:len(sig)-6] + "AAAA=="
	for what, c := range map[string]struct {
		raw []byte
		sig string
	}{
		"unsigned":                  {bundle, ""},
		"other bytes":               {[]byte("the bytes of a bundle."), sig},
		"untrusted key":             {bundle, b.Sign(bundle)},
		"damaged signature":         {bundle, damaged},
		"not base64":                {bundle, "ed25519:" + KeyID(a.Public()) + ":!!!"},
		"another algorithm":         {bundle, strings.Replace(sig, "ed25519", "rsa", 1)},
		"no key id":                 {bundle, "ed25519:" + sig[strings.LastIndex(sig, ":")+1:]},
		"key id of another key":     {bundle, strings.Replace(sig, KeyID(a.Public()), KeyID(b.Public()), 1)},
		"signature over the bundle": {bundle, "ed25519:" + KeyID(a.Public()) + ":" + string(bundle)},
	} {
		if err := onlyA.Verify(c.raw, c.sig); err == nil {
			t.Errorf("%s must be refused", what)
		}
	}

	if v, err := ParseTrustedKeys("  "); v != nil || err != nil {
		t.Errorf("an empty list turns verification off: %v %v", v, err)
	}
	for _, bad := range []string{"abc", "rsa:AAAA", "ed25519:AAAA", "ed25519:not base64", pubA + ",junk"} {
		if _, err := ParseTrustedKeys(bad); err == nil {
			t.Errorf("trusted keys %q must be refused", bad)
		}
	}
	for _, bad := range []string{"", "not pem", "-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----", "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----"} {
		if _, err := ParsePrivateKey(bad); err == nil {
			t.Errorf("private key %q must be refused", bad)
		}
	}
}
