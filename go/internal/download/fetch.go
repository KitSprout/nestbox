package download

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"nestbox/internal/logx"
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
	// refusal or limit, a file that is not there, a signature's too, a timeout, a
	// download cut off or stalled).
	Network Kind = "network"
	// Content: the site answered but the release is wrong (a version that
	// cannot be read, no entry for the platform, a signature that fails, a size
	// or SHA-256 that differs).
	Content Kind = "content"
	// Local: a fault of this host (a folder that cannot be written, a full
	// disk, an installed file that does not match, a clock by which a signature
	// is not valid yet or any more).
	Local Kind = "local"
)

var (
	// ErrRelease marks a release whose content is wrong.
	ErrRelease = errors.New("release content not as expected")
	// ErrSignature means a manifest was refused: its signature does not verify,
	// or was made by a key other than the pinned primary key.
	ErrSignature = errors.New("manifest signature not accepted")
	// ErrIntegrity means an executable does not have the size or SHA-256 its
	// signed manifest lists.
	ErrIntegrity = errors.New("executable does not match the manifest")
)

// KindOf tells what a failed Channel, Manifest, Install or Download was. A
// file that is not there (404, 410) is the network's: a channel can name a
// version before its files are served.
func KindOf(err error) Kind {
	switch faultOf(err) {
	case FaultNetwork, FaultMissing:
		return Network
	case FaultTooLarge, FaultDiffers:
		return Content
	case FaultLocal:
		return Local
	}
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrRelease), errors.Is(err, ErrSignature), errors.Is(err, ErrIntegrity):
		return Content
	}
	return Local
}

// The codes a release of wrong content is refused with, as those of nestbox's own
// releases are.
const (
	RefusedMissingAssets = "missing_assets" // it has no executable for this platform
	RefusedUnsigned      = "unsigned"       // signed by another key than the pinned one
	RefusedBadSignature  = "bad_signature"  // its signature does not verify
	RefusedUnreadable    = "unreadable"     // its manifest does not read, or is another version's
	RefusedHashMismatch  = codeHashMismatch // the executable is not the one that the manifest lists, twice
)

// RefusedAs is the code that a version is refused with after err; "" where err says
// nothing of what the site gave, but of the network or of this host.
func RefusedAs(err error) string {
	if KindOf(err) != Content {
		return ""
	}
	if code := logx.CodeOf(err); code != "" && code != codeFetchFailed {
		return code
	}
	return RefusedUnreadable
}

// release marks err as a release of wrong content, refused as unreadable; its text is
// err's.
func release(err error) error { return logx.Code(&releaseError{err}, RefusedUnreadable) }

type releaseError struct{ err error }

func (e *releaseError) Error() string        { return e.err.Error() }
func (e *releaseError) Unwrap() error        { return e.err }
func (e *releaseError) Is(target error) bool { return target == ErrRelease }

// Channel asks the site which version a channel (ChannelLatest or
// ChannelStable) names; the answer is a bare version number.
func (s *Source) Channel(ctx context.Context, name string) (string, error) {
	if name != ChannelLatest && name != ChannelStable {
		return "", fmt.Errorf("unknown release channel %q (latest or stable)", name)
	}
	body, err := s.client.Small(ctx, s.base+"/"+name, nil, channelCap)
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
