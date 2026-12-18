package releases

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/logx"
)

// The official release repository and the two hosts serving it.
const (
	OfficialRepo         = "KitSprout/nestbox"
	OfficialAPIBase      = "https://api.github.com"
	OfficialDownloadBase = "https://github.com"
)

// The limits of a release download.
const (
	// downloadSmallTimeout is the limit for a small file: the list, the
	// sums, the signature.
	downloadSmallTimeout = 60 * time.Second
	// downloadFirstByte is the executable's limit until its answer starts.
	downloadFirstByte = 60 * time.Second
	// downloadStall abandons an executable that receives no data this long.
	downloadStall = 2 * time.Minute
	// downloadRedirectsMax is the most redirects a download follows.
	downloadRedirectsMax = 10
)

// The size caps of what the site serves.
const (
	capList       = 4 << 20
	capSums       = 64 << 10
	capSig        = 4 << 10
	capExecutable = 256 << 20
)

const (
	sumsAsset = "SHA256SUMS"
	sigAsset  = "SHA256SUMS.sig"
)

// Why a release was refused, as nestbox_update_refused names it.
const (
	RefusedMissingAssets = "missing_assets" // no SHA256SUMS, signature or executable for this host
	RefusedUnsigned      = "unsigned"       // no signature line by a trusted key
	RefusedBadSignature  = "bad_signature"  // a trusted key's line does not verify
	RefusedHashMismatch  = "hash_mismatch"  // the executable differs from its signed line, twice
	RefusedUnreadable    = "unreadable"     // the executable does not say its version
)

var (
	// ErrNoRelease: the repository has no published release.
	ErrNoRelease = errors.New("no published release")
	// ErrDiffers: a repair download's bytes are not the recorded ones.
	ErrDiffers = errors.New("the download differs from the recorded SHA-256")
)

// RefusedError is a release that failed verification: nothing is placed.
type RefusedError struct {
	ID      int64
	Version string
	Reason  string
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("release v%s refused: %s", e.Version, e.Reason)
}

// Kind is what a failure was.
type Kind string

const (
	Network Kind = "network" // the site was not reached or did not serve
	Content Kind = "content" // the release is wrong: refused
	Local   Kind = "local"   // a fault of this host
)

type localError struct{ err error }

func (e *localError) Error() string { return e.err.Error() }
func (e *localError) Unwrap() error { return e.err }

// KindOf tells what a failed call was.
func KindOf(err error) Kind {
	var ref *RefusedError
	var le *localError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &ref):
		return Content
	case errors.As(err, &le):
		return Local
	}
	return Network
}

// Release is one published release.
type Release struct {
	ID      int64
	Version string
}

// Config says where releases come from. Zero Repo and bases mean the
// official ones; AllowHTTP permits http:// (a local test site only).
type Config struct {
	Repo, APIBase, DownloadBase string
	Keys                        []ed25519.PublicKey
	HTTP                        *http.Client // its transport is used when set
	AllowHTTP                   bool
	Clock                       clock.Clock
	Log                         *logx.Logger
}

// Source is one release repository with its trusted keys.
type Source struct {
	cfg  Config
	http *http.Client
}

// New returns the source cfg describes.
func New(cfg Config) (*Source, error) {
	if cfg.Clock == nil {
		return nil, errors.New("no clock")
	}
	if cfg.Repo == "" {
		cfg.Repo = OfficialRepo
	}
	if cfg.APIBase == "" {
		cfg.APIBase = OfficialAPIBase
	}
	if cfg.DownloadBase == "" {
		cfg.DownloadBase = OfficialDownloadBase
	}
	cfg.APIBase, cfg.DownloadBase = strings.TrimRight(cfg.APIBase, "/"), strings.TrimRight(cfg.DownloadBase, "/")
	for _, b := range []string{cfg.APIBase, cfg.DownloadBase} {
		u, err := url.Parse(b)
		if err != nil || !(u.Scheme == "https" || cfg.AllowHTTP && u.Scheme == "http") {
			return nil, fmt.Errorf("release site %q is not an https address", b)
		}
	}
	cfg.Log = cfg.Log.WithComp("releases")
	s := &Source{cfg: cfg}
	var tr http.RoundTripper
	if cfg.HTTP != nil && cfg.HTTP.Transport != nil {
		tr = cfg.HTTP.Transport
	} else {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.Proxy = http.ProxyFromEnvironment // the warden's own proxy variables
		tr = t
	}
	s.http = &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= downloadRedirectsMax {
			return fmt.Errorf("more than %d redirects", downloadRedirectsMax)
		}
		if req.URL.Scheme != "https" && !(cfg.AllowHTTP && req.URL.Scheme == "http") {
			return fmt.Errorf("a redirect to %s:// is refused", req.URL.Scheme)
		}
		return nil
	}}
	return s, nil
}

