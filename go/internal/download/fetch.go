package claudedist

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"nestbox/internal/clock"
)

// The limits of a download from the release site.
const (
	// downloadSmallTimeout is the limit for a small file: a channel, a
	// manifest, a signature.
	downloadSmallTimeout = 60 * time.Second
	// downloadFirstByte is the executable's limit until its first byte.
	downloadFirstByte = 60 * time.Second
	// downloadStall abandons an executable that receives no data this long.
	downloadStall = 2 * time.Minute
	// downloadRedirectsMax is the most redirects a download follows.
	downloadRedirectsMax = 10
)

// The size caps of what the site serves. The executable's cap is a bound on
// what a manifest may announce; the download takes exactly the announced size.
const (
	channelCap    = 1 << 10
	manifestCap   = 1 << 20
	signatureCap  = 64 << 10
	executableCap = 4 << 30
)

// Kind is what a failed read of the release site was.
type Kind string

const (
	// Network: the site was not reached or did not serve (a network error, a
	// refusal or limit, a timeout, a download cut off or stalled).
	Network Kind = "network"
	// Content: the site answered but the release is wrong (a version that
	// cannot be read, a missing release, no entry for the platform, a
	// signature that fails, a size or SHA-256 that differs).
	Content Kind = "content"
	// Local: a fault of this host (a folder that cannot be written, a full
	// disk, an installed file that does not match).
	Local Kind = "local"
)

var (
	// ErrRelease marks a release whose content is wrong.
	ErrRelease = errors.New("release content not as expected")
	// ErrSignature means a manifest was refused: no signature, one that does
	// not verify, or one made by a key other than the pinned primary key.
	ErrSignature = errors.New("manifest signature not accepted")
	// ErrIntegrity means an executable does not have the size or SHA-256 its
	// signed manifest lists.
	ErrIntegrity = errors.New("executable does not match the manifest")
	// errTooLarge: a small answer exceeded its cap.
	errTooLarge = errors.New("answer larger than expected")
)

// KindOf tells what a failed Channel, Manifest, Install or Download was. A
// missing page (404, 410) is content: the site answered that there is no
// such release; any other refusal or limit is the network's.
func KindOf(err error) Kind {
	var st *statusError
	var ne *networkError
	var le *localError
	var ue *url.Error
	var oe *net.OpError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &le):
		return Local
	case errors.Is(err, ErrRelease), errors.Is(err, ErrSignature), errors.Is(err, ErrIntegrity), errors.Is(err, errTooLarge):
		return Content
	case errors.As(err, &st):
		if st.code == http.StatusNotFound || st.code == http.StatusGone {
			return Content
		}
		return Network
	case errors.As(err, &ne), errors.As(err, &ue), errors.As(err, &oe),
		errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, context.DeadlineExceeded):
		return Network
	}
	return Local
}

// release marks err as a release of wrong content; its text is err's.
func release(err error) error { return &releaseError{err} }

type releaseError struct{ err error }

func (e *releaseError) Error() string        { return e.err.Error() }
func (e *releaseError) Unwrap() error        { return e.err }
func (e *releaseError) Is(target error) bool { return target == ErrRelease }

// localError marks err as this host's fault whatever else it wraps.
type localError struct{ err error }

func (e *localError) Error() string { return e.err.Error() }
func (e *localError) Unwrap() error { return e.err }

// networkError marks err as a failure to reach the site.
type networkError struct{ err error }

func (e *networkError) Error() string { return e.err.Error() }
func (e *networkError) Unwrap() error { return e.err }

// statusError is an answer other than 200.
type statusError struct {
	url  string
	code int
}

func (e *statusError) Error() string { return fmt.Sprintf("GET %s: HTTP %d", e.url, e.code) }

// readMarker passes r's reads, marking a failure other than the end of the
// data as the network's: a response body that fails is the network's, while
// the destination's write errors stay as they are.
type readMarker struct{ r io.Reader }

func (m readMarker) Read(p []byte) (int, error) {
	n, err := m.r.Read(p)
	if err != nil && err != io.EOF {
		var ne *networkError
		if !errors.As(err, &ne) {
			err = &networkError{err}
		}
	}
	return n, err
}

// get starts a GET of url; the caller closes the body.
func (s *Source) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "nestbox")
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &statusError{url: url, code: resp.StatusCode}
	}
	return resp, nil
}

// fetch GETs a small file of at most limit bytes within
// downloadSmallTimeout.
func (s *Source) fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	ctx, cancel := clock.WithTimeout(ctx, s.clk, downloadSmallTimeout)
	defer cancel()
	resp, err := s.get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(readMarker{resp.Body}, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("GET %s: %w (over %d bytes)", url, errTooLarge, limit)
	}
	return body, nil
}

// Channel asks the site which version a channel (ChannelLatest or
// ChannelStable) names; the answer is a bare version number.
func (s *Source) Channel(ctx context.Context, name string) (string, error) {
	if name != ChannelLatest && name != ChannelStable {
		return "", fmt.Errorf("unknown release channel %q (latest or stable)", name)
	}
	body, err := s.fetch(ctx, s.base+"/"+name, channelCap)
	if err != nil {
		return "", fmt.Errorf("release channel %s: %w", name, err)
	}
	v := strings.TrimSpace(string(body))
	if !ValidVersion(v) {
		return "", release(fmt.Errorf("release channel %s names %q, not a version", name, firstLine(v)))
	}
	return v, nil
}

// ValidVersion reports whether s is a version as the site names them: three
// unsigned decimal numbers without leading zeros, which can safely name a
// folder.
func ValidVersion(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 9 || (len(p) > 1 && p[0] == '0') || strings.Trim(p, "0123456789") != "" {
			return false
		}
	}
	return true
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 80 {
		s = s[:80] + "…"
	}
	return s
}
