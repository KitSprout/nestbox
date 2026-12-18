package releases

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func TestASignedReleaseVerifiesOnlyForItsVersionAndSums(t *testing.T) {
	pub, priv := newKey(t)
	sums := []byte("abc  nestbox-linux-amd64\n")
	line := SigLine(priv, "1.2.3", sums) + "\n"
	if err := Verify([]byte(line), "1.2.3", sums, []ed25519.PublicKey{pub}); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := Verify([]byte(line), "1.2.4", sums, []ed25519.PublicKey{pub}); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("other version: %v", err)
	}
	if err := Verify([]byte(line), "1.2.3", append(sums, 'x'), []ed25519.PublicKey{pub}); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("other sums: %v", err)
	}
	other, _ := newKey(t)
	if err := Verify([]byte(line), "1.2.3", sums, []ed25519.PublicKey{other}); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("unknown key: %v", err)
	}
	crlf := strings.TrimSuffix(line, "\n") + "\r\n"
	if err := Verify([]byte(crlf), "1.2.3", sums, []ed25519.PublicKey{pub}); err == nil {
		t.Fatal("a CRLF line verified")
	}
}

func TestASignatureLineNamesItsKeyByTheFirstSixteenHexDigitsOfItsHash(t *testing.T) {
	pub, priv := newKey(t)
	f := strings.Split(SigLine(priv, "0.1.0", nil), " ")
	if len(f) != 3 || f[0] != "ed25519" || f[1] != KeyID(pub) || len(f[1]) != 16 {
		t.Fatalf("line fields %q", f)
	}
	if string(SignedMessage("0.1.0", []byte("S"))) != "nestbox release signature 1\nversion 0.1.0\nS" {
		t.Fatal("signed message form")
	}
}

func TestDuringAKeyChangeALineOfEitherKeyIsEnough(t *testing.T) {
	oldPub, oldPriv := newKey(t)
	newPub, newPriv := newKey(t)
	sums := []byte("s\n")
	sig := SigLine(oldPriv, "2.0.0", sums) + "\n" + SigLine(newPriv, "2.0.0", sums) + "\n"
	for _, k := range []ed25519.PublicKey{oldPub, newPub} {
		if err := Verify([]byte(sig), "2.0.0", sums, []ed25519.PublicKey{k}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestKeysParseFromTheFormKeygenPrints(t *testing.T) {
	pub, priv := newKey(t)
	if k, err := ParseKey(base64.StdEncoding.EncodeToString(pub)); err != nil || !k.Equal(pub) {
		t.Fatalf("public: %v", err)
	}
	if k, err := ParsePrivateKey(base64.StdEncoding.EncodeToString(priv)); err != nil || !k.Equal(priv) {
		t.Fatalf("private: %v", err)
	}
	if _, err := ParseKey("AAAA"); err == nil {
		t.Fatal("a short key parsed")
	}
	if _, err := ParsePrivateKey("not base64!"); err == nil || strings.Contains(err.Error(), "not base64!") {
		t.Fatalf("private error %v carries the text", err)
	}
}

func TestVersionsCompareByNumbers(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"1.2.3", "1.2.3", 0}, {"1.10.0", "1.9.9", 1}, {"0.9.0", "1.0.0", -1}} {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%s, %s) = %d", c.a, c.b, got)
		}
	}
	for _, bad := range []string{"", "1.2", "01.2.3", "1.2.3-rc", "v1.2.3"} {
		if ValidVersion(bad) {
			t.Errorf("%q valid", bad)
		}
	}
}

// The program carries the release public key, and it decodes.
func TestTheBuiltInReleaseKeyDecodes(t *testing.T) {
	keys, err := BuiltinKeys()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 {
		t.Fatalf("%d built-in keys, want 1", len(keys))
	}
	if len(keys[0]) != ed25519.PublicKeySize {
		t.Fatalf("the built-in key has %d bytes", len(keys[0]))
	}
}
