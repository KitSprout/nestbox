package download_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/packet"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/download"
	"nestbox/internal/fakerelease"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
)

const platform = "darwin-arm64"

type env struct {
	site *fakerelease.ClaudeSite
	src  *download.Source
	clk  *clocktest.Fake
	logs *logtest.Sink
	lay  layout.Layout
}

func newEnv(t *testing.T) env {
	t.Helper()
	lay, err := layout.New(layout.MacOS, t.TempDir(), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	site := fakerelease.NewClaude(t)
	clk := clocktest.New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	logs := &logtest.Sink{}
	src, err := download.New(site.Config(t, lay, platform, clk, logx.New(logs, clk, nil, "test")))
	if err != nil {
		t.Fatal(err)
	}
	return env{site, src, clk, logs, lay}
}

func testdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestChannelNamesAVersion(t *testing.T) {
	e := newEnv(t)
	e.site.SetChannel("latest", "2.1.330")
	e.site.SetChannel("stable", "2.1.322")
	for ch, want := range map[string]string{download.ChannelLatest: "2.1.330", download.ChannelStable: "2.1.322"} {
		got, err := e.src.Channel(context.Background(), ch)
		if err != nil || got != want {
			t.Errorf("%s: %q, %v", ch, got, err)
		}
	}
	if _, err := e.src.Channel(context.Background(), "beta"); err == nil {
		t.Error("an unknown channel was read")
	}
}

func TestChannelBadAnswers(t *testing.T) {
	e := newEnv(t)
	for name, body := range map[string][]byte{
		"not a version": []byte("<html>maintenance</html>"),
		"two lines":     []byte("2.1.330\n2.1.331\n"),
		"too large":     bytes.Repeat([]byte("1"), 2000),
	} {
		e.site.Set("/latest", body)
		_, err := e.src.Channel(context.Background(), download.ChannelLatest)
		if download.KindOf(err) != download.Content {
			t.Errorf("%s: err = %v, kind %q", name, err, download.KindOf(err))
		}
	}
	e.site.SetChannel("latest", "")
	if _, err := e.src.Channel(context.Background(), download.ChannelLatest); download.KindOf(err) != download.Network {
		t.Errorf("missing channel: err = %v", err)
	}
	e.site.Set("/latest", nil)
	e.site.Close()
	if _, err := e.src.Channel(context.Background(), download.ChannelLatest); download.KindOf(err) != download.Network {
		t.Errorf("site down: err = %v, kind %q", err, download.KindOf(err))
	}
}

func TestChannelPastItsLimit(t *testing.T) {
	e := newEnv(t)
	e.site.SetChannel("latest", "2.1.330")
	release := e.site.Hold("/latest")
	defer release()
	errc := make(chan error, 1)
	go func() { _, err := e.src.Channel(context.Background(), download.ChannelLatest); errc <- err }()
	e.clk.BlockUntil(1)
	e.clk.Advance(time.Minute)
	err := <-errc
	if download.KindOf(err) != download.Network || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, kind %q", err, download.KindOf(err))
	}
}

func TestManifestWithAGoodSignature(t *testing.T) {
	e := newEnv(t)
	body := testdata(t, "manifest-2.1.327.json")
	e.site.Set("/2.1.327/manifest.json", body)
	e.site.Set("/2.1.327/manifest.json.sig", fakerelease.Sign(t, e.site.Key, body))
	m, err := e.src.Manifest(context.Background(), "2.1.327")
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "2.1.327" || m.Commit != "f467840f2a4cef7025c988cdd4deac9aba5e264a" || m.BuildDate != "2026-11-17T18:29:12Z" {
		t.Errorf("manifest header %+v", m)
	}
	want := map[string]download.Binary{
		"darwin-arm64":   {Name: "claude", Checksum: "76d48205c926c8a6978cfc2171b631bcd01e20bbadd085638bb2ec57bea91c5b", Size: 354515104},
		"linux-x64-musl": {Name: "claude", Checksum: "d2b02e78664c1347aff8fcee045356ee044116be41d7f412721a6c50182b6d98", Size: 359267592},
	}
	for p, b := range want {
		if m.Platforms[p] != b {
			t.Errorf("%s = %+v, want %+v", p, m.Platforms[p], b)
		}
	}
	if !bytes.Equal(m.Raw, body) {
		t.Error("Raw is not the signed bytes")
	}
}

