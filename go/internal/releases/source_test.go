package releases_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/clock"
	"nestbox/internal/fakerelease"
	"nestbox/internal/releases"
)

func source(t *testing.T, site *fakerelease.NestboxSite) *releases.Source {
	t.Helper()
	s, err := releases.New(releases.Config{Repo: fakerelease.NestboxRepo, APIBase: site.URL, DownloadBase: site.URL,
		Keys: []ed25519.PublicKey{site.Pub}, Client: site.Downloads(t, clock.Real())})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// read reads what the highest release on the site signs about itself.
func read(t *testing.T, s *releases.Source) (releases.Contents, error) {
	t.Helper()
	list, err := s.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s.Read(context.Background(), list[0])
}

func refusedFor(err error) string {
	var ref *releases.RefusedError
	if !errors.As(err, &ref) {
		return ""
	}
	return ref.Reason
}

func shaOf(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestThePublishedVersionsAreListedByNumberWhateverTheSitesOrder(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.Publish("1.9.0", []byte("a"))
	site.Publish("1.10.0", []byte("b"))
	site.Publish("1.2.0", []byte("c"))
	site.Publish("2.0.0", []byte("d"))
	site.Prerelease("2.0.0")
	list, err := source(t, site).List(context.Background())
	var got []string
	for _, r := range list {
		got = append(got, r.Version)
	}
	if err != nil || !slices.Equal(got, []string{"1.10.0", "1.9.0", "1.2.0"}) {
		t.Fatalf("the list %v, %v", got, err)
	}
}

func TestNoPublishedReleaseIsErrNoRelease(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	if _, err := source(t, site).List(context.Background()); !errors.Is(err, releases.ErrNoRelease) {
		t.Fatalf("err = %v", err)
	}
}

func TestAReleaseMissingItsSignatureIsRefused(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.PublishAssets("1.1.0", map[string][]byte{fakerelease.Asset(): []byte("b"), "SHA256SUMS": []byte("x")})
	_, err := read(t, source(t, site))
	var ref *releases.RefusedError
	if !errors.As(err, &ref) || ref.Version != "1.1.0" || ref.Reason != releases.RefusedMissingAssets {
		t.Fatalf("err = %v", err)
	}
	if releases.KindOf(err) != releases.Content {
		t.Fatalf("kind %s", releases.KindOf(err))
	}
}

func TestAVerifiedReleaseIsWrittenWithItsSHA256(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	exe := []byte("#!/bin/sh\necho nestbox 1.0.0\n")
	site.Publish("1.0.0", exe)
	src := source(t, site)
	c, err := read(t, src)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "nestbox")
	sum, err := src.Fetch(context.Background(), c, dest)
	if err != nil || sum != shaOf(exe) {
		t.Fatalf("fetch = %s, %v", sum, err)
	}
	got, _ := os.ReadFile(dest)
	fi, _ := os.Stat(dest)
	if string(got) != string(exe) || fi.Mode().Perm() != 0o755 {
		t.Fatalf("file %q mode %v", got, fi.Mode())
	}
}

func TestAReleaseSignedByAnotherKeyOrWronglyIsRefusedBeforeItsExecutable(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		sig          func(site, other *fakerelease.NestboxSite, sums []byte) []byte
	}{
		{"another key", releases.RefusedUnsigned, func(_, o *fakerelease.NestboxSite, sums []byte) []byte {
			return []byte(releases.SigLine(o.Priv, "1.0.0", sums) + "\n")
		}},
		{"wrong signature", releases.RefusedBadSignature, func(s, _ *fakerelease.NestboxSite, sums []byte) []byte {
			return []byte(releases.SigLine(s.Priv, "9.9.9", sums) + "\n")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			site, other := fakerelease.NewNestbox(t), fakerelease.NewNestbox(t)
			exe := []byte("x")
			sums := fakerelease.Sums(map[string][]byte{fakerelease.Asset(): exe})
			site.PublishAssets("1.0.0", map[string][]byte{fakerelease.Asset(): exe, "SHA256SUMS": sums,
				"SHA256SUMS.sig": c.sig(site, other, sums)})
			if _, err := read(t, source(t, site)); refusedFor(err) != c.reason {
				t.Fatalf("err = %v", err)
			}
			if site.Hits("1.0.0", fakerelease.Asset()) != 0 {
				t.Fatal("the executable was fetched before the signature verified")
			}
		})
	}
}

