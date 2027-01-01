package download

import (
	"bytes"
	"context"
	"crypto"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	pgperrors "github.com/ProtonMail/go-crypto/openpgp/errors"

	"nestbox/internal/logx"
)

// Binary is one platform's executable in a manifest.
type Binary struct {
	Name     string // file name on the site ("claude")
	Checksum string // SHA-256, lowercase hex
	Size     int64  // bytes
}

// Manifest is a release's signed list of executables. Only Source.Manifest
// makes one that Install and Download accept.
type Manifest struct {
	Version   string
	Commit    string
	BuildDate string
	Platforms map[string]Binary // by platform name, e.g. "darwin-arm64"
	Raw       []byte            // manifest.json exactly as signed
	Mark      string            // tells what the site had for the version: Source.Mark
	verified  bool
}

// acceptedHashes are the digests a release signature may use; SHA-1 and
// weaker are refused.
var acceptedHashes = []crypto.Hash{crypto.SHA256, crypto.SHA384, crypto.SHA512}

// Manifest downloads a version's manifest.json and manifest.json.sig, checks
// that the signature was made by the pinned primary key over exactly these
// bytes, and that the manifest is for the version asked for (a correctly
// signed manifest of another release is refused). Signature problems wrap
// ErrSignature. The manifest given with an error has its Mark alone.
func (s *Source) Manifest(ctx context.Context, version string) (Manifest, error) {
	body, sig, err := s.signed(ctx, version)
	if err != nil {
		return Manifest{}, err
	}
	m, err := s.read(version, body, sig)
	if err != nil {
		m = Manifest{}
	}
	m.Mark = markOf(body, sig)
	return m, err
}

// Mark tells one state of what the site has for a version from another, without
// judging it: the SHA-256 of its manifest and signature. It is "" where one of them
// is larger than it may be, and as Manifest gives it with a version refused.
func (s *Source) Mark(ctx context.Context, version string) (string, error) {
	body, sig, err := s.signed(ctx, version)
	switch {
	case KindOf(err) == Content:
		return "", nil
	case err != nil:
		return "", err
	}
	return markOf(body, sig), nil
}

func markOf(body, sig []byte) string {
	one, both := sha256.Sum256(body), sha256.New()
	both.Write(one[:]) // of a fixed length, so that no byte can pass from one file to the other
	both.Write(sig)
	return hex.EncodeToString(both.Sum(nil))
}

// signed fetches a version's manifest and its signature. One that is not there is no
// fault of the release: a channel can name a version before its files are served.
func (s *Source) signed(ctx context.Context, version string) (body, sig []byte, err error) {
	if !ValidVersion(version) {
		return nil, nil, fmt.Errorf("%q is not a version", version)
	}
	base := s.base + "/" + version
	if body, err = s.client.Small(ctx, base+"/manifest.json", nil, manifestCap); err != nil {
		return nil, nil, fmt.Errorf("manifest of %s: %w", version, err)
	}
	if sig, err = s.client.Small(ctx, base+"/manifest.json.sig", nil, signatureCap); err != nil {
		return nil, nil, fmt.Errorf("signature of %s: %w", version, err)
	}
	return body, sig, nil
}

