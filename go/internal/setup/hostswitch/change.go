// Package hostswitch changes the version of nestbox that is in place on a host. For an
// install it checks the host, fetches what is needed, hands the switch to the keeper or
// drives it, follows it to its end, and settles one that was cut off; an uninstall has
// it wait for one or settle it.
package hostswitch

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/download"
	"nestbox/internal/fsx"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/ctrlc"
	"nestbox/internal/setup/handtools"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/program"
	"nestbox/internal/setup/prompt"
	"nestbox/internal/setup/servicespec"
	"nestbox/internal/setup/stopping"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
)

// Change is what an install or an uninstall shares with the change of version within it.
type Change struct {
	Cfg   config.Config
	Lines *prompt.Lines
	Out   io.Writer
	Warn  io.Writer

	Report outcome.Report

	// Keys gives Ctrl+C to the part of install that is at work: all of it, or one
	// in which it means something else. HandOver is the part of a switch in which
	// it cancels nothing any more once that is goingOn.
	Keys          *ctrlc.Keys
	All, HandOver *ctrlc.Part
	goingOn       atomic.Bool

	// Removal are the options of an uninstall, nil for anything else.
	Removal  *config.UninstallOptions
	saidWait bool      // the wait for a switch was said
	untaken  time.Time // when a switch that nobody drove was seen first
	// Target is the release that this install fetched; nil for the running program,
	// whose version is Program0.
	Target *published
	Along  *switchlog.Claude // the Claude Code that comes along with the switch, nil for none
	// keepClaude is the lock under which the versions of Claude Code are swept, held from
	// before the journal names one of them until the switch is over for this process: the
	// warden before may know nothing of what a journal names.
	keepClaude func()
	Program0   string
	// Forms0 are the forms of the stored data for the running program.
	Forms0 func(ctx context.Context) (config.DataForms, error)
	// back is the way that this install goes back to an earlier version, nil for none;
	// agreed is what the user said yes to for it.
	back, agreed *goingBack
	saidUnread   bool
	tookOut      bool // of the plugin in the sessions opened by hand
	// HandUnread is why it is not known whether the plugin is on in the sessions that the
	// user opens.
	HandUnread error
	// restores: the switch puts a saved copy of the data back.
	restores bool
	// over is the switch that waits for idle folders and whose place this install's
	// takes; nil for none.
	over *waiting
	// Switched: this run changed the version in place; WereOnline are the
	// folders whose service was online before.
	Switched   bool
	WereOnline []string
	// WasUp: nestbox ran when install came, or an install that was killed had
	// stopped it (leftDown), so it runs again whatever comes of this one.
	WasUp, leftDown bool
	// stopsYet are the processes of a stop that was asked for and whose end was
	// not seen.
	stopsYet *stopping.KeeperProcs
	// Pending is the switch that the keeper goes on with once the step of the
	// system service has started it.
	Pending string
	// ByItself: this process drives the switch, not the keeper.
	ByItself bool
	said     map[string]bool // the stages of the switch already said
	// PlatformStarts: this version is in place where a package's own supervisor starts
	// nestbox, which does not run yet: the steps put back what is missing, and starting
	// it, the login and the entry are left to what comes after install.
	PlatformStarts bool
	// Unread is why the running warden could not be asked for its version.
	Unread error
	// Ran: a step did something this run (one not done before, or one that
	// printed what it did); a rerun with none says nestbox is installed.
	Ran bool
}

// Program is the running program as this run places it.
func (st *Change) Program() *program.Program {
	return &program.Program{Layout: st.Cfg.Layout, Version: st.Cfg.Version, Self: st.Cfg.Self, Log: st.Cfg.Log,
		WritePlugin: st.Cfg.WritePlugin, WriteMarket: st.Cfg.WriteMarket}
}

// putBefore puts a program of version that was kept back in its place, from
// where this process may run.
func (st *Change) putBefore(version string) {
	p := st.Program()
	p.PutBefore(version)
	st.Cfg.Self = p.Self
}

// settlePrograms puts back or drops what earlier switches kept.
func (st *Change) settlePrograms() {
	p := st.Program()
	p.Settle(st.names)
	st.Cfg.Self = p.Self
}

// SystemServiceSpec is the Spec that this command would write.
func (st *Change) SystemServiceSpec() sysservice.Spec {
	return servicespec.Of(st.Cfg.Environ, st.Cfg.Layout, st.Cfg.User)
}

// PlaceDefinition writes what a package's supervisor starts nestbox by, and starts nothing.
func (st *Change) PlaceDefinition(spec sysservice.Spec) error {
	for _, f := range st.Cfg.Platform.Files(spec) {
		if err := fsx.WriteFile(f.Path, f.Content, cmp.Or(f.Mode, 0o644)); err != nil {
			return err
		}
	}
	return nil
}

// RestartApart asks for the restart of an install inside the system service,
// after its end is recorded, and does not wait for it: the restart ends
// install. The new keeper's start is what shows it happened.
func (st *Change) RestartApart(ctx context.Context) error {
	st.Cfg.Log.Info("install.restart", "the system service's restart to run the new program is asked for; install ran inside it")
	if err := st.Cfg.Platform.RestartApart(ctx); err != nil {
		st.Cfg.Log.Error("install.restart", err, "the system service's restart could not be asked for")
		return fmt.Errorf("the system service's restart could not be asked for: %w", err)
	}
	return nil
}

