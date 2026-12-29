package setup

import (
	"context"
	"encoding/json"
	"fmt"

	"nestbox/internal/ccsettings"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/download"
	"nestbox/internal/logx"
	"nestbox/internal/sysservice"
)

// claudeRecord is the value of the claude step's row: the version install
// verified and the executable's SHA-256 the signed manifest lists. Until the
// version manager exists this is the one Claude Code version nestbox runs.
type claudeRecord struct {
	Version string `json:"version"`
	Exe     string `json:"exe"`
	SHA256  string `json:"sha256"`
	Channel string `json:"channel"`
}

// followedChannel reads the channel Claude Code follows from the user
// settings: autoUpdatesChannel, "latest" when absent. A file that cannot be
// read, or a value that is neither "latest" nor "stable", fails the step:
// install never guesses a channel.
func followedChannel(ctx context.Context, st *state) (string, error) {
	c, err := ccsettings.Read(ccsettings.File{Scope: ccsettings.User, Path: st.cfg.Layout.UserSettings()})
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", st.cfg.Layout.UserSettings(), err)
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

// claudeInPlace skips the step when its record names a version whose
// executable is on disk and not too old for this program, or where later ones took the
// place of that, when the one in use is there and works; the version is kept for the login step.
func claudeInPlace(ctx context.Context, st *state) (bool, error) {
	v, ok, err := st.rec.Get(ctx, sysservice.ClaudeRow)
	if err != nil || !ok {
		return false, err
	}
	var r claudeRecord
	if json.Unmarshal([]byte(v), &r) != nil || r.Exe == "" || !fileExists(r.Exe) || belowClaude(r.Version, st.goesTo().ClaudeMinimum) {
		return st.claudeInUse(ctx)
	}
	st.claudeVer, st.claudeExe = r.Version, r.Exe
	return true, nil
}

// claudeInUse takes the Claude Code that the services run, as the warden recorded it,
// where it is there and has what the settings need of it.
func (st *state) claudeInUse(ctx context.Context) (bool, error) {
	version, err := st.rec.ClaudeInUse(ctx)
	if err != nil || version == "" {
		return false, err
	}
	want, err := claudecli.ParseVersion(version)
	exe := st.cfg.Layout.ClaudeExe(version)
	if err != nil || !fileExists(exe) {
		return false, nil
	}
	c, err := st.cfg.Claude(exe, st.cfg.claudeEnv())
	if err == nil {
		err = claudecheck.Usable(ctx, c, exe, want, st.cfg.Needs)
	}
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		st.cfg.Log.WarnErr("install.claude", logx.Code(err, "claude_not_usable"), "the Claude Code in use cannot be used by install, which fetches one", "version", version)
		return false, nil
	}
	st.claudeVer, st.claudeExe = version, exe
	return true, nil
}

// runClaude takes the version that the channel names, with what the services need of it.
// A channel that cannot be read, a manifest that does not verify or an executable that
// fails stops the step.
func runClaude(ctx context.Context, st *state) error {
	c, err := st.newestClaude(ctx)
	if err != nil {
		return err
	}
	m, err := st.cfg.Dist.Manifest(ctx, c.version)
	if err != nil {
		return fmt.Errorf("the manifest of Claude Code %s: %w", c.version, err)
	}
	// The version is recorded before the install lock goes: a running warden's sweep
	// works under it and keeps the version install recorded, so it never deletes this
	// one in between.
	r, _, err := st.placeClaude(ctx, c, m, func(r claudeRecord) error {
		b, _ := json.Marshal(r)
		return st.rec.Put(ctx, sysservice.ClaudeRow, string(b))
	})
	if err != nil {
		return err
	}
	st.claudeVer, st.claudeExe = r.Version, r.Exe
	return nil
}

// channelClaude is the version of Claude Code that a channel names.
type channelClaude struct {
	channel, version string
	want             claudecli.Version
}

// newestClaude reads the channel that Claude Code follows.
func (st *state) newestClaude(ctx context.Context) (c channelClaude, err error) {
	if c.channel, err = followedChannel(ctx, st); err != nil {
		return c, err
	}
	if c.version, err = st.cfg.Dist.Channel(ctx, c.channel); err != nil {
		return c, fmt.Errorf("reading the %s channel: %w", c.channel, err)
	}
	if c.want, err = claudecli.ParseVersion(c.version); err != nil {
		return c, fmt.Errorf("the %s channel names %q: %w", c.channel, c.version, err)
	}
	return c, nil
}

// placeClaude downloads the version by its signed manifest m and verifies the executable
// in the background way. then, when not nil, runs before the install lock goes.
// placed says that the executable came.
func (st *state) placeClaude(ctx context.Context, c channelClaude, m download.Manifest, then func(claudeRecord) error) (r claudeRecord, placed bool, err error) {
	release, err := st.lockClaude(ctx) // which says what it waits for; the download takes it anew
	if err != nil {
		return r, false, fmt.Errorf("downloading Claude Code %s: %w", c.version, err)
	}
	release()
	if !fileExists(st.cfg.Layout.ClaudeExe(c.version)) {
		fmt.Fprintf(st.warn, "Downloading Claude Code %s...\n", c.version)
	}
	_, err = st.cfg.Dist.InstallThen(ctx, m, func(inst download.Installed) error {
		placed = true
		cl, err := st.cfg.Claude(inst.Exe, st.cfg.claudeEnv())
		if err != nil {
			return err
		}
		if err := claudecheck.Usable(ctx, cl, inst.Exe, c.want, st.cfg.Needs); err != nil {
			return err
		}
		r = claudeRecord{Version: c.want.String(), Exe: inst.Exe, SHA256: inst.SHA256, Channel: c.channel}
		if then == nil {
			return nil
		}
		return then(r)
	})
	if err != nil && !placed {
		return r, false, fmt.Errorf("downloading Claude Code %s: %w", c.version, err)
	}
	return r, placed, err
}