// The pair published for 2.1.327 verifies with the built-in key: the real
// signature format and key work, not only test keys.
func TestManifestWithTheRealSignatureAndKey(t *testing.T) {
	e := newEnv(t)
	e.site.Set("/2.1.327/manifest.json", testdata(t, "manifest-2.1.327.json"))
	e.site.Set("/2.1.327/manifest.json.sig", testdata(t, "manifest-2.1.327.json.sig"))
	src, err := download.New(download.Config{BaseURL: e.site.URL, Platform: platform, Layout: e.lay, HTTP: e.site.Client(), AllowHTTP: true, Clock: e.clk})
	if err != nil {
		t.Fatal(err)
	}
	m, err := src.Manifest(context.Background(), "2.1.327")
	if err != nil {
		t.Fatalf("the real manifest was refused: %v", err)
	}
	if m.Platforms["darwin-arm64"].Size != 354515104 {
		t.Errorf("darwin-arm64 %+v", m.Platforms["darwin-arm64"])
	}
}

func TestManifestRefusals(t *testing.T) {
	body := testdata(t, "manifest-2.1.327.json")
	other := fakerelease.NewKey(t, "other")
	subkeyed := fakerelease.NewKey(t, "subkeyed")
	if err := subkeyed.AddSigningSubkey(nil); err != nil {
		t.Fatal(err)
	}
	bad, none := download.RefusedBadSignature, download.RefusedUnsigned
	for name, c := range map[string]struct {
		make func(e env) (manifest, sig []byte)
		code string // it is refused with; "" where nothing is said of the release
	}{
		"no signature yet":  {func(e env) ([]byte, []byte) { return body, nil }, ""},
		"no manifest yet":   {func(e env) ([]byte, []byte) { return nil, fakerelease.Sign(t, e.site.Key, body) }, ""},
		"empty signature":   {func(e env) ([]byte, []byte) { return body, []byte{} }, none},
		"garbage signature": {func(e env) ([]byte, []byte) { return body, []byte("not a signature") }, bad},
		"another key":       {func(e env) ([]byte, []byte) { return body, fakerelease.Sign(t, other, body) }, none},
		"tampered manifest": {func(e env) ([]byte, []byte) {
			return bytes.Replace(body, []byte("76d48205"), []byte("00000000"), 1), fakerelease.Sign(t, e.site.Key, body)
		}, bad},
		"signed by a subkey":  {func(e env) ([]byte, []byte) { return body, fakerelease.Sign(t, subkeyed, body) }, none},
		"armored, wrong data": {func(e env) ([]byte, []byte) { return body, fakerelease.SignArmored(t, e.site.Key, []byte("x")) }, bad},
	} {
		e := newEnv(t)
		if name == "signed by a subkey" {
			src, err := download.New(download.Config{BaseURL: e.site.URL, Key: fakerelease.ArmoredPublicKey(t, subkeyed),
				Fingerprint: fakerelease.Fingerprint(subkeyed), Platform: platform, Layout: e.lay, HTTP: e.site.Client(), AllowHTTP: true, Clock: e.clk})
			if err != nil {
				t.Fatal(err)
			}
			e.src = src
		}
		m, sig := c.make(e)
		e.site.Set("/2.1.327/manifest.json", m)
		e.site.Set("/2.1.327/manifest.json.sig", sig)
		got, err := e.src.Manifest(context.Background(), "2.1.327")
		if errors.Is(err, download.ErrSignature) != (c.code != "") || download.RefusedAs(err) != c.code || (download.KindOf(err) == download.Content) != (c.code != "") {
			t.Errorf("%s: refused as %q: %v", name, download.RefusedAs(err), err)
		}
		mark, err := e.src.Mark(context.Background(), "2.1.327")
		if mark != got.Mark || (err != nil) != (c.code == "") || (mark == "") != (c.code == "") {
			t.Errorf("%s: marked %q with the refusal, then %q, %v", name, got.Mark, mark, err)
		}
		// Either file put right is another state of the version.
		for path, was := range map[string][]byte{"/2.1.327/manifest.json": m, "/2.1.327/manifest.json.sig": sig} {
			if c.code == "" {
				continue
			}
			e.site.Set(path, []byte("another"))
			if now, err := e.src.Mark(context.Background(), "2.1.327"); err != nil || now == mark {
				t.Errorf("%s: with another %s marked %q as before, %v", name, path, now, err)
			}
			e.site.Set(path, was)
		}
	}
}

