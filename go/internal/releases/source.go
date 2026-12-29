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
	"maps"
	"net/http"
	"runtime"
	"slices"
	"strings"

	"nestbox/internal/logx"
)

// The official release repository and the two hosts serving it.
const (
	OfficialRepo         = "KitSprout/nestbox"
	OfficialAPIBase      = "https://api.github.com"
	OfficialDownloadBase = "https://github.com"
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
	RefusedHashMismatch  = "hash_mismatch"   // the executable differs from its signed line, or is too large, twice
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
	// Mark tells what the site had for the release, as Source.Mark does.
	Mark string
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

// KindOf tells what a failed call was.
func KindOf(err error) Kind {
	var ref *RefusedError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &ref), errors.Is(err, errList):
		return Content
	case errors.Is(err, ErrNoRelease):
		return Network
	}
	switch faultOf(err) {
	case faultNetwork, faultMissing:
		return Network
	case faultTooLarge, faultDiffers:
		return Content
	}
	return Local
}

// Client downloads for a Source: over HTTPS, within limits of time and size.
// An error of its own has the method Fault, which gives one of the faults
// below, and carries a reason code.
type Client interface {
	// Small reads the small file at url, at most limit bytes. header, which may
	// be nil, is sent with the request.
	Small(ctx context.Context, url string, header http.Header, limit int64) ([]byte, error)
	// File downloads an executable of at most limit bytes to dest, a new file,
	// and keeps it only when it has the SHA-256 that from gives with its
	// address. One that is not the one asked for is fetched once more: from is
	// asked again then, with what was wrong.
	File(ctx context.Context, dest string, limit int64,
		from func(ctx context.Context, wrong error) (url, sha256 string, err error)) error
}

// The faults of a Client's errors.
const (
	faultNetwork  = "network"   // the site was not reached or did not serve
	faultMissing  = "missing"   // the site has no such file
	faultTooLarge = "too_large" // the file is larger than its limit
	faultDiffers  = "differs"   // the file has another SHA-256
)

// faultOf is the fault of a Client's error, "" for any other.
func faultOf(err error) string {
	var f interface{ Fault() string }
	if errors.As(err, &f) {
		return f.Fault()
	}
	return ""
}

// Release is one published release.
type Release struct {
	ID      int64
	Version string

	assets map[string]int64 // the sizes of its files by their names; nil when not known
	mark   string           // of what was read of it, for its refusal
}

// lacks says whether the release is known to have no file of this name.
func (r Release) lacks(name string) bool { return r.assets != nil && !r.has(name) }

func (r Release) has(name string) bool { _, ok := r.assets[name]; return ok }

// Described says whether the release is listed with a release.json.
func (r Release) Described() bool { return r.has(InfoAsset) }

func (r Release) refused(reason string) *RefusedError {
	if r.mark == "" {
		r.mark = r.markOf(nil, nil)
	}
	return &RefusedError{ID: r.ID, Version: r.Version, Reason: reason, Mark: r.mark}
}

// markOf tells what the site lists and signs for the release from another state of
// it: the SHA-256 of its files' names and sizes, of SHA256SUMS and of its signature.
func (r Release) markOf(sums, sig []byte) string {
	h := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(r.assets)) {
		fmt.Fprintf(h, "%q %d\n", name, r.assets[name])
	}
	fmt.Fprintf(h, "%x\n%x\n", sums, sig)
	return hex.EncodeToString(h.Sum(nil))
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

// Unreadable refuses the release whose executable does not say its version.
func (c Contents) Unreadable() *RefusedError { return c.refused(RefusedUnreadable) }

// Config says where releases come from and what downloads them. Zero Repo and
// bases mean the official ones.
type Config struct {
	Repo, APIBase, DownloadBase string
	Keys                        []ed25519.PublicKey
	Client                      Client
	Log                         *logx.Logger
}

// Source is one release repository with its trusted keys.
type Source struct{ cfg Config }

