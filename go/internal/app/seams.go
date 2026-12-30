package app

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/bootfile"
	"nestbox/internal/claudeway/asking"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/download"
	"nestbox/internal/inbox"
	"nestbox/internal/launch"
	"nestbox/internal/online"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/versions"
	"nestbox/internal/versions/claude"
	"nestbox/internal/versions/items"
	"nestbox/internal/versions/nestbox"
)

// The test build's release sites: read only when testBuild is set, so a
// release always reaches the official sites with the keys built in. The
// test build without a stand-in for nestbox's site trusts no release key.
const (
	// releaseSiteEnv is the base address of a stand-in for nestbox's release
	// site (API and downloads), releaseRepoEnv its repository and
	// releaseKeyEnv the one key it signs with (standard base64).
	releaseSiteEnv = "NESTBOX_TEST_RELEASE_SITE"
	releaseRepoEnv = "NESTBOX_TEST_RELEASE_REPO"
	releaseKeyEnv  = "NESTBOX_TEST_RELEASE_KEY"
	// claudeSiteEnv is the base address of a stand-in for Claude Code's
	// release site, claudeKeyEnv a file holding its armored public key and
	// claudeFingerprintEnv that key's pinned fingerprint.
	claudeSiteEnv        = "NESTBOX_TEST_CLAUDE_SITE"
	claudeKeyEnv         = "NESTBOX_TEST_CLAUDE_KEY_FILE"
	claudeFingerprintEnv = "NESTBOX_TEST_CLAUDE_FINGERPRINT"
)

// unraidRootEnv is a folder standing for the Unraid system's root: the plugin's
// control script and its files on the boot device are looked for under it, so
// a scenario needs no real plugin. Read only in the test build.
const unraidRootEnv = "NESTBOX_TEST_UNRAID_ROOT"

// inboxDropEnv is a folder whose dropped messages the inbox writes through its
// write path, for the scenarios that come before any sending tool. Read only
// in the test build.
const inboxDropEnv = "NESTBOX_TEST_INBOX_DROP"

// openSessionsEnv is a folder in which sessions are asked for that the warden opens in
// Claude Code's background (launch.WithRequests), since nothing in the program asks for
// one yet. Read only in the test build.
const openSessionsEnv = "NESTBOX_TEST_OPEN_SESSIONS"

// questionQuickEnv is a length of time that stands for the times after which the
// inbox looks at a session again: a scenario cannot wait an hour. Read only in the test
// build.
const questionQuickEnv = "NESTBOX_TEST_QUESTION_AFTER"

// switchAtEnv names a file that steers "nestbox switch" while it works. A line
// "<command>/<point> hold" has it write the file <name>.here at that point and
// wait until the line is gone; "<command>/<point> full" has the disk be full
// there. Read only in the test build.
const switchAtEnv = "NESTBOX_TEST_SWITCH_AT"

// switchHoldPoll is the time between two looks at that file.
const switchHoldPoll = 20 * time.Millisecond

// steeredPoints is switching.at of a run of command in the test build, nil when
// nothing steers it.
func steeredPoints(getenv func(string) string, test bool, command string) func(point string) error {
	file := getenv(switchAtEnv)
	if !test || file == "" {
		return nil
	}
	has := func(line string) bool {
		b, _ := os.ReadFile(file)
		return slices.Contains(strings.Split(string(b), "\n"), line)
	}
	return func(point string) error {
		at := command + "/" + point
		if has(at + " full") {
			return fmt.Errorf("%s: %w", point, syscall.ENOSPC)
		}
		for held := false; has(at + " hold"); held = true {
			if !held {
				if err := os.WriteFile(file+".here", []byte(at), 0o600); err != nil {
					return err
				}
			}
			_ = clock.Sleep(context.Background(), clock.Real(), switchHoldPoll)
		}
		return nil
	}
}

