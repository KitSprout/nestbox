// Package placing brings a version of nestbox onto this host: it fetches the executable
// of a release and verifies it, asks it what it is and which installed extensions it
// cannot run, and holds what a switch to it needs against the free disk. It changes no
// link and starts no version.
package placing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// Host is where versions of nestbox are placed, and what that needs.
type Host struct {
	Src    *releases.Source
	Layout layout.Layout
	Clock  clock.Clock
	// ReadExe has an executable say what it is, Check has one judge an extension's
	// folder; the real ones are ReadExe and CheckedBy.
	ReadExe func(ctx context.Context, clk clock.Clock, exe string) (Says, error)
	Check   func(ctx context.Context, clk clock.Clock, environ []string, exe, dir string) ([]string, error)
	// Environ is what Check runs with, so that a program that an extension needs is looked
	// for where the extension finds it; nil: as this process.
	Environ []string
	// NameTaken is how a check says that nestbox has a command of the extension's name.
	NameTaken string
}

// Fixed values.
const (
	// sweepWait is how long the placing of a version waits for a sweep to end.
	sweepWait = 10 * time.Second
	// versionRunTimeout bounds the run of a new executable that reads its
	// version (the system holds the first start of a new file a moment).
	versionRunTimeout = 30 * time.Second
)

// Unfinished begins the name of the folder in which a version is fetched.
const Unfinished = ".placing-"

// Says is what an executable says of itself: its version and the first
// words of its commands, none for one that does not say them.
type Says struct {
	Version string   `json:"version"`
	Words   []string `json:"words"`
}

// ReadExe runs exe version --json, whose two fields every version of nestbox
// gives in the same place.
func ReadExe(ctx context.Context, clk clock.Clock, exe string) (Says, error) {
	return readExe(ctx, clk, exe, 0)
}

// readExe is ReadExe, which reads what the program leaves open of its output for held; 0:
// as long as the runner does for any.
func readExe(ctx context.Context, clk clock.Clock, exe string, held time.Duration) (Says, error) {
	// Ended.KillErr is left: the command starts nothing, and there is no log here.
	e, err := proc.Run(ctx, proc.Command{Path: exe, Args: []string{"version", "--json"},
		Stdout: proc.Output{Keep: proc.All}, OutputWait: held, Limit: versionRunTimeout, Clock: clk})
	if err == nil {
		err = e.Err()
	}
	if err != nil {
		return Says{}, fmt.Errorf("%s version --json: %w", exe, err)
	}
	var says Says
	if err := json.Unmarshal(e.Stdout, &says); err != nil {
		return Says{}, fmt.Errorf("%w: %s version --json: %w", ErrOtherVersion, exe, err)
	}
	return says, nil
}

// Place puts the executable of c at versions/nestbox/<version>/nestbox:
// fetched and verified into a fresh folder beside it, run once to read what
// it says of itself, then the folder renamed into place. It returns its
// SHA-256 and the first words of its commands. A version already placed is
// kept when it is the signed file and runs as that version.
func (h Host) Place(ctx context.Context, c releases.Contents) (sha string, words []string, err error) {
	defer func() {
		if errors.Is(err, syscall.ENOSPC) {
			err = logx.Code(err, switchlog.CodeNoSpace)
		}
	}()
	if err := h.afterSweep(ctx); err != nil {
		return "", nil, err
	}
	final, placed := h.Layout.NestboxDir(c.Version), h.Layout.NestboxExe(c.Version)
	if sum, err := FileSHA(placed); err == nil && sum == c.SHA {
		if says, err := h.runsAs(ctx, placed, c.Version); err == nil {
			return sum, says.Words, nil
		}
	}
	if err := os.MkdirAll(h.Layout.NestboxVersions(), 0o700); err != nil {
		return "", nil, err
	}
	tmp, err := os.MkdirTemp(h.Layout.NestboxVersions(), Unfinished+c.Version+"-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmp)
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", nil, err
	}
	exe := filepath.Join(tmp, "nestbox")
	sum, err := h.Src.Fetch(ctx, c, exe)
	if err != nil {
		return "", nil, err
	}
	says, err := h.runsAs(ctx, exe, c.Version)
	if err != nil {
		// Only a program that ran and named another version fails
		// verification; a slow or failed start is this host's and is
		// tried again.
		if errors.Is(err, ErrOtherVersion) {
			return "", nil, c.Unreadable()
		}
		return "", nil, err
	}
	// A folder left by an earlier try holds nothing that runs: nothing was
	// started from a version before it was recorded as placed.
	_ = os.RemoveAll(final)
	if err := os.Rename(tmp, final); err != nil {
		return "", nil, err
	}
	return sum, says.Words, nil
}

// afterSweep waits until a sweep that had begun before the check has ended, which may be
// deleting the version that is looked for here; none begins during the check. An install
// that keeps the lock for longer places a version itself: the check is made again later.
func (h Host) afterSweep(ctx context.Context) error {
	if err := fsx.EnsureDir(h.Layout.NestboxVersions()); err != nil {
		return err
	}
	release, err := fsx.LockWithin(ctx, clock.Real(), h.Layout.NestboxVersionsLock(), sweepWait)
	if err != nil {
		return fmt.Errorf("the versions of nestbox are being changed: %w", err)
	}
	release()
	return nil
}

// ErrOtherVersion is a new executable that ran and did not name the version
// it was published as.
var ErrOtherVersion = errors.New("the executable names another version")

// runsAs runs exe once and checks that it names the version want.
func (h Host) runsAs(ctx context.Context, exe, want string) (Says, error) {
	says, err := h.ReadExe(ctx, h.Clock, exe)
	if err == nil && says.Version != want {
		err = fmt.Errorf("%w: %s says %q, not %s", ErrOtherVersion, exe, says.Version, want)
	}
	return says, err
}

// FileSHA is the SHA-256 of the file at path, in hex.
func FileSHA(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