// A signature that is not valid yet, or any more, by this host's clock says something of
// the clock: the version is not refused for it.
func TestASignatureThatIsNotValidAtThisHostsTimeRefusesNothing(t *testing.T) {
	body := testdata(t, "manifest-2.1.327.json")
	now := clock.Real().Now()
	key, err := openpgp.NewEntity("old", "", "old@example.com", &packet.Config{Time: func() time.Time { return now.Add(-2 * time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	for name, cfg := range map[string]*packet.Config{
		"dated in the future": {Time: func() time.Time { return now.Add(48 * time.Hour) }},
		"expired":             {Time: func() time.Time { return now.Add(-time.Hour) }, SigLifetimeSecs: 60},
	} {
		e := newEnv(t)
		src, err := download.New(download.Config{BaseURL: e.site.URL, Key: fakerelease.ArmoredPublicKey(t, key),
			Fingerprint: fakerelease.Fingerprint(key), Platform: platform, Layout: e.lay, HTTP: e.site.Client(), AllowHTTP: true, Clock: e.clk})
		if err != nil {
			t.Fatal(err)
		}
		var sig bytes.Buffer
		if err := openpgp.DetachSign(&sig, key, bytes.NewReader(body), cfg); err != nil {
			t.Fatal(err)
		}
		e.site.Set("/2.1.327/manifest.json", body)
		e.site.Set("/2.1.327/manifest.json.sig", sig.Bytes())
		if _, err := src.Manifest(context.Background(), "2.1.327"); err == nil || download.RefusedAs(err) != "" || download.KindOf(err) != download.Local ||
			!strings.Contains(err.Error(), "check its clock") {
			t.Errorf("%s: %q, %v", name, download.RefusedAs(err), err)
		}
	}
}

// A manifest over its size cannot be told from another such one, and is no fault of the
// network.
func TestAManifestOverItsSizeHasNoMark(t *testing.T) {
	e := newEnv(t)
	e.site.Set("/2.1.327/manifest.json", make([]byte, 1<<20+1))
	e.site.Set("/2.1.327/manifest.json.sig", []byte("x"))
	if mark, err := e.src.Mark(context.Background(), "2.1.327"); err != nil || mark != "" {
		t.Errorf("%q, %v", mark, err)
	}
}

func TestManifestWithAnArmoredSignature(t *testing.T) {
	e := newEnv(t)
	body := testdata(t, "manifest-2.1.327.json")
	e.site.Set("/2.1.327/manifest.json", body)
	e.site.Set("/2.1.327/manifest.json.sig", fakerelease.SignArmored(t, e.site.Key, body))
	if _, err := e.src.Manifest(context.Background(), "2.1.327"); err != nil {
		t.Fatal(err)
	}
}

// A correctly signed manifest of another version served under a version's
// address (an old release replayed) is refused.
func TestManifestOfAnotherVersionIsRefused(t *testing.T) {
	e := newEnv(t)
	e.site.AddManifest(t, "2.1.327", e.site.Key, map[string]any{"version": "2.1.300",
		"platforms": map[string]any{platform: map[string]any{"binary": "claude", "checksum": "00", "size": 1}}})
	_, err := e.src.Manifest(context.Background(), "2.1.327")
	if !errors.Is(err, download.ErrRelease) {
		t.Fatalf("err = %v", err)
	}
	if _, err := e.src.Manifest(context.Background(), "../2.1.327"); err == nil {
		t.Fatal("a version that is not one was asked for")
	}
}

func TestANewSourceNeedsAPinnedKey(t *testing.T) {
	e := newEnv(t)
	if _, err := download.New(download.Config{Key: fakerelease.ArmoredPublicKey(t, e.site.Key), Layout: e.lay, Clock: e.clk}); err == nil {
		t.Error("a key without its fingerprint was accepted")
	}
	src, err := download.New(download.Config{BaseURL: e.site.URL, Key: fakerelease.ArmoredPublicKey(t, e.site.Key),
		Fingerprint: download.OfficialFingerprint, Platform: platform, Layout: e.lay, HTTP: e.site.Client(), AllowHTTP: true, Clock: e.clk})
	if err != nil {
		t.Fatal(err)
	}
	e.site.AddVersion(t, "2.1.330", platform, []byte("exe"))
	if _, err := src.Manifest(context.Background(), "2.1.330"); !errors.Is(err, download.ErrSignature) {
		t.Errorf("a keyring without the pinned key verified: %v", err)
	}
	if _, err := download.Official(e.lay, e.clk, nil); err != nil {
		t.Errorf("the official source: %v", err)
	}
}

func TestInstallPlacesAVerifiedExecutable(t *testing.T) {
	e := newEnv(t)
	exe := []byte("#!/bin/sh\necho 2.1.330\n")
	e.site.AddVersion(t, "2.1.330", platform, exe)
	m, err := e.src.Manifest(context.Background(), "2.1.330")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := e.src.Install(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	if inst.Exe != e.lay.ClaudeExe("2.1.330") || inst.Size != int64(len(exe)) || inst.SHA256 != m.Platforms[platform].Checksum {
		t.Errorf("installed %+v", inst)
	}
	got, err := os.ReadFile(inst.Exe)
	if err != nil || !bytes.Equal(got, exe) {
		t.Fatalf("content %q, %v", got, err)
	}
	if fi, _ := os.Stat(inst.Exe); fi.Mode().Perm()&0o111 == 0 {
		t.Errorf("mode %v is not executable", fi.Mode())
	}
	if v, err := e.src.Versions(); err != nil || !reflect.DeepEqual(v, []string{"2.1.330"}) {
		t.Errorf("versions %q, %v", v, err)
	}
	// In place already: checked, not downloaded again.
	if _, err := e.src.Install(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if n := e.site.Hits("/2.1.330/" + platform + "/claude"); n != 1 {
		t.Errorf("downloaded %d times", n)
	}
}

func TestInstallRefusesAWrongExecutable(t *testing.T) {
	cases := map[string][]byte{
		"other content": []byte("#!/bin/sh\necho 2.1.331\n"),
		"shorter":       []byte("#!/bin/sh\n"),
		"longer":        []byte("#!/bin/sh\necho 2.1.330\nexit 0\n"),
	}
	for name, served := range cases {
		e := newEnv(t)
		e.site.AddVersion(t, "2.1.330", platform, []byte("#!/bin/sh\necho 2.1.330\n"))
		e.site.Set("/2.1.330/"+platform+"/claude", served)
		m, err := e.src.Manifest(context.Background(), "2.1.330")
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.src.Install(context.Background(), m)
		if !errors.Is(err, download.ErrIntegrity) || download.KindOf(err) != download.Content {
			t.Errorf("%s: err = %v", name, err)
		}
		if _, err := os.Stat(filepath.Dir(e.lay.ClaudeExe("2.1.330"))); !os.IsNotExist(err) {
			t.Errorf("%s: something was placed: %v", name, err)
		}
		if _, err := os.Stat(filepath.Dir(e.lay.ClaudeExe("2.1.330")) + ".partial"); !os.IsNotExist(err) {
			t.Errorf("%s: the partial download stayed: %v", name, err)
		}
		if v, _ := e.src.Versions(); len(v) != 0 {
			t.Errorf("%s: versions %q", name, v)
		}
		if len(e.logs.Find("test", "claude.download", "download_content", "")) != 1 {
			t.Errorf("%s: no warning for the failed download", name)
		}
	}
}

func TestInstallChecksAVersionInPlace(t *testing.T) {
	e := newEnv(t)
	e.site.AddVersion(t, "2.1.330", platform, []byte("good"))
	m, err := e.src.Manifest(context.Background(), "2.1.330")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(e.lay.ClaudeExe("2.1.330")), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.lay.ClaudeExe("2.1.330"), []byte("evil"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = e.src.Install(context.Background(), m)
	if !errors.Is(err, download.ErrIntegrity) || download.KindOf(err) != download.Local {
		t.Fatalf("err = %v, kind %q", err, download.KindOf(err))
	}
	if b, _ := os.ReadFile(e.lay.ClaudeExe("2.1.330")); string(b) != "evil" {
		t.Error("a version in place was replaced")
	}
}

func TestInstallRemovesAPartialLeftover(t *testing.T) {
	e := newEnv(t)
	e.site.AddVersion(t, "2.1.330", platform, []byte("good"))
	partial := filepath.Dir(e.lay.ClaudeExe("2.1.330")) + ".partial"
	if err := os.MkdirAll(partial, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partial, "claude"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _ := e.src.Manifest(context.Background(), "2.1.330")
	if _, err := e.src.Install(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.src.Versions(); !reflect.DeepEqual(v, []string{"2.1.330"}) {
		t.Errorf("versions %q", v)
	}
}

func TestInstallRefusesAManifestNotVerified(t *testing.T) {
	e := newEnv(t)
	m := download.Manifest{Version: "2.1.330", Platforms: map[string]download.Binary{platform: {Name: "claude", Checksum: "00", Size: 1}}}
	if _, err := e.src.Install(context.Background(), m); !errors.Is(err, download.ErrSignature) {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallRefusesBadEntries(t *testing.T) {
	sum := "76d48205c926c8a6978cfc2171b631bcd01e20bbadd085638bb2ec57bea91c5b"
	cases := map[string]map[string]any{
		"no entry for the platform": {"linux-x64": map[string]any{"binary": "claude", "checksum": sum, "size": 4}},
		"a path as name":            {platform: map[string]any{"binary": "../claude", "checksum": sum, "size": 4}},
		"no checksum":               {platform: map[string]any{"binary": "claude", "checksum": "abc", "size": 4}},
		"no size":                   {platform: map[string]any{"binary": "claude", "checksum": sum, "size": 0}},
		"a huge size":               {platform: map[string]any{"binary": "claude", "checksum": sum, "size": int64(1) << 40}},
	}
	for name, platforms := range cases {
		e := newEnv(t)
		e.site.AddManifest(t, "2.1.330", e.site.Key, map[string]any{"version": "2.1.330", "platforms": platforms})
		m, err := e.src.Manifest(context.Background(), "2.1.330")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.src.Install(context.Background(), m); !errors.Is(err, download.ErrRelease) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// The SHA-256 is right and the size is not: the manifest contradicts itself.
func TestAnExecutableOfAnotherSizeThanTheManifestListsIsRefused(t *testing.T) {
	exe := []byte("good")
	sum := sha256.Sum256(exe)
	for _, size := range []int{len(exe) - 1, len(exe) + 1} {
		e := newEnv(t)
		e.site.AddVersion(t, "2.1.330", platform, exe)
		e.site.AddManifest(t, "2.1.330", e.site.Key, map[string]any{"version": "2.1.330", "platforms": map[string]any{
			platform: map[string]any{"binary": "claude", "checksum": hex.EncodeToString(sum[:]), "size": size}}})
		m, err := e.src.Manifest(context.Background(), "2.1.330")
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "claude")
		if _, err := e.src.Download(context.Background(), m, path); !errors.Is(err, download.ErrIntegrity) || download.KindOf(err) != download.Content {
			t.Errorf("size %d: %v", size, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("size %d: the file was kept", size)
		}
	}
}

func TestInstallOfAMissingExecutable(t *testing.T) {
	e := newEnv(t)
	e.site.AddVersion(t, "2.1.330", platform, []byte("good"))
	e.site.Set("/2.1.330/"+platform+"/claude", nil)
	m, _ := e.src.Manifest(context.Background(), "2.1.330")
	if _, err := e.src.Install(context.Background(), m); download.KindOf(err) != download.Network {
		t.Fatalf("err = %v", err)
	}
}

func TestADownloadWithNoFirstByteIsAbandoned(t *testing.T) {
	e := newEnv(t)
	e.site.AddVersion(t, "2.1.330", platform, []byte("good"))
	m, _ := e.src.Manifest(context.Background(), "2.1.330")
	release := e.site.Hold("/2.1.330/" + platform + "/claude")
	defer release()
	errc := make(chan error, 1)
	go func() { _, err := e.src.Install(context.Background(), m); errc <- err }()
	e.clk.BlockUntil(1)
	e.clk.Advance(time.Minute)
	if err := <-errc; download.KindOf(err) != download.Network {
		t.Fatalf("err = %v, kind %q", err, download.KindOf(err))
	}
}

func TestAStalledDownloadIsAbandoned(t *testing.T) {
	e := newEnv(t)
	e.site.AddVersion(t, "2.1.330", platform, bytes.Repeat([]byte("x"), 4096))
	m, _ := e.src.Manifest(context.Background(), "2.1.330")
	sent := e.site.Stall("/2.1.330/"+platform+"/claude", 100)
	errc := make(chan error, 1)
	go func() { _, err := e.src.Install(context.Background(), m); errc <- err }()
	<-sent
	e.clk.BlockUntil(1)
	e.clk.Advance(2 * time.Minute)
	err := <-errc
	if download.KindOf(err) != download.Network {
		t.Fatalf("err = %v, kind %q", err, download.KindOf(err))
	}
	if _, serr := os.Stat(filepath.Dir(e.lay.ClaudeExe("2.1.330")) + ".partial"); !os.IsNotExist(serr) {
		t.Errorf("the partial download stayed: %v", serr)
	}
}

func TestOneInstallAtATime(t *testing.T) {
	e := newEnv(t)
	e.site.AddVersion(t, "2.1.330", platform, []byte("good"))
	e.site.AddVersion(t, "2.1.331", platform, []byte("also good"))
	m1, _ := e.src.Manifest(context.Background(), "2.1.330")
	m2, _ := e.src.Manifest(context.Background(), "2.1.331")
	release := e.site.Hold("/2.1.330/" + platform + "/claude")
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := e.src.Install(context.Background(), m1); err != nil {
			t.Error(err)
		}
	}()
	e.clk.BlockUntil(1) // the first install holds the lock and waits for its first byte
	// A second install waits for the lock a short time, then gives up.
	cfg := e.site.Config(t, e.lay, platform, e.clk, nil)
	cfg.LockWait = 100 * time.Millisecond
	second, err := download.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.Install(context.Background(), m2); !errors.Is(err, download.ErrBusy) {
		t.Errorf("a second install during a download: err = %v", err)
	}
	if err := e.src.Remove("2.1.330"); !errors.Is(err, download.ErrBusy) {
		t.Errorf("a remove during an install: err = %v", err)
	}
	release()
	wg.Wait()
	if _, err := e.src.Install(context.Background(), m2); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.src.Versions(); !reflect.DeepEqual(v, []string{"2.1.330", "2.1.331"}) {
		t.Errorf("versions %q", v)
	}
	if err := e.src.Remove("2.1.330"); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.src.Versions(); !reflect.DeepEqual(v, []string{"2.1.331"}) {
		t.Errorf("versions after the remove %q", v)
	}
}

func TestDownloadForARepair(t *testing.T) {
	e := newEnv(t)
	exe := []byte("the executable")
	e.site.AddVersion(t, "2.1.330", platform, exe)
	m, _ := e.src.Manifest(context.Background(), "2.1.330")
	path := filepath.Join(t.TempDir(), "claude")
	b, err := e.src.Download(context.Background(), m, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := download.Matches(path, b); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.src.Versions(); len(v) != 0 {
		t.Errorf("a repair download was placed: %q", v)
	}
	if err := os.WriteFile(path, []byte("the executablE"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := download.Matches(path, b); !errors.Is(err, download.ErrIntegrity) {
		t.Errorf("damaged content matched: %v", err)
	}
	if _, err := e.src.Download(context.Background(), m, path); download.KindOf(err) != download.Local {
		t.Errorf("a download over an existing file: %v", err)
	}
}

func TestVersionsListsOnlyInstalledVersions(t *testing.T) {
	e := newEnv(t)
	if v, err := e.src.Versions(); err != nil || len(v) != 0 {
		t.Fatalf("an empty data location: %q, %v", v, err)
	}
	for _, d := range []string{"2.1.330", "2.1.99", "2.1.331.partial", "notes", "2.1.400"} {
		if err := os.MkdirAll(filepath.Join(e.lay.ClaudeVersions(), d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []string{"2.1.330", "2.1.99", "2.1.331.partial"} {
		if err := os.WriteFile(filepath.Join(e.lay.ClaudeVersions(), v, "claude"), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if v, _ := e.src.Versions(); !reflect.DeepEqual(v, []string{"2.1.99", "2.1.330"}) {
		t.Errorf("versions %q", v)
	}
}

// A sweep holds the install lock only while it lists and deletes: a
// download that meets it waits for it instead of failing at once.
func TestAnInstallWaitsForASweepsShortHoldOfTheLock(t *testing.T) {
	e := newEnv(t)
	e.site.AddVersion(t, "2.1.330", platform, []byte("good"))
	m, _ := e.src.Manifest(context.Background(), "2.1.330")
	release, err := download.Lock(e.lay)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = clock.Sleep(context.Background(), clock.Real(), 200*time.Millisecond)
		release()
	}()
	if _, err := e.src.Install(context.Background(), m); err != nil {
		t.Fatalf("an install during a sweep's short hold: %v", err)
	}
}