func TestAnExecutableNotMatchingItsSignedLineIsFetchedOnceMoreThenRefused(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.Publish("1.0.0", []byte("good"))
	site.SetAsset("1.0.0", fakerelease.Asset(), []byte("evil"))
	src := source(t, site)
	c, err := read(t, src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Fetch(context.Background(), c, filepath.Join(t.TempDir(), "nestbox")); refusedFor(err) != releases.RefusedHashMismatch {
		t.Fatalf("err = %v", err)
	}
	if n := site.Hits("1.0.0", fakerelease.Asset()); n != 2 {
		t.Fatalf("executable fetched %d times", n)
	}
}

func TestAReleaseReplacedAfterItWasReadIsFetchedByWhatItSignsNow(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.Publish("1.0.0", []byte("before"))
	src := source(t, site)
	c, err := read(t, src)
	if err != nil {
		t.Fatal(err)
	}
	site.Publish("1.0.0", []byte("after"))
	dest := filepath.Join(t.TempDir(), "nestbox")
	sum, err := src.Fetch(context.Background(), c, dest)
	if b, _ := os.ReadFile(dest); err != nil || sum != shaOf([]byte("after")) || string(b) != "after" {
		t.Fatalf("%q with the SHA-256 %s, %v", b, sum, err)
	}
}

// The release has no release.json, as an installed version's may have none.
func TestARepairFetchKeepsOnlyTheRecordedBytes(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.PublishSigned("1.0.0", map[string][]byte{fakerelease.Asset(): []byte("good")})
	src := source(t, site)
	dir := t.TempDir()
	if err := src.Repair(context.Background(), "1.0.0", filepath.Join(dir, "a"), shaOf([]byte("good"))); err != nil {
		t.Fatal(err)
	}
	err := src.Repair(context.Background(), "1.0.0", filepath.Join(dir, "b"), shaOf([]byte("other")))
	if !errors.Is(err, releases.ErrDiffers) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "b")); !os.IsNotExist(err) {
		t.Fatal("other bytes were kept")
	}
}

func info(version string) releases.Info {
	return releases.Info{Version: version, MinimumCompatible: version, ConvertsFrom: "0.9.0", Reads: map[string]int{"database": 1}}
}

func TestAReleaseThatDescribesItselfNamesItsExecutable(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.PublishInfo(info("1.0.0"), []byte("exe"))
	src := source(t, site)
	c, err := read(t, src)
	if err != nil || c.File != fakerelease.Named("1.0.0") || c.SHA != shaOf([]byte("exe")) || c.Info == nil ||
		c.Info.MinimumCompatible != "1.0.0" {
		t.Fatalf("%+v, %v", c, err)
	}
	dest := filepath.Join(t.TempDir(), "nestbox")
	if _, err := src.Fetch(context.Background(), c, dest); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "exe" {
		t.Fatalf("fetched %q", b)
	}
}

