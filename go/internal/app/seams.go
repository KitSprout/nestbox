package app

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/bootfile"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/download"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/asking"
	"nestbox/internal/launch"
	"nestbox/internal/online"
	"nestbox/internal/releases"
	"nestbox/internal/versions/claudever"
	"nestbox/internal/versions/selfupdate"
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

// questionQuickEnv is a length of time that stands for inbox.waiting_notice_after
// while that is on: a scenario cannot wait an hour. Read only in the test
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
// the modules given one.
func wardenModules(getenv func(string) string, test bool) (mods []core.Module, standIns []string) {
	mods = programModules()
	if !test {
		return mods, nil
	}
	for i, m := range mods {
		switch m.(type) {
		case *selfupdate.Module:
			var opts []selfupdate.Option
			if o, ok := nestboxSite(getenv); ok {
				opts = append(opts, o)
			}
			sc := wardenScale(getenv, true)
			if sc != 1 {
				opts = append(opts, selfupdate.WithTimerScale(sc))
			}
			if len(opts) > 0 {
				standIns = append(standIns, selfupdate.Name)
			}
			if _, ok := nestboxSite(getenv); !ok {
				// no stand-in: the built-in keys are not used, so the
				// tests never reach the official site
				opts = append(opts, selfupdate.WithoutKeys())
			}
			mods[i] = selfupdate.New(append(opts, selfupdate.WithSetSize(dataSetSize))...)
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
		case *inbox.Module:
			if dir := getenv(inboxDropEnv); dir != "" {
				quick, _ := time.ParseDuration(getenv(questionQuickEnv))
				mods[i] = inbox.New(inbox.WithDrop(dir), inbox.WithHost(asking.Host{Quick: quick}))
				standIns = append(standIns, inbox.Name)
			}
		case *claudever.Module:
			var opts []claudever.Option
			if o, ok := claudeSite(getenv); ok {
				opts = append(opts, o)
				standIns = append(standIns, claudever.Name)
			}
			if sc := wardenScale(getenv, true); sc != 1 {
				opts = append(opts, claudever.WithTimerScale(sc))
				if len(opts) == 1 {
					standIns = append(standIns, claudever.Name)
				}
			}
			if len(opts) > 0 {
				mods[i] = claudever.New(append(opts, claudever.WithNeeds(launch.Needs))...)
			}
		}
	}
	return mods, standIns
}

func nestboxSite(getenv func(string) string) (selfupdate.Option, bool) {
	base, repo := getenv(releaseSiteEnv), getenv(releaseRepoEnv)
	key, err := releases.ParseKey(getenv(releaseKeyEnv))
	if base == "" || repo == "" || err != nil {
		return nil, false
	}
	return selfupdate.WithSite(base, repo, key, nil), true
}

func claudeSite(getenv func(string) string) (claudever.Option, bool) {
	base, file, pin := getenv(claudeSiteEnv), getenv(claudeKeyEnv), getenv(claudeFingerprintEnv)
	if base == "" || file == "" || pin == "" {
		return nil, false
	}
	key, err := os.ReadFile(file)
	if err != nil {
		return nil, false
	}
	return claudever.WithDist(func(c core.Core) (download.Dist, error) {
		return download.New(download.Config{BaseURL: base, Key: key, Fingerprint: pin, AllowHTTP: true, Layout: c.Layout(),
			Clock: c.Clock(), Log: c.Log()})
	}), true
}