// wardenModules are the warden's modules, with the test build's stand-in
// release sites when test is set and the variables name them; standIns names
// the modules given one, and of the versions the kinds.
func wardenModules(getenv func(string) string, test bool) (mods []core.Module, standIns []string) {
	mods = programModules()
	if !test {
		return mods, nil
	}
	for i, m := range mods {
		switch m.(type) {
		case *versions.Module:
			o, given := versionsSeams(getenv)
			mods[i] = versions.New(o)
			standIns = append(standIns, given...)
		case *bootfile.Module:
			if root := getenv(unraidRootEnv); root != "" {
				mods[i] = bootfile.New(bootfile.WithRoot(root))
				standIns = append(standIns, bootfile.Name)
			}
		case *online.Module:
			if sc := wardenScale(getenv, true); sc != 1 {
				mods[i] = online.New(online.WithTimerScale(sc))
				standIns = append(standIns, online.Name)
			}
		case *launch.Module:
			if dir := getenv(openSessionsEnv); dir != "" {
				mods[i] = launch.New(launch.WithRequests(dir), launch.WithUnit("0::/", proc.LookPath)) // in no service, wherever the tests run
				standIns = append(standIns, launch.Name)
			}
		case *inbox.Module:
			if dir := getenv(inboxDropEnv); dir != "" {
				quick, _ := time.ParseDuration(getenv(questionQuickEnv))
				mods[i] = inbox.New(inbox.WithDrop(dir), inbox.WithHost(asking.Host{Quick: quick}))
				standIns = append(standIns, inbox.Name)
			}
		}
	}
	return mods, standIns
}

// versionsSeams are the options of the versions in the test build; given names the
// kinds that have a stand-in.
func versionsSeams(getenv func(string) string) (o versions.Options, given []string) {
	o = versionsOptions()
	scale := wardenScale(getenv, true)
	own, ok := nestboxSite(getenv)
	if ok {
		o.Nestbox = append(o.Nestbox, own)
	} else {
		// no stand-in: the built-in keys are not used, so the tests never reach
		// the official site
		o.Nestbox = append(o.Nestbox, nestbox.WithoutKeys())
	}
	if scale != 1 {
		o.Nestbox = append(o.Nestbox, nestbox.WithTimerScale(scale))
	}
	if ok || scale != 1 {
		given = append(given, items.Nestbox)
	}
	site, ok := claudeSite(getenv)
	if ok {
		o.Claude = append(o.Claude, site)
	}
	if scale != 1 {
		o.Claude = append(o.Claude, claude.WithTimerScale(scale))
	}
	if ok || scale != 1 {
		given = append(given, items.Claude)
	}
	return o, given
}

func nestboxSite(getenv func(string) string) (nestbox.Option, bool) {
	base, repo, key, ok := nestboxSiteOf(getenv)
	if !ok {
		return nil, false
	}
	return nestbox.WithSite(base, repo, key, nil), true
}

// nestboxSiteOf is the stand-in for nestbox's release site that the variables name.
func nestboxSiteOf(getenv func(string) string) (base, repo string, key ed25519.PublicKey, ok bool) {
	base, repo = getenv(releaseSiteEnv), getenv(releaseRepoEnv)
	key, err := releases.ParseKey(getenv(releaseKeyEnv))
	return base, repo, key, base != "" && repo != "" && err == nil
}

// claudeSite is the stand-in for Claude Code's release site that the variables name.
func claudeSite(getenv func(string) string) (claude.Option, bool) {
	cfg, ok := claudeSiteOf(getenv)
	if !ok {
		return nil, false
	}
	return claude.WithDist(func(c core.Core) (download.Dist, error) {
		cfg.Layout, cfg.Clock, cfg.Log = c.Layout(), c.Clock(), c.Log()
		return download.New(cfg)
	}), true
}

func claudeSiteOf(getenv func(string) string) (download.Config, bool) {
	base, file, pin := getenv(claudeSiteEnv), getenv(claudeKeyEnv), getenv(claudeFingerprintEnv)
	if base == "" || file == "" || pin == "" {
		return download.Config{}, false
	}
	key, err := os.ReadFile(file)
	return download.Config{BaseURL: base, Key: key, Fingerprint: pin, AllowHTTP: true}, err == nil
}