// ClaudeRecord is the value of the claude step's row: the version install
// verified and the executable's SHA-256 the signed manifest lists. Until the
// version manager exists this is the one Claude Code version nestbox runs.
type ClaudeRecord struct {
	Version string `json:"version"`
	Exe     string `json:"exe"`
	SHA256  string `json:"sha256"`
	Channel string `json:"channel"`
}

// followedChannel reads the channel Claude Code follows from the user
// settings: autoUpdatesChannel, "latest" when absent. A file that cannot be
// read, or a value that is neither "latest" nor "stable", fails the step:
// install never guesses a channel.
func followedChannel(ctx context.Context, st *Change) (string, error) {
	c, err := ccsettings.Read(ccsettings.File{Scope: ccsettings.User, Path: st.Cfg.Layout.UserSettings()})
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", st.Cfg.Layout.UserSettings(), err)
	}
	if c.ParseErr != nil {
		return "", fmt.Errorf("the update channel cannot be read: %w", c.ParseErr)
	}
	if !c.Exists {
		return download.ChannelLatest, nil
	}
	var doc struct {
		Channel *string `json:"autoUpdatesChannel"`
	}
	if err := json.Unmarshal(c.Data, &doc); err != nil {
		return "", fmt.Errorf("the update channel cannot be read from %s: %w", c.File.Path, err)
	}
	switch {
	case doc.Channel == nil:
		return download.ChannelLatest, nil
	case *doc.Channel == download.ChannelLatest, *doc.Channel == download.ChannelStable:
		return *doc.Channel, nil
	}
	return "", fmt.Errorf("autoUpdatesChannel in %s is %q, which is neither latest nor stable", c.File.Path, *doc.Channel)
}

// channelClaude is the version of Claude Code that a channel names.
type channelClaude struct {
	channel, Version string
	want             claudecli.Version
}

// NewestClaude reads the channel that Claude Code follows.
func (st *Change) NewestClaude(ctx context.Context) (c channelClaude, err error) {
	if c.channel, err = followedChannel(ctx, st); err != nil {
		return c, err
	}
	if c.Version, err = st.Cfg.Dist.Channel(ctx, c.channel); err != nil {
		return c, fmt.Errorf("reading the %s channel: %w", c.channel, err)
	}
	if c.want, err = claudecli.ParseVersion(c.Version); err != nil {
		return c, fmt.Errorf("the %s channel names %q: %w", c.channel, c.Version, err)
	}
	return c, nil
}

// PlaceClaude downloads the version by its signed manifest m and verifies the executable
// in the background way. then, when not nil, runs before the install lock goes.
// placed says that the executable came.
func (st *Change) PlaceClaude(ctx context.Context, c channelClaude, m download.Manifest, then func(ClaudeRecord) error) (r ClaudeRecord, placed bool, err error) {
	release, err := st.lockClaude(ctx) // which says what it waits for; the download takes it anew
	if err != nil {
		return r, false, fmt.Errorf("downloading Claude Code %s: %w", c.Version, err)
	}
	release()
	if !FileExists(st.Cfg.Layout.ClaudeExe(c.Version)) {
		fmt.Fprintf(st.Warn, "Downloading Claude Code %s...\n", c.Version)
	}
	_, err = st.Cfg.Dist.InstallThen(ctx, m, func(inst download.Installed) error {
		placed = true
		cl, err := st.Cfg.Claude(inst.Exe, st.Cfg.ClaudeEnv())
		if err != nil {
			return err
		}
		if err := claudecheck.Usable(ctx, cl, inst.Exe, c.want, st.Cfg.Needs); err != nil {
			return err
		}
		r = ClaudeRecord{Version: c.want.String(), Exe: inst.Exe, SHA256: inst.SHA256, Channel: c.channel}
		if then == nil {
			return nil
		}
		return then(r)
	})
	if err != nil && !placed {
		return r, false, fmt.Errorf("downloading Claude Code %s: %w", c.Version, err)
	}
	return r, placed, err
}

// Tilde writes a path under the home directory as ~/..., as a person types it.
func (st *Change) Tilde(p string) string {
	if h := st.Cfg.Layout.Home; h != "" {
		if rel, ok := strings.CutPrefix(p, h+string(os.PathSeparator)); ok {
			return "~/" + rel
		}
	}
	return p
}

func FileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Confirm asks question; anything but yes is a no.
func (st *Change) Confirm(ctx context.Context, question string) (yes bool, err error) {
	fmt.Fprint(st.Out, question)
	line, err := st.Lines.Line(ctx)
	st.Lines.End(st.Out)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return err == nil && (answer == "y" || answer == "yes"), nil
}

// Hand is where nestbox's plugin in the sessions opened by hand is changed.
func (st *Change) Hand() handtools.Hand {
	return handtools.Hand{Layout: st.Cfg.Layout, Clock: st.Cfg.Clock, Log: st.Cfg.Log, Warn: st.Warn,
		Claude: func(exe string) (claudecli.Claude, error) { return st.Cfg.Claude(exe, st.Cfg.ClaudeEnv()) }}
}

// HandPlugin is what the user settings say of nestbox's plugin in the sessions that the
// user opens; nothing where they cannot be read, which HandUnread says.
func (st *Change) HandPlugin() ccsettings.HandPlugin {
	hand, err := st.Hand().Read()
	st.HandUnread = err
	return hand
}

// StepCopy is the name of the first step, as recorded: an install got that far.
const StepCopy = "copy"
