// Package claudedist obtains Claude Code versions: which version a release
// channel names, the version's signed manifest, the download of this
// platform's executable with its limits, the check of what was downloaded,
// and the folder of installed versions. Deciding which version to take, and
// when, is not its part.
//
// Releases come from Anthropic's release site: a channel names a version, the
// version's manifest.json lists each platform's executable with its SHA-256
// and size, and manifest.json.sig is a detached OpenPGP signature that must
// come from the pinned release key. Only a manifest that passed that check is
// installed, and an executable appears in its version folder only after its
// size and SHA-256 matched.
package claudedist

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

const (
	// OfficialBaseURL is Anthropic's release site for Claude Code.
	OfficialBaseURL = "https://downloads.claude.ai/claude-code-releases"
	// OfficialFingerprint is the primary-key fingerprint of the Claude Code
	// release signing key as the official setup page lists it.
	OfficialFingerprint = "31DDDE24DDFAB679F42D7BD2BAA929FF1A7ECACE"
)

// officialKey is the published release key, built in so a compromised
// download site cannot hand out another one.
//
//go:embed claude-code.asc
var officialKey []byte

// The release channels the site publishes.
const (
	ChannelLatest = "latest"
	ChannelStable = "stable"
)

// Dist is what nestbox asks of the release site and the installed versions.
// *Source is the real one.
type Dist interface {
	Channel(ctx context.Context, name string) (string, error)
	Manifest(ctx context.Context, version string) (Manifest, error)
	Install(ctx context.Context, m Manifest) (Installed, error)
	InstallThen(ctx context.Context, m Manifest, then func(Installed) error) (Installed, error)
	Download(ctx context.Context, m Manifest, path string) (Binary, error)
	Versions() ([]string, error)
	Remove(version string) error
}

var _ Dist = (*Source)(nil)

// Config says where releases come from and where they go. The zero values of
// BaseURL, Key, Fingerprint, Platform and HTTP mean the official site, its
// pinned key, this host's platform and a client of nestbox's own.
type Config struct {
	BaseURL     string
	Key         []byte // an armored public key ring holding the pinned key
	Fingerprint string // the primary-key fingerprint the signer must have
	Platform    string // the manifest's name for this host, as Platform gives it
	Layout      layout.Layout
	HTTP        *http.Client
	Clock       clock.Clock
	Log         *logx.Logger
	// LockWait is how long an install waits for the install lock another
	// holds before it gives ErrBusy; zero: DefaultLockWait.
	LockWait time.Duration
}

// Source is one release site with its pinned key, and the folder of installed
// versions.
type Source struct {
	base     string
	keyring  openpgp.EntityList
	pin      string
	platform string
	layout   layout.Layout
	http     *http.Client
	clk      clock.Clock
	log      *logx.Logger
	lockWait time.Duration
}

// New returns the Source cfg describes. A Key without a Fingerprint is
// refused, so a test site never verifies against an unpinned key.
func New(cfg Config) (*Source, error) {
	if cfg.Clock == nil {
		return nil, errors.New("no clock")
	}
	if cfg.Layout.Data == "" {
		return nil, errors.New("no data location")
	}
	s := &Source{base: strings.TrimRight(cfg.BaseURL, "/"), platform: cfg.Platform, layout: cfg.Layout,
		clk: cfg.Clock, log: cfg.Log.WithComp("claudedist"), lockWait: cfg.LockWait}
	if s.lockWait <= 0 {
		s.lockWait = DefaultLockWait
	}
	if s.base == "" {
		s.base = OfficialBaseURL
	}
	key, pin := cfg.Key, cfg.Fingerprint
	switch {
	case key == nil && pin == "":
		key, pin = officialKey, OfficialFingerprint
	case key == nil || pin == "":
		return nil, errors.New("a release key needs its pinned fingerprint")
	}
	kr, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(key))
	if err != nil {
		return nil, fmt.Errorf("release key: %w", err)
	}
	s.keyring, s.pin = kr, strings.ToUpper(strings.ReplaceAll(pin, " ", ""))
	if s.platform == "" {
		if s.platform, err = Platform(); err != nil {
			return nil, err
		}
	}
	s.http = client(cfg.HTTP)
	return s, nil
}

// Official returns the official site with the pinned key, installing into l.
func Official(l layout.Layout, clk clock.Clock, log *logx.Logger) (*Source, error) {
	return New(Config{Layout: l, Clock: clk, Log: log})
}

// client returns a copy of c (or of a client with the default transport)
// that follows at most downloadRedirectsMax redirects. It has no time limits
// of its own: every request's limits are measured on the injected clock.
func client(c *http.Client) *http.Client {
	var out http.Client
	if c != nil {
		out = *c
	} else {
		out.Transport = http.DefaultTransport.(*http.Transport).Clone()
	}
	out.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= downloadRedirectsMax {
			return fmt.Errorf("stopped after %d redirects", downloadRedirectsMax)
		}
		return nil
	}
	return &out
}

func fingerprint(e *openpgp.Entity) string {
	if e == nil || e.PrimaryKey == nil {
		return ""
	}
	return strings.ToUpper(hex.EncodeToString(e.PrimaryKey.Fingerprint))
}

// pinnedEntity is the keyring's key whose primary-key fingerprint is pinned.
func (s *Source) pinnedEntity() (*openpgp.Entity, error) {
	for _, e := range s.keyring {
		if fingerprint(e) == s.pin {
			return e, nil
		}
	}
	return nil, fmt.Errorf("the keyring holds no key with fingerprint %s", s.pin)
}

// primaryOnly is a keyring that offers only one entity's primary key, so a
// signature made by any other key, that entity's subkeys included, has no key
// to verify against. The published key has no subkeys.
type primaryOnly struct{ e *openpgp.Entity }

func (p primaryOnly) KeysById(id uint64) []openpgp.Key {
	return p.only(openpgp.EntityList{p.e}.KeysById(id))
}

func (p primaryOnly) KeysByIdUsage(id uint64, usage byte) []openpgp.Key {
	return p.only(openpgp.EntityList{p.e}.KeysByIdUsage(id, usage))
}

func (p primaryOnly) DecryptionKeys() []openpgp.Key { return nil }

func (p primaryOnly) only(keys []openpgp.Key) []openpgp.Key {
	var out []openpgp.Key
	for _, k := range keys {
		if k.PublicKey != nil && k.PublicKey == p.e.PrimaryKey {
			out = append(out, k)
		}
	}
	return out
}