// read is a manifest whose signature verifies.
func (s *Source) read(version string, body, sig []byte) (Manifest, error) {
	if err := s.verifySignature(body, sig); err != nil {
		if errors.Is(err, errClock) {
			return Manifest{}, failed(FaultLocal, fmt.Errorf("manifest of %s: %w", version, err))
		}
		code := RefusedBadSignature
		if errors.Is(err, errOtherKey) {
			code = RefusedUnsigned
		}
		return Manifest{}, logx.Code(fmt.Errorf("%w: manifest of %s: %v", ErrSignature, version, err), code)
	}
	var doc struct {
		Version   string `json:"version"`
		Commit    string `json:"commit"`
		BuildDate string `json:"buildDate"`
		Platforms map[string]struct {
			Binary   string `json:"binary"`
			Checksum string `json:"checksum"`
			Size     int64  `json:"size"`
		} `json:"platforms"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return Manifest{}, release(fmt.Errorf("manifest of %s: %w", version, err))
	}
	if doc.Version != version {
		return Manifest{}, release(fmt.Errorf("manifest of %s names version %q", version, doc.Version))
	}
	if len(doc.Platforms) == 0 {
		return Manifest{}, release(fmt.Errorf("manifest of %s lists no platforms", version))
	}
	m := Manifest{Version: version, Commit: doc.Commit, BuildDate: doc.BuildDate,
		Platforms: make(map[string]Binary, len(doc.Platforms)), Raw: body, verified: true}
	for p, b := range doc.Platforms {
		m.Platforms[p] = Binary{Name: b.Binary, Checksum: strings.ToLower(b.Checksum), Size: b.Size}
	}
	return m, nil
}

var (
	errOtherKey = errors.New("not signed by the pinned release key")
	// errClock is a signature or key that is not valid at this host's time.
	errClock = errors.New("not valid at this host's time (dated in the future, or expired): check its clock")
)

// verifySignature checks a detached signature, binary or armored, over data.
func (s *Source) verifySignature(data, sig []byte) error {
	e, err := s.pinnedEntity()
	if err != nil {
		return err
	}
	var sigReader io.Reader = bytes.NewReader(sig)
	if bytes.HasPrefix(bytes.TrimSpace(sig), []byte("-----BEGIN ")) {
		block, err := armor.Decode(bytes.NewReader(sig))
		if err != nil {
			return fmt.Errorf("armored signature: %w", err)
		}
		if block.Type != openpgp.SignatureType {
			return fmt.Errorf("armored block %q is not a signature", block.Type)
		}
		sigReader = block.Body
	}
	signed, signer, err := openpgp.VerifyDetachedSignatureAndHash(primaryOnly{e}, bytes.NewReader(data), sigReader, acceptedHashes, nil)
	switch {
	case errors.Is(err, pgperrors.ErrUnknownIssuer):
		return errOtherKey
	case errors.Is(err, pgperrors.ErrSignatureExpired), errors.Is(err, pgperrors.ErrKeyExpired):
		return fmt.Errorf("%w: %w", errClock, err)
	case err != nil:
		return err
	}
	// primaryOnly already limits verification to the pinned primary key;
	// check the result anyway so a library change cannot widen it silently.
	if signer == nil || fingerprint(signer) != fingerprint(e) || signed == nil ||
		signed.IssuerKeyId == nil || e.PrimaryKey == nil || *signed.IssuerKeyId != e.PrimaryKey.KeyId ||
		(len(signed.IssuerFingerprint) > 0 && !bytes.Equal(signed.IssuerFingerprint, e.PrimaryKey.Fingerprint)) {
		return errors.New("signer is not the pinned primary key")
	}
	return nil
}

// entry is this platform's entry of a verified manifest, refused when the
// manifest did not come from a signature check or has no usable entry.
func (s *Source) entry(m Manifest) (Binary, error) {
	if !m.verified {
		return Binary{}, fmt.Errorf("%w: the manifest of %s did not come from a signature check", ErrSignature, m.Version)
	}
	if !ValidVersion(m.Version) {
		return Binary{}, release(fmt.Errorf("manifest version %q is not a version", m.Version))
	}
	b, ok := m.Platforms[s.platform]
	if !ok {
		return Binary{}, logx.Code(release(fmt.Errorf("the manifest of %s has no executable for platform %q", m.Version, s.platform)), RefusedMissingAssets)
	}
	if err := b.check(); err != nil {
		return Binary{}, release(fmt.Errorf("the manifest of %s, platform %s: %w", m.Version, s.platform, err))
	}
	return b, nil
}

// check refuses manifest entries that cannot name a file or be verified.
func (b Binary) check() error {
	if !plainName(b.Name) {
		return fmt.Errorf("executable name %q is not a plain file name", b.Name)
	}
	if sum, err := hex.DecodeString(b.Checksum); err != nil || len(sum) != sha256.Size {
		return fmt.Errorf("checksum %q is not a SHA-256", b.Checksum)
	}
	if b.Size <= 0 || b.Size > executableCap {
		return fmt.Errorf("size %d is out of range", b.Size)
	}
	return nil
}

// plainName accepts a single path element of letters, digits, '-', '.' and
// '_', not starting with a dot or a hyphen.
func plainName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case (r == '-' || r == '.' || r == '_') && i > 0:
		default:
			return false
		}
	}
	return true
}