// New returns the source cfg describes.
func New(cfg Config) (*Source, error) {
	if cfg.Client == nil {
		return nil, errors.New("no client to download with")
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
	cfg.Log = cfg.Log.WithComp("releases")
	return &Source{cfg: cfg}, nil
}

// platform is this host's as a release.json names it.
const platform = runtime.GOOS + "-" + runtime.GOARCH

// Asset is this host's executable's name in a release without a
// release.json, which only a repair fetches; one that has it names its files
// itself.
func Asset() string { return FormerAsset(platform) }

// small reads one small file of a release.
func (s *Source) small(ctx context.Context, version, name string, limit int64) ([]byte, error) {
	return s.cfg.Client.Small(ctx, s.assetURL(version, name), nil, limit)
}

// apiHeader is what the releases API is asked with.
var apiHeader = http.Header{"Accept": {"application/vnd.github+json"}, "X-Github-Api-Version": {"2022-11-28"}}

// errList: the site's list of releases cannot be read.
var errList = errors.New("the release list is not readable")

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
	body, err := s.cfg.Client.Small(ctx, s.cfg.APIBase+"/repos/"+s.cfg.Repo+"/releases?per_page=100", apiHeader, capList)
	if err != nil {
		return nil, err
	}
	var list []listed
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("%w: %w", errList, err)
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
		case err == nil:
			return c, nil
		case errors.Is(err, errMismatch):
			reason = RefusedHashMismatch
		case errors.Is(err, errInfo):
			reason = RefusedInfo
		default:
			return Contents{}, err
		}
		s.cfg.Log.Warn("releases.read", reason, "a release's files do not match what it signs",
			"version", r.Version, "error", err.Error())
		if again {
			return Contents{}, c.refused(reason)
		}
	}
}

// signed reads SHA256SUMS and its signature; none of a release that lacks one.
func (s *Source) signed(ctx context.Context, r Release) (sums, sig []byte, err error) {
	if r.lacks(sumsAsset) || r.lacks(sigAsset) {
		return nil, nil, r.refused(RefusedMissingAssets)
	}
	if sums, err = s.small(ctx, r.Version, sumsAsset, capSums); err != nil {
		return nil, nil, err
	}
	sig, err = s.small(ctx, r.Version, sigAsset, capSig)
	return sums, sig, err
}

// Mark tells one state of what the site has for r from another, without judging it:
// a release refused with this Mark is still as it was then.
func (s *Source) Mark(ctx context.Context, r Release) (string, error) {
	sums, sig, err := s.signed(ctx, r)
	var ref *RefusedError
	switch {
	case errors.As(err, &ref):
		return ref.Mark, nil
	case err != nil:
		return "", err
	}
	return r.markOf(sums, sig), nil
}

// readOnce is one try of Read; with an error of the content its Release tells what was
// read.
func (s *Source) readOnce(ctx context.Context, r Release) (Contents, error) {
	sums, sig, err := s.signed(ctx, r)
	if err != nil {
		return Contents{}, err
	}
	r.mark = r.markOf(sums, sig)
	switch err := Verify(sig, r.Version, sums, s.cfg.Keys); {
	case errors.Is(err, ErrUnsigned):
		return Contents{}, r.refused(RefusedUnsigned)
	case err != nil:
		return Contents{}, r.refused(RefusedBadSignature)
	}
	c := Contents{Release: r}
	if c.Info, err = s.info(ctx, r, sums); err != nil {
		return c, err
	}
	if c.File = c.Info.Files[platform]; c.File == "" || r.lacks(c.File) {
		return Contents{}, r.refused(RefusedMissingAssets)
	}
	c.Size = r.assets[c.File]
	ok := false
	if c.SHA, ok = sumOf(sums, c.File); !ok {
		return c, fmt.Errorf("%w: SHA256SUMS has no line for %s", errMismatch, c.File)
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
	b, err := s.small(ctx, r.Version, InfoAsset, capInfo)
	if faultOf(err) == faultTooLarge {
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
	err := s.cfg.Client.File(ctx, dest, capExecutable, func(ctx context.Context, wrong error) (string, string, error) {
		if wrong != nil {
			s.cfg.Log.Warn("releases.fetch", "mismatch", "the executable does not match its signed line; fetching once more",
				"version", c.Version, "error", wrong.Error())
			again, err := s.Read(ctx, c.Release)
			if err != nil {
				return "", "", err
			}
			c = again
		}
		return s.assetURL(c.Version, c.File), c.SHA, nil
	})
	if fault := faultOf(err); fault == faultDiffers || fault == faultTooLarge {
		return "", c.refused(RefusedHashMismatch)
	}
	if err != nil {
		return "", err
	}
	return c.SHA, nil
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
	err := s.fetchAgain(ctx, version, Asset(), dest, want)
	if faultOf(err) != faultMissing {
		return err
	}
	c, err := s.Read(ctx, Release{Version: version})
	if err != nil {
		return err
	}
	return s.fetchAgain(ctx, version, c.File, dest, want)
}

// fetchAgain writes file, an executable of version, to dest when it has the
// recorded SHA-256 want.
func (s *Source) fetchAgain(ctx context.Context, version, file, dest, want string) error {
	err := s.cfg.Client.File(ctx, dest, capExecutable, func(context.Context, error) (string, string, error) {
		return s.assetURL(version, file), want, nil
	})
	if faultOf(err) == faultDiffers {
		return fmt.Errorf("%w: %w", ErrDiffers, err)
	}
	return err
}
