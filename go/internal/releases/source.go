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
	"slices"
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
	//
	//nestbox:fixed download_small_timeout
	downloadSmallTimeout = 60 * time.Second
	// downloadFirstByte is the executable's limit until its answer starts.
	//
	//nestbox:fixed download_first_byte
	downloadFirstByte = 60 * time.Second
	// downloadStall abandons an executable that receives no data this long.
	//
	//nestbox:fixed download_stall
	downloadStall = 2 * time.Minute
	// downloadRedirectsMax is the most redirects a download follows.
	//
	//nestbox:fixed download_redirects_max
	downloadRedirectsMax = 10
)

// The size caps of what the site serves: the list, the sums, release.json, the
// signature and the executable.
//
//nestbox:fixed release_size_caps
const (
	capList       = 4 << 20
	capSums       = 64 << 10
	capInfo       = 64 << 10
	capSig        = 4 << 10
	capExecutable = 256 << 20
)

const (
	sumsAsset = "SHA256SUMS"
	sigAsset  = "SHA256SUMS.sig"
)

// Why a release was refused, as nestbox_update_refused names it.
const (
	RefusedMissingAssets = "missing_assets"  // no SHA256SUMS, signature or executable for this host
	RefusedInfo          = "release_info"    // its release.json is not the signed one or does not describe it
	RefusedNoSuchVersion = "no_such_version" // it has no release.json: it is older than any version that is come to by one
	RefusedUnsigned      = "unsigned"        // no signature line by a trusted key
	RefusedBadSignature  = "bad_signature"   // a trusted key's line does not verify
	RefusedHashMismatch  = "hash_mismatch"   // the executable differs from its signed line, twice
	RefusedUnreadable    = "unreadable"      // the executable does not say its version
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

	assets map[string]int64 // the sizes of its files by their names; nil when not known
}

// lacks says whether the release is known to have no file of this name.
func (r Release) lacks(name string) bool { return r.assets != nil && !r.has(name) }

func (r Release) has(name string) bool { _, ok := r.assets[name]; return ok }

// Described says whether the release is listed with a release.json.
func (r Release) Described() bool { return r.has(InfoAsset) }

func (r Release) refused(reason string) *RefusedError {
	return &RefusedError{ID: r.ID, Version: r.Version, Reason: reason}
}

// Contents is what a release signs about itself.
type Contents struct {
	Release
	// Info is its release.json.
	Info *Info
	// File is the name of this host's executable, SHA its signed SHA-256.
	File, SHA string
	// Size is its size as the site gives it; 0 when not known.
	Size int64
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

// platform is this host's as a release.json names it.
const platform = runtime.GOOS + "-" + runtime.GOARCH

// Asset is this host's executable's name in a release without a
// release.json, which only a repair fetches; one that has it names its files
// itself.
func Asset() string { return FormerAsset(platform) }

// errNotFound: the site has no such file. errOverCap: a file is larger than
// one of its kind may be.
var (
	errNotFound = errors.New("not on the site")
	errOverCap  = errors.New("over its cap")
)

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
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("GET %s: HTTP %d: %w", u, resp.StatusCode, errNotFound)
		}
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
		return nil, fmt.Errorf("GET %s: %w of %d bytes", u, errOverCap, limit)
	}
	return b, nil
}