// Each site holds a good release.json but for one thing.
func TestAReleaseWhoseDescriptionIsWrongIsRefused(t *testing.T) {
	const v = "1.0.0"
	good := func(t *testing.T) map[string][]byte {
		i := info(v)
		i.Schema, i.Files = 1, map[string]string{runtime.GOOS + "-" + runtime.GOARCH: "exe"}
		b, err := json.Marshal(i)
		if err != nil {
			t.Fatal(err)
		}
		return map[string][]byte{releases.InfoAsset: b, "exe": []byte("x")}
	}
	change := func(from, to string) func(*testing.T, *fakerelease.NestboxSite) {
		return func(t *testing.T, s *fakerelease.NestboxSite) {
			f := good(t)
			was := string(f[releases.InfoAsset])
			f[releases.InfoAsset] = []byte(strings.Replace(was, from, to, 1))
			if string(f[releases.InfoAsset]) == was {
				t.Fatalf("%s is not in %s", from, was)
			}
			s.PublishSigned(v, f)
		}
	}
	for _, c := range []struct {
		name, reason string
		publish      func(*testing.T, *fakerelease.NestboxSite)
	}{
		{"as it should be", "", func(t *testing.T, s *fakerelease.NestboxSite) { s.PublishSigned(v, good(t)) }},
		{"a field this version does not know", "", change(`{"schema"`, `{"later":{"a":[1]},"schema"`)},
		{"other bytes than the signed ones", releases.RefusedInfo, func(t *testing.T, s *fakerelease.NestboxSite) {
			f := good(t)
			s.PublishSigned(v, f)
			s.SetAsset(v, releases.InfoAsset, append(f[releases.InfoAsset], '\n'))
		}},
		{"no line in the sums", releases.RefusedInfo, func(t *testing.T, s *fakerelease.NestboxSite) {
			f := good(t)
			s.PublishSigned(v, map[string][]byte{"exe": f["exe"]})
			s.SetAsset(v, releases.InfoAsset, f[releases.InfoAsset])
		}},
		{"none at all", releases.RefusedNoSuchVersion, func(t *testing.T, s *fakerelease.NestboxSite) {
			s.PublishSigned(v, map[string][]byte{fakerelease.Asset(): []byte("x")})
		}},
		{"signed but not there", releases.RefusedMissingAssets, func(t *testing.T, s *fakerelease.NestboxSite) {
			f := good(t)
			f[fakerelease.Asset()] = []byte("x")
			s.PublishSigned(v, f)
			s.SetAsset(v, releases.InfoAsset, nil)
		}},
		{"of another version", releases.RefusedInfo, change(`"version":"1.0.0"`, `"version":"1.0.1"`)},
		{"not readable", releases.RefusedInfo, change(`{"schema"`, `"schema"`)},
		{"too large", releases.RefusedInfo, change(`{"schema"`, `{"later":"`+strings.Repeat("x", 64<<10)+`","schema"`)},
		{"no file for this host", releases.RefusedMissingAssets, change(runtime.GOOS+"-"+runtime.GOARCH, "plan9-mips")},
		{"a file that is not there", releases.RefusedMissingAssets, change(`"exe"`, `"another"`)},
		{"unsigned", releases.RefusedUnsigned, func(t *testing.T, s *fakerelease.NestboxSite) {
			s.PublishSigned(v, good(t))
			s.SetAsset(v, "SHA256SUMS.sig", []byte("ed25519 0000000000000000 AAAA\n"))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			site := fakerelease.NewNestbox(t)
			c.publish(t, site)
			got, err := read(t, source(t, site))
			if refusedFor(err) != c.reason || (err == nil) != (c.reason == "") {
				t.Fatalf("%+v, %v; want refused for %q", got, err, c.reason)
			}
			if err != nil && releases.KindOf(err) != releases.Content {
				t.Errorf("the failure's kind is %s", releases.KindOf(err))
			}
		})
	}
}

func TestAReleaseDescriptionThatIsNotServedIsAFailureOfTheSite(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.PublishInfo(info("1.0.0"), []byte("exe"))
	src := source(t, site)
	list, err := src.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	site.SetAsset("1.0.0", releases.InfoAsset, nil) // listed a moment ago
	if _, err := src.Read(context.Background(), list[0]); err == nil || releases.KindOf(err) != releases.Network {
		t.Fatalf("err = %v, of the kind %s", err, releases.KindOf(err))
	}
}

func TestARepairFindsTheExecutableByTheNameItsReleaseGives(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.PublishInfo(info("1.0.0"), []byte("good"))
	src := source(t, site)
	dest := filepath.Join(t.TempDir(), "nestbox")
	if err := src.Repair(context.Background(), "1.0.0", dest, shaOf([]byte("good"))); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "good" {
		t.Fatalf("fetched %q", b)
	}
	site.SetAsset("1.0.0", "SHA256SUMS.sig", []byte("ed25519 0000000000000000 AAAA\n"))
	os.Remove(dest)
	if err := src.Repair(context.Background(), "1.0.0", dest, shaOf([]byte("good"))); refusedFor(err) != releases.RefusedUnsigned {
		t.Fatalf("a name was taken from an unsigned release: %v", err)
	}
}
