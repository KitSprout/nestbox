// Package fakerelease stands in for the release sites in tests: Claude Code's
// (ClaudeSite) and nestbox's own (NestboxSite).
package fakerelease

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"

	"nestbox/internal/clock"
	"nestbox/internal/download"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// ClaudeSite is Claude Code's release site on a local test server: channels
// that name a version, and for each published version a manifest signed by a
// throwaway key, its signature, and the executable it lists.
type ClaudeSite struct {
	*httptest.Server
	Key *openpgp.Entity // the key Config pins

	mu      sync.Mutex
	files   map[string][]byte
	once    map[string][]byte // served in the place of files, one time
	hits    map[string]int
	hold    map[string]chan struct{} // requests for a path wait until closed
	partial map[string]int           // serve this many bytes, then hold the rest
	sent    map[string]chan struct{} // closed once a partial answer was sent
}

// NewClaude starts an empty site; the test's cleanup stops it.
func NewClaude(t testing.TB) *ClaudeSite {
	t.Helper()
	s := &ClaudeSite{Key: NewKey(t, "release"), files: map[string][]byte{}, once: map[string][]byte{}, hits: map[string]int{},
		hold: map[string]chan struct{}{}, partial: map[string]int{}, sent: map[string]chan struct{}{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *ClaudeSite) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.hits[r.URL.Path]++
	wait := s.hold[r.URL.Path]
	body, ok := s.files[r.URL.Path]
	if b, damaged := s.once[r.URL.Path]; damaged {
		body, ok = b, true
		delete(s.once, r.URL.Path)
	}
	cut, isPartial := s.partial[r.URL.Path]
	sent := s.sent[r.URL.Path]
	s.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-r.Context().Done():
			return
		}
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	if isPartial {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body[:cut])
		w.(http.Flusher).Flush()
		close(sent)
		<-r.Context().Done()
		return
	}
	_, _ = w.Write(body)
}

// Config is a download configuration for this site with its key pinned,
// installing into l.
func (s *ClaudeSite) Config(t testing.TB, l layout.Layout, platform string, clk clock.Clock, log *logx.Logger) download.Config {
	t.Helper()
	return download.Config{BaseURL: s.URL, Key: ArmoredPublicKey(t, s.Key), Fingerprint: Fingerprint(s.Key),
		Platform: platform, Layout: l, HTTP: s.Client(), AllowHTTP: true, Clock: clk, Log: log}
}

// SetChannel makes channel name version; "" removes it.
func (s *ClaudeSite) SetChannel(channel, version string) {
	if version == "" {
		s.Set("/"+channel, nil)
		return
	}
	s.Set("/"+channel, []byte(version+"\n"))
}

// AddVersion publishes version: exe as platform's executable, a manifest
// that lists it with its SHA-256 and size, and the manifest's detached
// signature by the site's key.
func (s *ClaudeSite) AddVersion(t testing.TB, version, platform string, exe []byte) {
	t.Helper()
	s.AddVersionSignedBy(t, version, platform, exe, s.Key)
}

// AddVersionSignedBy is AddVersion with the manifest signed by key.
func (s *ClaudeSite) AddVersionSignedBy(t testing.TB, version, platform string, exe []byte, key *openpgp.Entity) {
	t.Helper()
	sum := sha256.Sum256(exe)
	s.AddManifest(t, version, key, map[string]any{"version": version, "commit": "test", "buildDate": "2026-11-20T00:00:00Z",
		"platforms": map[string]any{platform: map[string]any{"binary": "claude", "checksum": hex.EncodeToString(sum[:]), "size": len(exe)}}})
	s.Set("/"+version+"/"+platform+"/claude", exe)
}

// AddManifest publishes doc as version's manifest, signed by key.
func (s *ClaudeSite) AddManifest(t testing.TB, version string, key *openpgp.Entity, doc map[string]any) {
	t.Helper()
	manifest, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	s.Set("/"+version+"/manifest.json", manifest)
	s.Set("/"+version+"/manifest.json.sig", Sign(t, key, manifest))
}

// Set serves body at path; nil removes it.
func (s *ClaudeSite) Set(path string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if body == nil {
		delete(s.files, path)
		return
	}
	s.files[path] = body
}

// SetOnce serves body at path to the next request alone.
func (s *ClaudeSite) SetOnce(path string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.once[path] = body
}

// Get is what the site serves at path.
func (s *ClaudeSite) Get(path string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files[path]
}

// Hold makes requests for path wait, before any answer, until release is
// called or the request ends.
func (s *ClaudeSite) Hold(path string) (release func()) {
	ch := make(chan struct{})
	s.mu.Lock()
	s.hold[path] = ch
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			if s.hold[path] == ch {
				delete(s.hold, path)
			}
			s.mu.Unlock()
			close(ch)
		})
	}
}

// Stall makes the site answer path with its full length announced but only
// the first n bytes sent, then nothing until the request ends. The returned
// channel is closed once those bytes were sent.
func (s *ClaudeSite) Stall(path string, n int) <-chan struct{} {
	ch := make(chan struct{})
	s.mu.Lock()
	s.partial[path] = n
	s.sent[path] = ch
	s.mu.Unlock()
	return ch
}

// Hits is how many requests asked for path.
func (s *ClaudeSite) Hits(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[path]
}

// AllHits is how many requests were made at all.
func (s *ClaudeSite) AllHits() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, hits := range s.hits {
		n += hits
	}
	return n
}

// NewKey makes a throwaway Ed25519 OpenPGP key, quick to generate.
func NewKey(t testing.TB, name string) *openpgp.Entity {
	t.Helper()
	e, err := openpgp.NewEntity(name, "", name+"@example.com", &packet.Config{Algorithm: packet.PubKeyAlgoEdDSA})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// Sign makes a detached binary signature of data by key.
func Sign(t testing.TB, key *openpgp.Entity, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := openpgp.DetachSign(&buf, key, bytes.NewReader(data), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// SignArmored makes a detached armored signature of data by key.
func SignArmored(t testing.TB, key *openpgp.Entity, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := openpgp.ArmoredDetachSign(&buf, key, bytes.NewReader(data), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// ArmoredPublicKey is key's public part, armored as the published key is.
func ArmoredPublicKey(t testing.TB, key *openpgp.Entity) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := armor.Encode(&buf, openpgp.PublicKeyType, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := key.Serialize(w); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Fingerprint is key's primary-key fingerprint in upper-case hex.
func Fingerprint(key *openpgp.Entity) string {
	return strings.ToUpper(hex.EncodeToString(key.PrimaryKey.Fingerprint))
}
