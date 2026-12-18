package main

import (
	"bytes"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/releases"
)

const sums = "aaaa  nestbox-darwin-arm64\nbbbb  nestbox-linux-amd64\n"

func call(t *testing.T, env map[string]string, keys func() ([]ed25519.PublicKey, error), args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, func(k string) string { return env[k] }, keys, &out, &errb)
	return code, out.String(), errb.String()
}

func noKeys() ([]ed25519.PublicKey, error) { return nil, nil }

// keygenPair runs keygen and returns its private and public lines' values.
func keygenPair(t *testing.T) (priv, pub, id string) {
	t.Helper()
	code, out, _ := call(t, nil, noKeys, "keygen")
	if code != 0 {
		t.Fatalf("keygen exit %d", code)
	}
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		k, v, _ := strings.Cut(line, " ")
		switch k {
		case "private":
			priv = v
		case "public":
			pub = v
		case "id":
			id = v
		}
	}
	return
}

func writeSums(t *testing.T) (dir, path string) {
	dir = t.TempDir()
	path = filepath.Join(dir, "SHA256SUMS")
	if err := os.WriteFile(path, []byte(sums), 0o644); err != nil {
		t.Fatal(err)
	}
	return
}

func TestKeygenShape(t *testing.T) {
	code, out, _ := call(t, nil, noKeys, "keygen")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if code != 0 || len(lines) != 3 || !strings.HasPrefix(lines[0], "private ") ||
		!strings.HasPrefix(lines[1], "public ") || !strings.HasPrefix(lines[2], "id ") {
		t.Fatalf("keygen exit %d, output %q", code, out)
	}
	priv, pub, id := keygenPair(t)
	sk, err := releases.ParsePrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := releases.ParseKey(pub)
	if err != nil || !pk.Equal(sk.Public()) || releases.KeyID(pk) != id {
		t.Fatalf("keygen's three lines do not belong together: %v", err)
	}
}

func TestSignThenVerifyWithKey(t *testing.T) {
	priv, pub, _ := keygenPair(t)
	dir, sumsPath := writeSums(t)
	sig := filepath.Join(dir, "SHA256SUMS.sig")
	env := map[string]string{"NESTBOX_RELEASE_SIGNING_KEY": priv}
	if code, _, e := call(t, env, noKeys, "sign", "--version", "1.2.3", "--sums", sumsPath, "--out", sig); code != 0 {
		t.Fatalf("sign exit %d: %s", code, e)
	}
	b, _ := os.ReadFile(sig)
	if !strings.HasSuffix(string(b), "\n") || strings.Count(string(b), "\n") != 1 {
		t.Fatalf("signature file %q: want one line ending in a newline", b)
	}
	if code, _, e := call(t, nil, noKeys, "verify", "--version", "1.2.3", "--sums", sumsPath, "--sig", sig, "--key", pub); code != 0 {
		t.Fatalf("verify exit %d: %s", code, e)
	}
	// Without --key the build's own keys are used.
	pk, _ := releases.ParseKey(pub)
	built := func() ([]ed25519.PublicKey, error) { return []ed25519.PublicKey{pk}, nil }
	if code, _, e := call(t, nil, built, "verify", "--version", "1.2.3", "--sums", sumsPath, "--sig", sig); code != 0 {
		t.Fatalf("verify with the built-in keys exit %d: %s", code, e)
	}
}

func TestSignRefusesWithoutEnv(t *testing.T) {
	dir, sumsPath := writeSums(t)
	sig := filepath.Join(dir, "SHA256SUMS.sig")
	code, _, e := call(t, nil, noKeys, "sign", "--version", "1.2.3", "--sums", sumsPath, "--out", sig)
	if code != 1 || !strings.Contains(e, "NESTBOX_RELEASE_SIGNING_KEY") {
		t.Fatalf("sign without the key: exit %d, %q", code, e)
	}
	if _, err := os.Stat(sig); err == nil {
		t.Fatal("sign wrote a file without a key")
	}
}

func TestSignRefusesExistingOut(t *testing.T) {
	priv, _, _ := keygenPair(t)
	dir, sumsPath := writeSums(t)
	sig := filepath.Join(dir, "SHA256SUMS.sig")
	if err := os.WriteFile(sig, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"NESTBOX_RELEASE_SIGNING_KEY": priv}
	if code, _, _ := call(t, env, noKeys, "sign", "--version", "1.2.3", "--sums", sumsPath, "--out", sig); code != 1 {
		t.Fatalf("sign over an existing file: exit %d, want 1", code)
	}
	if b, _ := os.ReadFile(sig); string(b) != "old\n" {
		t.Fatalf("existing file changed to %q", b)
	}
}

func TestVerifyNoBuiltinKey(t *testing.T) {
	priv, _, _ := keygenPair(t)
	dir, sumsPath := writeSums(t)
	sig := filepath.Join(dir, "SHA256SUMS.sig")
	call(t, map[string]string{"NESTBOX_RELEASE_SIGNING_KEY": priv}, noKeys, "sign", "--version", "1.2.3", "--sums", sumsPath, "--out", sig)
	code, _, e := call(t, nil, noKeys, "verify", "--version", "1.2.3", "--sums", sumsPath, "--sig", sig)
	if code != 1 || !strings.Contains(e, "no release key is built into this commit") {
		t.Fatalf("verify with no built-in key: exit %d, %q", code, e)
	}
}

func TestVerifyWrongVersion(t *testing.T) {
	priv, pub, _ := keygenPair(t)
	dir, sumsPath := writeSums(t)
	sig := filepath.Join(dir, "SHA256SUMS.sig")
	call(t, map[string]string{"NESTBOX_RELEASE_SIGNING_KEY": priv}, noKeys, "sign", "--version", "1.2.3", "--sums", sumsPath, "--out", sig)
	if code, _, _ := call(t, nil, noKeys, "verify", "--version", "1.2.4", "--sums", sumsPath, "--sig", sig, "--key", pub); code != 1 {
		t.Fatalf("verify for another version: exit %d, want 1", code)
	}
}

func TestSignNeverPrintsKey(t *testing.T) {
	priv, _, _ := keygenPair(t)
	dir, sumsPath := writeSums(t)
	env := map[string]string{"NESTBOX_RELEASE_SIGNING_KEY": priv}
	for _, args := range [][]string{
		{"sign", "--version", "1.2.3", "--sums", sumsPath, "--out", filepath.Join(dir, "a.sig")},
		{"sign", "--version", "1.2.3", "--sums", sumsPath, "--out", filepath.Join(dir, "a.sig")}, // existing out
		{"sign", "--version", "v1.2.3", "--sums", sumsPath, "--out", filepath.Join(dir, "b.sig")},
		{"sign", "--version", "1.2.3", "--sums", filepath.Join(dir, "missing"), "--out", filepath.Join(dir, "c.sig")},
	} {
		_, out, e := call(t, env, noKeys, args...)
		if strings.Contains(out+e, priv) || strings.Contains(out+e, priv[:20]) {
			t.Fatalf("%v printed the private key", args)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"sign", "--version", "1.2"}, {"verify"}} {
		if code, _, _ := call(t, nil, noKeys, args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}