// Asset is this host's executable's name in a release.
func Asset() string { return "nestbox-" + runtime.GOOS + "-" + runtime.GOARCH }

func (s *Source) get(ctx context.Context, u string, api bool) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "nestbox")
	if api {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: HTTP %d", u, resp.StatusCode)
	}
	return resp, nil
}

// small reads one small answer whole within downloadSmallTimeout and limit.
func (s *Source) small(ctx context.Context, u string, api bool, limit int64) ([]byte, error) {
	ctx, cancel := clock.WithTimeout(ctx, s.cfg.Clock, downloadSmallTimeout)
	defer cancel()
	resp, err := s.get(ctx, u, api)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("GET %s: over its cap of %d bytes", u, limit)
	}
	return b, nil
}

type releaseInfo struct {
	ID         int64  `json:"id"`
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
	} `json:"assets"`
}

func (r releaseInfo) has(name string) bool {
	for _, a := range r.Assets {
		if a.Name == name {
			return true
		}
	}
	return false
}

// Latest is the highest published release: published, not a pre-release,
// tagged v<X.Y.Z>, compared by number (never the site's "latest" marker). A
// highest release lacking SHA256SUMS, its signature or this host's
// executable is refused, never passed over for a lower one.
func (s *Source) Latest(ctx context.Context) (Release, error) {
	body, err := s.small(ctx, s.cfg.APIBase+"/repos/"+s.cfg.Repo+"/releases?per_page=100", true, capList)
	if err != nil {
		return Release{}, err
	}
	var list []releaseInfo
	if err := json.Unmarshal(body, &list); err != nil {
		return Release{}, fmt.Errorf("the release list is not readable: %w", err)
	}
	var best *releaseInfo
	bestV := ""
	for i := range list {
		r := &list[i]
		v := strings.TrimPrefix(r.Tag, "v")
		if r.Draft || r.Prerelease || !strings.HasPrefix(r.Tag, "v") || !ValidVersion(v) {
			continue
		}
		if best == nil || Compare(v, bestV) > 0 {
			best, bestV = r, v
		}
	}
	if best == nil {
		return Release{}, ErrNoRelease
	}
	if !best.has(sumsAsset) || !best.has(sigAsset) || !best.has(Asset()) {
		return Release{}, &RefusedError{ID: best.ID, Version: bestV, Reason: RefusedMissingAssets}
	}
	return Release{ID: best.ID, Version: bestV}, nil
}

func (s *Source) assetURL(version, name string) string {
	return s.cfg.DownloadBase + "/" + s.cfg.Repo + "/releases/download/v" + version + "/" + name
}

var errMismatch = errors.New("the executable does not match its signed line")

// Fetch writes r's executable for this host to dest (new, 0755): the
// sums and their signature first, the signature verified before any line is
// read, then the executable, whose SHA-256 must equal its signed line. A
// mismatch fetches the whole set once more; a second one, or a signature
// that fails, refuses the release. It returns the SHA-256.
func (s *Source) Fetch(ctx context.Context, r Release, dest string) (string, error) {
	if !ValidVersion(r.Version) {
		return "", fmt.Errorf("%q is not a release version", r.Version)
	}
	for again := false; ; again = true {
		sum, err := s.fetchOnce(ctx, r, dest)
		if !errors.Is(err, errMismatch) {
			return sum, err
		}
		_ = os.Remove(dest)
		if again {
			return "", &RefusedError{ID: r.ID, Version: r.Version, Reason: RefusedHashMismatch}
		}
		s.cfg.Log.Warn("releases.fetch", "mismatch", "the executable does not match its signed line; fetching once more",
			"version", r.Version)
	}
}

