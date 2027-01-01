package fakerelease

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"nestbox/internal/clock"
	"nestbox/internal/download"
	"nestbox/internal/releases"
)

// NestboxRepo is the repository the stand-in site serves.
const NestboxRepo = "test/nestbox"

// NestboxSite is nestbox's own release site on a local test server: the
// releases API's list and each release's assets (executables, a release.json,
// SHA256SUMS and its signature by a throwaway key), under one base for both
// hosts.
type NestboxSite struct {
	*httptest.Server
	Pub  ed25519.PublicKey
	Priv ed25519.PrivateKey

	mu       sync.Mutex
	releases map[string]*nestboxRelease
	nextID   int64
	hits     map[string]int
	hold     map[string]chan struct{}
}

type nestboxRelease struct {
	id         int64
	prerelease bool
	assets     map[string][]byte
}

// NewNestbox starts an empty site; the test's cleanup stops it.
func NewNestbox(t testing.TB) *NestboxSite {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := &NestboxSite{Pub: pub, Priv: priv, releases: map[string]*nestboxRelease{}, nextID: 100, hits: map[string]int{}, hold: map[string]chan struct{}{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// Downloads is the client that reads this site, plain http included.
func (s *NestboxSite) Downloads(t testing.TB, clk clock.Clock) *download.Client {
	t.Helper()
	c, err := download.NewClient(download.ClientConfig{HTTP: s.Client(), AllowHTTP: true, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// KeyBase64 is the site's public key in the form the release tool prints.
func (s *NestboxSite) KeyBase64() string { return base64.StdEncoding.EncodeToString(s.Pub) }

// Asset is this host's executable's asset name in a release without a
// release.json.
func Asset() string { return "nestbox-" + platform }

// platform is this host's as a release.json names it.
const platform = runtime.GOOS + "-" + runtime.GOARCH

// Named is the asset name of this host's executable in a release made of this
// program as version, which only its release.json tells.
func Named(version string) string { return releases.AssetName(version, platform) }

// Publish publishes version with exe as this host's executable under Asset's
// name, and a release.json by which every version comes to it with its
// services running.
func (s *NestboxSite) Publish(version string, exe []byte) {
	s.PublishInfo(releases.Info{Version: version, MinimumCompatible: "0.0.0", ConvertsFrom: "0.0.0",
		Reads: map[string]int{"database": 1}, Files: map[string]string{platform: Asset()}}, exe)
}

// PublishInfo publishes info.Version with a release.json that says info and
// exe as this host's executable, under the name info gives it. An info that
// names no files gives it Named's, one without a schema has the schema 1.
func (s *NestboxSite) PublishInfo(info releases.Info, exe []byte) {
	if info.Files == nil {
		info.Files = map[string]string{platform: Named(info.Version)}
	}
	if info.Schema == 0 {
		info.Schema = 1
	}
	b, err := json.Marshal(info)
	if err != nil {
		panic(err)
	}
	files := map[string][]byte{releases.InfoAsset: b}
	if name := info.Files[platform]; name != "" {
		files[name] = exe
	}
	s.PublishSigned(info.Version, files)
}

// PublishSigned publishes version with these files, the SHA256SUMS over them
// and a signature by the site's key.
func (s *NestboxSite) PublishSigned(version string, files map[string][]byte) {
	assets := maps.Clone(files)
	sums := Sums(files)
	assets["SHA256SUMS"], assets["SHA256SUMS.sig"] = sums, []byte(releases.SigLine(s.Priv, version, sums)+"\n")
	s.PublishAssets(version, assets)
}

// Withdraw takes version off the site.
func (s *NestboxSite) Withdraw(version string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.releases, version)
}

// PublishAssets publishes version with exactly these assets.
func (s *NestboxSite) PublishAssets(version string, assets map[string][]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	s.releases[version] = &nestboxRelease{id: s.nextID, assets: assets}
}

// SetAsset replaces one asset of a published version; a nil body takes it
// away.
func (s *NestboxSite) SetAsset(version, name string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if body == nil {
		delete(s.releases[version].assets, name)
		return
	}
	s.releases[version].assets[name] = body
}

// Prerelease marks version as a pre-release.
func (s *NestboxSite) Prerelease(version string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases[version].prerelease = true
}

// Sums is a SHA256SUMS file of the files, in the shasum format.
func Sums(files map[string][]byte) []byte {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		sum := sha256.Sum256(files[n])
		fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(sum[:]), n)
	}
	return []byte(b.String())
}

// Hits is how many requests asked for an asset of version.
func (s *NestboxSite) Hits(version, name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[version+"/"+name]
}

// Hold makes the requests for an asset of version wait, counted and before any answer, until
// release is called or the request ends.
func (s *NestboxSite) Hold(version, name string) (release func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan struct{})
	s.hold[version+"/"+name] = ch
	return sync.OnceFunc(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.hold, version+"/"+name)
		close(ch)
	})
}

func (s *NestboxSite) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := r.URL.Path
	switch {
	case p == "/repos/"+NestboxRepo+"/releases":
		type asset struct {
			Name string `json:"name"`
			Size int    `json:"size"`
		}
		type rel struct {
			ID         int64   `json:"id"`
			Tag        string  `json:"tag_name"`
			Prerelease bool    `json:"prerelease"`
			Assets     []asset `json:"assets"`
		}
		list := []rel{}
		for v, x := range s.releases {
			e := rel{ID: x.id, Tag: "v" + v, Prerelease: x.prerelease}
			for n, body := range x.assets {
				e.Assets = append(e.Assets, asset{n, len(body)})
			}
			list = append(list, e)
		}
		_ = json.NewEncoder(w).Encode(list)
	case p == "/repos/"+NestboxRepo:
		_, _ = w.Write([]byte("{}"))
	case strings.HasPrefix(p, "/"+NestboxRepo+"/releases/download/v"):
		rest := strings.TrimPrefix(p, "/"+NestboxRepo+"/releases/download/v")
		v, name, _ := strings.Cut(rest, "/")
		s.hits[v+"/"+name]++
		if ch := s.hold[v+"/"+name]; ch != nil {
			s.mu.Unlock()
			select {
			case <-ch:
			case <-r.Context().Done():
			}
			s.mu.Lock()
		}
		x := s.releases[v]
		if x == nil || x.assets[name] == nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(x.assets[name])
	default:
		http.NotFound(w, r)
	}
}
