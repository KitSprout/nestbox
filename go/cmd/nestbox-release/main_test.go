package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"nestbox/internal/claudecli"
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

func TestInfoWritesWhatTheProgramDeclares(t *testing.T) {
	out := filepath.Join(t.TempDir(), "release.json")
	if code, _, e := call(t, nil, noKeys, "info", "--version", "1.2.3", "--out", out); code != 0 {
		t.Fatalf("info exit %d: %s", code, e)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(b), "{\n  \"schema\": 1,\n") || !strings.HasSuffix(string(b), "\n}\n") {
		t.Errorf("want indented JSON with a final newline: %q", b)
	}
	got, err := releases.ParseInfo(b, "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if want := releases.Declared("1.2.3", claudecli.MinVersion.String()); !reflect.DeepEqual(got, want) {
		t.Errorf("read back %+v, want %+v", got, want)
	}
}

func TestInfoRefusesExistingOut(t *testing.T) {
	out := filepath.Join(t.TempDir(), "release.json")
	if err := os.WriteFile(out, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := call(t, nil, noKeys, "info", "--version", "1.2.3", "--out", out); code != 1 {
		t.Fatalf("info over an existing file: exit %d, want 1", code)
	}
	if b, _ := os.ReadFile(out); string(b) != "old\n" {
		t.Fatalf("existing file changed to %q", b)
	}
}

// The values themselves: hosts choose the executable and the kind of an update
// by them.
func TestInfoOfThisVersionStatesTheseValues(t *testing.T) {
	out := filepath.Join(t.TempDir(), "release.json")
	if code, _, e := call(t, nil, noKeys, "info", "--version", "0.5.0", "--out", out); code != 0 {
		t.Fatalf("exit %d: %s", code, e)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schema":1,"version":"0.5.0","minimum_compatible":"0.5.0","converts_from":"0.4.1",` +
		`"reads":{"backup_set":1,"database":2,"session_backup":1,"settings":2,"spool":1,"switch":1},` +
		`"files":{"darwin-amd64":"nestbox_0.5.0_darwin_amd64","darwin-arm64":"nestbox_0.5.0_darwin_arm64",` +
		`"linux-amd64":"nestbox_0.5.0_linux_amd64","linux-arm64":"nestbox_0.5.0_linux_arm64"},"claude_minimum":"` +
		claudecli.MinVersion.String() + `"}`
	var got bytes.Buffer
	if err := json.Compact(&got, b); err != nil || got.String() != want {
		t.Errorf("%v\n got %s\nwant %s", err, got.String(), want)
	}
}

func TestAnExecutablesPlatformIsRead(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if p, err := platformOf(exe); err != nil || p != runtime.GOOS+"-"+runtime.GOARCH {
		t.Errorf("%q, %v", p, err)
	}
}

// releaseFolder is a folder with a release.json of 1.2.3 and a file for each
// executable, which holds the platform it stands for.
func releaseFolder(t *testing.T) string {
	t.Helper()
	real := platformOf
	platformOf = func(path string) (string, error) {
		b, err := os.ReadFile(path)
		return string(b), err
	}
	t.Cleanup(func() { platformOf = real })
	dir := t.TempDir()
	for _, p := range releases.Platforms {
		if err := os.WriteFile(filepath.Join(dir, releases.AssetName("1.2.3", p)), []byte(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if code, _, e := call(t, nil, noKeys, "info", "--version", "1.2.3", "--out", filepath.Join(dir, "release.json")); code != 0 {
		t.Fatalf("info exit %d: %s", code, e)
	}
	return dir
}

func TestCheckInfo(t *testing.T) {
	rewrite := func(old, new string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			p := filepath.Join(dir, "release.json")
			b, err := os.ReadFile(p)
			if err != nil || !strings.Contains(string(b), old) {
				t.Fatalf("release.json has no %q: %v", old, err)
			}
			if err := os.WriteFile(p, []byte(strings.Replace(string(b), old, new, 1)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	remove := func(name string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name    string
		version string
		change  func(*testing.T, string)
		want    string // in the refusal; "" when accepted
	}{
		{name: "as written", version: "1.2.3"},
		{name: "no file", version: "1.2.3", change: remove("release.json"), want: "release.json"},
		{name: "another version", version: "1.2.4", want: `is of version "1.2.3", not 1.2.4`},
		{name: "an executable is missing", version: "1.2.3", change: remove("nestbox_1.2.3_linux_arm64"),
			want: "names nestbox_1.2.3_linux_arm64, which is not there"},
		{name: "an executable it does not name", version: "1.2.3", change: func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "nestbox_1.2.3_linux_riscv64"), []byte("x"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, want: "does not name nestbox_1.2.3_linux_riscv64"},
		{name: "one file for two platforms", version: "1.2.3",
			change: rewrite(`"nestbox_1.2.3_linux_arm64"`, `"nestbox_1.2.3_linux_amd64"`), want: "does not name nestbox_1.2.3_linux_arm64"},
		{name: "an executable of another platform", version: "1.2.3", change: func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "nestbox_1.2.3_linux_arm64"), []byte("linux-amd64"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, want: "names nestbox_1.2.3_linux_arm64 for linux-arm64, and it was built for linux-amd64"},
		{name: "a minimum above the release", version: "1.2.3",
			change: rewrite(`"minimum_compatible": "`, `"minimum_compatible": "9`), want: "above 1.2.3 itself"},
		{name: "not what the program declares", version: "1.2.3",
			change: rewrite(`"database": 2`, `"database": 1`), want: "not what the program at this commit declares"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := releaseFolder(t)
			if c.change != nil {
				c.change(t, dir)
			}
			code, _, e := call(t, nil, noKeys, "check-info", "--version", c.version, "--dir", dir)
			if c.want == "" && code != 0 || c.want != "" && (code != 1 || !strings.Contains(e, c.want)) {
				t.Errorf("exit %d, %q; want %q", code, e, c.want)
			}
		})
	}
}

// Nestbox 0.4.0 finds its executable by the former name alone and would take a
// release that does not convert its data.
func TestAReleaseUnderTheExecutablesFormerNamesIsRefused(t *testing.T) {
	for _, all := range []bool{true, false} {
		dir := releaseFolder(t)
		info := filepath.Join(dir, "release.json")
		b, err := os.ReadFile(info)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range releases.Platforms {
			if !all && p != "linux-arm64" {
				continue
			}
			now, former := releases.AssetName("1.2.3", p), releases.FormerAsset(p)
			if err := os.Rename(filepath.Join(dir, now), filepath.Join(dir, former)); err != nil {
				t.Fatal(err)
			}
			b = bytes.Replace(b, []byte(now), []byte(former), 1)
		}
		if err := os.WriteFile(info, b, 0o644); err != nil {
			t.Fatal(err)
		}
		code, _, e := call(t, nil, noKeys, "check-info", "--version", "1.2.3", "--dir", dir)
		if code != 1 || !strings.Contains(e, "a name of the releases before 0.5.0") || !strings.Contains(e, "nestbox_1.2.3_<os>_<arch>") {
			t.Errorf("all: %v: exit %d, %q", all, code, e)
		}
	}
}

// A host goes back to an earlier release on the data as it is, so each one from
// which it comes with its services running must read every stored form.
func TestAStoredFormThatAnEarlierReleaseCannotReadIsRefused(t *testing.T) {
	now := releases.Declared("1.2.3", "")
	if now.MinimumCompatible != "0.5.0" || now.Reads["database"] < 2 {
		t.Fatalf("this test counts on another release.json: %+v", now)
	}
	for _, c := range []struct {
		name, version string
		change        func(map[string]int)
		want          string // in the refusal; "" when accepted
	}{
		{name: "the same forms", version: "1.2.2"},
		{name: "a lower form", version: "1.2.2", change: func(r map[string]int) { r["database"]-- },
			want: "minimum_compatible is 0.5.0 and has to be above 1.2.2"},
		{name: "a lower form in the oldest of them", version: "0.5.0", change: func(r map[string]int) { r["settings"]-- },
			want: "of settings and 0.5.0 only 1"},
		{name: "a lower form before them", version: "0.4.9", change: func(r map[string]int) { r["database"]-- }},
		{name: "a lower form in a later one", version: "1.2.4", change: func(r map[string]int) { r["database"]-- }},
		{name: "a higher form", version: "1.2.2", change: func(r map[string]int) { r["database"]++ }},
		{name: "a format it does not use", version: "1.2.2", change: func(r map[string]int) { delete(r, "spool") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			was := releases.Declared(c.version, "")
			if c.change != nil {
				c.change(was.Reads)
			}
			b, err := json.Marshal(was)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, c.version+".json"), b, 0o644); err != nil {
				t.Fatal(err)
			}
			code, _, e := call(t, nil, noKeys, "check-info", "--version", "1.2.3", "--dir", releaseFolder(t), "--earlier", dir)
			if c.want == "" && code != 0 || c.want != "" && (code != 1 || !strings.Contains(e, c.want)) {
				t.Errorf("exit %d, %q; want %q", code, e, c.want)
			}
		})
	}
}

// Of several that read a lower form the highest is named: hosts of the ones above
// it need not stop their services.
func TestTheRefusalNamesTheHighestReleaseThatReadsALowerForm(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"0.5.0", "0.9.0", "0.10.0", "1.0.0"} {
		was := releases.Declared(v, "")
		if v != "1.0.0" {
			was.Reads["database"]--
		}
		b, err := json.Marshal(was)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, v+".json"), b, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	code, _, e := call(t, nil, noKeys, "check-info", "--version", "1.2.3", "--dir", releaseFolder(t), "--earlier", dir)
	if code != 1 || !strings.Contains(e, "has to be above 0.10.0\n") {
		t.Errorf("exit %d, %q", code, e)
	}
}