// Signed fetches r's SHA256SUMS and its signature, verifies the signature
// before reading a line, and returns the signed SHA-256 of this host's
// executable. A file already on disk is used only when it matches it.
func (s *Source) Signed(ctx context.Context, r Release) (string, error) {
	sums, err := s.small(ctx, s.assetURL(r.Version, sumsAsset), false, capSums)
	if err != nil {
		return "", err
	}
	sig, err := s.small(ctx, s.assetURL(r.Version, sigAsset), false, capSig)
	if err != nil {
		return "", err
	}
	switch err := Verify(sig, r.Version, sums, s.cfg.Keys); {
	case errors.Is(err, ErrUnsigned):
		return "", &RefusedError{ID: r.ID, Version: r.Version, Reason: RefusedUnsigned}
	case err != nil:
		return "", &RefusedError{ID: r.ID, Version: r.Version, Reason: RefusedBadSignature}
	}
	want, ok := sumOf(sums, Asset())
	if !ok {
		return "", fmt.Errorf("%w: SHA256SUMS has no line for %s", errMismatch, Asset())
	}
	return want, nil
}

func (s *Source) fetchOnce(ctx context.Context, r Release, dest string) (string, error) {
	want, err := s.Signed(ctx, r)
	if err != nil {
		return "", err
	}
	got, err := s.download(ctx, r.Version, dest, "")
	if err != nil {
		return "", err
	}
	if got != want {
		return "", fmt.Errorf("%w: SHA-256 %s, signed %s", errMismatch, got, want)
	}
	return got, nil
}

// sumOf finds name's line in a SHA256SUMS file ("<hex>  <name>").
func sumOf(sums []byte, name string) (string, bool) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		h, n, ok := strings.Cut(sc.Text(), "  ")
		if ok && strings.TrimPrefix(n, "*") == name && len(h) == 64 {
			return strings.ToLower(h), true
		}
	}
	return "", false
}

// Repair fetches version's executable again and writes it to dest only if
// its SHA-256 is want, the one recorded when it was first placed; other
// bytes are ErrDiffers. The signature is not read: the recorded value was
// taken after verification.
func (s *Source) Repair(ctx context.Context, version, dest, want string) error {
	if !ValidVersion(version) {
		return fmt.Errorf("%q is not a release version", version)
	}
	_, err := s.download(ctx, version, dest, want)
	return err
}

// stallReader reads r and pushes the stall limit back after every read
// that got data.
type stallReader struct {
	r     io.Reader
	reset func()
}

func (i stallReader) Read(p []byte) (int, error) {
	n, err := i.r.Read(p)
	if n > 0 {
		i.reset()
	}
	return n, err
}

// download writes this host's executable of version to dest (new, 0755,
// synced) and returns its SHA-256; with want set, other bytes are not kept.
// No total time limit: downloadFirstByte until the answer starts, then
// downloadStall without data. A failed download leaves no file.
func (s *Source) download(ctx context.Context, version, dest, want string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := s.cfg.Clock.AfterFunc(downloadFirstByte, cancel)
	defer timer.Stop()
	resp, err := s.get(ctx, s.assetURL(version, Asset()), false)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	timer.Reset(downloadStall)
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return "", &localError{err}
	}
	fail := func(e error) (string, error) {
		f.Close()
		_ = os.Remove(dest)
		return "", e
	}
	h := sha256.New()
	body := stallReader{r: io.LimitReader(resp.Body, capExecutable+1), reset: func() { timer.Reset(downloadStall) }}
	n, err := io.Copy(io.MultiWriter(f, h), body)
	var pe *os.PathError
	switch {
	case err != nil && errors.As(err, &pe):
		return fail(&localError{err})
	case err != nil:
		return fail(fmt.Errorf("download of %s v%s broke or stalled: %w", Asset(), version, err))
	case n > capExecutable:
		return fail(fmt.Errorf("%s v%s is over its cap of %d bytes", Asset(), version, capExecutable))
	case n == 0:
		return fail(fmt.Errorf("%s v%s is empty", Asset(), version))
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if want != "" && sum != want {
		return fail(fmt.Errorf("%w: %s, recorded %s", ErrDiffers, sum, want))
	}
	if err := f.Chmod(0o755); err != nil { // the umask may have taken bits off
		return fail(&localError{err})
	}
	if err := f.Sync(); err != nil {
		return fail(&localError{err})
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(dest)
		return "", &localError{err}
	}
	return sum, nil
}
