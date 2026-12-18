package releases_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/clock"
	"nestbox/internal/fakerelease"
	"nestbox/internal/releases"
)

func source(t *testing.T, site *fakerelease.NestboxSite) *releases.Source {
	t.Helper()
	s, err := releases.New(releases.Config{Repo: fakerelease.NestboxRepo, APIBase: site.URL, DownloadBase: site.URL,
		Keys: []ed25519.PublicKey{site.Pub}, AllowHTTP: true, Clock: clock.Real()})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func shaOf(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestTheHighestPublishedVersionIsOfferedWhateverTheListOrder(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.Publish("1.9.0", []byte("a"))
	site.Publish("1.10.0", []byte("b"))
	site.Publish("1.2.0", []byte("c"))
	site.Publish("2.0.0", []byte("d"))
	site.Prerelease("2.0.0")
	r, err := source(t, site).Latest(context.Background())
	if err != nil || r.Version != "1.10.0" {
		t.Fatalf("latest = %+v, %v", r, err)
	}
}

func TestNoPublishedReleaseIsErrNoRelease(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	if _, err := source(t, site).Latest(context.Background()); !errors.Is(err, releases.ErrNoRelease) {
		t.Fatalf("err = %v", err)
	}
}

func TestAHighestReleaseMissingItsSignatureIsRefusedNotPassedOver(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.Publish("1.0.0", []byte("a"))
	site.PublishAssets("1.1.0", map[string][]byte{fakerelease.Asset(): []byte("b"), "SHA256SUMS": []byte("x")})
	_, err := source(t, site).Latest(context.Background())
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
	r, err := src.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "nestbox")
	sum, err := src.Fetch(context.Background(), r, dest)
	if err != nil || sum != shaOf(exe) {
		t.Fatalf("fetch = %s, %v", sum, err)
	}
	got, _ := os.ReadFile(dest)
	fi, _ := os.Stat(dest)
	if string(got) != string(exe) || fi.Mode().Perm() != 0o755 {
		t.Fatalf("file %q mode %v", got, fi.Mode())
	}
}

func TestAReleaseSignedByAnotherKeyOrWronglyIsRefusedAndNothingIsWritten(t *testing.T) {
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
			src := source(t, site)
			r, err := src.Latest(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(t.TempDir(), "nestbox")
			_, err = src.Fetch(context.Background(), r, dest)
			var ref *releases.RefusedError
			if !errors.As(err, &ref) || ref.Reason != c.reason {
				t.Fatalf("err = %v", err)
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatal("a file was written")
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
	r, _ := src.Latest(context.Background())
	_, err := src.Fetch(context.Background(), r, filepath.Join(t.TempDir(), "nestbox"))
	var ref *releases.RefusedError
	if !errors.As(err, &ref) || ref.Reason != releases.RefusedHashMismatch {
		t.Fatalf("err = %v", err)
	}
	if n := site.Hits("1.0.0", fakerelease.Asset()); n != 2 {
		t.Fatalf("executable fetched %d times", n)
	}
}

func TestARepairFetchKeepsOnlyTheRecordedBytes(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.Publish("1.0.0", []byte("good"))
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

func TestPlainHTTPIsRefusedUnlessAllowed(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.Publish("1.0.0", []byte("a"))
	s, err := releases.New(releases.Config{Repo: fakerelease.NestboxRepo, APIBase: site.URL, DownloadBase: site.URL,
		Keys: []ed25519.PublicKey{site.Pub}, Clock: clock.Real()})
	if err == nil {
		_, err = s.Latest(context.Background())
	}
	if err == nil {
		t.Fatal("an http base was used")
	}
}

func TestSignedGivesTheVerifiedLineOfThisHostsExecutable(t *testing.T) {
	site := fakerelease.NewNestbox(t)
	site.Publish("1.0.0", []byte("exe"))
	s := source(t, site)
	r, err := s.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Signed(context.Background(), r)
	if err != nil || got != shaOf([]byte("exe")) {
		t.Fatalf("signed %q, %v", got, err)
	}
}