type listed struct {
	ID         int64  `json:"id"`
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

// List is every published release, the highest first: published, not a
// pre-release, tagged v<X.Y.Z>, compared by number (never the site's "latest"
// marker). Whether a release can be used, Read says.
func (s *Source) List(ctx context.Context) ([]Release, error) {
	body, err := s.small(ctx, s.cfg.APIBase+"/repos/"+s.cfg.Repo+"/releases?per_page=100", true, capList)
	if err != nil {
		return nil, err
	}
	var list []listed
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("the release list is not readable: %w", err)
	}
	var out []Release
	for _, l := range list {
		v, tagged := strings.CutPrefix(l.Tag, "v")
		if l.Draft || l.Prerelease || !tagged || !ValidVersion(v) {
			continue
		}
		r := Release{ID: l.ID, Version: v, assets: map[string]int64{}}
		for _, a := range l.Assets {
			r.assets[a.Name] = a.Size
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil, ErrNoRelease
	}
	slices.SortStableFunc(out, func(a, b Release) int { return Compare(b.Version, a.Version) })
	return out, nil
}

func (s *Source) assetURL(version, name string) string {
	return s.cfg.DownloadBase + "/" + s.cfg.Repo + "/releases/download/v" + version + "/" + name
}

// Page is the address of version's page on the site, where a user downloads it.
func (s *Source) Page(version string) string {
	return s.cfg.DownloadBase + "/" + s.cfg.Repo + "/releases/tag/v" + version
}

// errMismatch and errInfo are a file that is not its signed line, and a
// release.json that cannot be used: the set is read once more before the
// release is refused, since a site may serve two states of it for a moment.
var (
	errMismatch = errors.New("the executable does not match its signed line")
	errInfo     = errors.New("the release.json cannot be used")
)

// Read reads what r signs about itself: SHA256SUMS and its signature, the
// signature verified before any line is read, then its release.json, whose
// SHA-256 must equal its signed line, and by it the line of this host's
// executable. No executable is fetched. A release that lacks one of these
// files, or whose content is wrong, is a RefusedError.
func (s *Source) Read(ctx context.Context, r Release) (Contents, error) {
	if !ValidVersion(r.Version) {
		return Contents{}, fmt.Errorf("%q is not a release version", r.Version)
	}
	for again := false; ; again = true {
		c, err := s.readOnce(ctx, r)
		reason := ""
		switch {
		case errors.Is(err, errMismatch):
			reason = RefusedHashMismatch
		case errors.Is(err, errInfo):
			reason = RefusedInfo
		default:
			return c, err
		}
		s.cfg.Log.Warn("releases.read", reason, "a release's files do not match what it signs",
			"version", r.Version, "error", err.Error())
		if again {
			return Contents{}, r.refused(reason)
		}
	}
}

func (s *Source) readOnce(ctx context.Context, r Release) (Contents, error) {
	if r.lacks(sumsAsset) || r.lacks(sigAsset) {
		return Contents{}, r.refused(RefusedMissingAssets)
	}
	sums, err := s.small(ctx, s.assetURL(r.Version, sumsAsset), false, capSums)
	if err != nil {
		return Contents{}, err
	}
	sig, err := s.small(ctx, s.assetURL(r.Version, sigAsset), false, capSig)
	if err != nil {
		return Contents{}, err
	}
	switch err := Verify(sig, r.Version, sums, s.cfg.Keys); {
	case errors.Is(err, ErrUnsigned):
		return Contents{}, r.refused(RefusedUnsigned)
	case err != nil:
		return Contents{}, r.refused(RefusedBadSignature)
	}
	c := Contents{Release: r}
	if c.Info, err = s.info(ctx, r, sums); err != nil {
		return Contents{}, err
	}
	if c.File = c.Info.Files[platform]; c.File == "" || r.lacks(c.File) {
		return Contents{}, r.refused(RefusedMissingAssets)
	}
	c.Size = r.assets[c.File]
	ok := false
	if c.SHA, ok = sumOf(sums, c.File); !ok {
		return Contents{}, fmt.Errorf("%w: SHA256SUMS has no line for %s", errMismatch, c.File)
	}
	return c, nil
}

// info reads the release.json of r, whose verified SHA256SUMS is sums. A
// release without one is refused; one that is signed and not there is a
// missing file.
func (s *Source) info(ctx context.Context, r Release, sums []byte) (*Info, error) {
	want, signed := sumOf(sums, InfoAsset)
	switch {
	case signed && r.lacks(InfoAsset):
		return nil, r.refused(RefusedMissingAssets)
	case !signed && !r.Described():
		return nil, r.refused(RefusedNoSuchVersion)
	case !signed:
		return nil, fmt.Errorf("%w: SHA256SUMS has no line for it", errInfo)
	}
	b, err := s.small(ctx, s.assetURL(r.Version, InfoAsset), false, capInfo)
	if errors.Is(err, errOverCap) {
		return nil, fmt.Errorf("%w: %w", errInfo, err)
	}
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != want {
		return nil, fmt.Errorf("%w: SHA-256 %x, signed %s", errInfo, sum, want)
	}
	i, err := ParseInfo(b, r.Version)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errInfo, err)
	}
	return &i, nil
}

// Fetch writes the executable for this host of the release c was read of to
// dest (new, 0755); its SHA-256 must equal its signed line. A mismatch reads
// and fetches the whole set once more; a second one refuses the release. It
// returns the SHA-256.
func (s *Source) Fetch(ctx context.Context, c Contents, dest string) (string, error) {
	for again := false; ; again = true {
		got, err := s.download(ctx, c.Version, c.File, dest, "")
		if err != nil {
			return "", err
		}
		if got == c.SHA {
			return got, nil
		}
		_ = os.Remove(dest)
		if again {
			return "", c.refused(RefusedHashMismatch)
		}
		s.cfg.Log.Warn("releases.fetch", "mismatch", "the executable does not match its signed line; fetching once more",
			"version", c.Version, "sha256", got, "signed", c.SHA)
		if c, err = s.Read(ctx, c.Release); err != nil {
			return "", err
		}
	}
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
// bytes are ErrDiffers. The recorded value was taken after verification, so
// the signature is read only for a release that does not have the executable
// under Asset's name, to learn its name from the release.json.
func (s *Source) Repair(ctx context.Context, version, dest, want string) error {
	if !ValidVersion(version) {
		return fmt.Errorf("%q is not a release version", version)
	}
	_, err := s.download(ctx, version, Asset(), dest, want)
	if !errors.Is(err, errNotFound) {
		return err
	}
	c, err := s.Read(ctx, Release{Version: version})
	if err != nil {
		return err
	}
	_, err = s.download(ctx, version, c.File, dest, want)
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

// download writes file, an executable of version, to dest (new, 0755,
// synced) and returns its SHA-256; with want set, other bytes are not kept.
// No total time limit: downloadFirstByte until the answer starts, then
// downloadStall without data. A failed download leaves no file.
func (s *Source) download(ctx context.Context, version, file, dest, want string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := s.cfg.Clock.AfterFunc(downloadFirstByte, cancel)
	defer timer.Stop()
	resp, err := s.get(ctx, s.assetURL(version, file), false)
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
		return fail(fmt.Errorf("download of %s v%s broke or stalled: %w", file, version, err))
	case n > capExecutable:
		return fail(fmt.Errorf("%s v%s is over its cap of %d bytes", file, version, capExecutable))
	case n == 0:
		return fail(fmt.Errorf("%s v%s is empty", file, version))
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
