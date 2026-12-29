package coredecl

import (
	"strings"

	"nestbox/internal/logx"
)

// How the updates of a program stand: one set of words for every kind of version,
// which its answers and the status give as they are.
const (
	OutcomeUpToDate    = "up_to_date"   // the newest version is in use
	OutcomeNewVersion  = "new_version"  // one was found, and its turn has not come yet
	OutcomeSwitching   = "switching"    // a switch to one is under way
	OutcomeWaiting     = "waiting"      // one was found that an update by itself does not take
	OutcomeRefused     = "refused"      // its content is wrong, or it is below the lowest version allowed
	OutcomeBad         = "bad"          // it did not run here
	OutcomeHeld        = "held"         // it runs, and something stands against its use
	OutcomeCheckFailed = "check_failed" // the source was not reached or not read
	OutcomeNotChecked  = "not_checked"  // nothing looks for a new version, or nothing has yet
)

// The codes that go with an outcome, beside those that the source of a release
// refuses it with and those of a trial.
const (
	ReasonConversion   = "conversion"       // it stops every service
	ReasonExtension    = "extension"        // an installed extension stands against it
	ReasonBelowMinimum = "below_minimum"    // it is below the lowest version allowed
	ReasonFetchFailed  = "fetch_failed"     // a file could not be fetched
	ReasonCheckFailed  = "check_failed"     // the check could not be made, for a cause without a code of its own
	ReasonNoSpace      = "no_space"         // the disk is full
	ReasonPlatform     = "platform_updates" // the platform installs the updates
	ReasonNoKey        = "no_release_key"   // the build has no key to verify a release by
)

// reasonWords are the codes as an outcome's text has them. One without words is
// written as it is; the text of a failed check has only those listed here.
var reasonWords = map[string]map[string]string{
	OutcomeWaiting: {ReasonExtension: "an extension has the name of one of its commands"},
	OutcomeRefused: {
		"missing_assets":   "a file of the release is missing",
		"unsigned":         "it is not signed with a known key",
		"bad_signature":    "its signature is wrong",
		"hash_mismatch":    "a file is not the one that was signed",
		"unreadable":       "it is not the version it says, or does not say one",
		"release_info":     "its release.json cannot be read",
		"no_such_version":  "it is older than updates can go to",
		ReasonBelowMinimum: "below the minimum version in Claude Code's settings",
	},
	OutcomeHeld: {
		"limited":         "its status cannot be read",
		"no_hook_signal":  "its sessions do not run nestbox's plugin",
		"capability":      "it lacks something that the services need",
		"left_by_install": "an older version was installed instead",
	},
	OutcomeCheckFailed: {ReasonNoSpace: "the disk is full"},
	OutcomeNotChecked: {ReasonPlatform: "the platform installs the updates",
		ReasonNoKey: "this build has no release key"},
}

// CheckFailure is the code of a check that err ended.
func CheckFailure(err error) string {
	switch code := logx.CodeOf(err); code {
	case ReasonFetchFailed, ReasonNoSpace:
		return code
	}
	return ReasonCheckFailed
}

// Standing is how the updates of a program stand.
type Standing struct {
	Outcome string // one of the words above
	Version string // the version it is about; "" where it is about none
	Reason  string // the code that goes with the outcome
	Stage   string // how far a switch is
	// Detail says the reason, more of the stage or, of a version that waits, what it
	// needs first, in words that the code alone does not give.
	Detail string
}

// Text is the standing in words, one text for each outcome.
func (s Standing) Text() string {
	why := s.Detail
	if why == "" {
		why = reasonWords[s.Outcome][s.Reason]
	}
	if why == "" && (s.Outcome == OutcomeRefused || s.Outcome == OutcomeHeld) {
		why = strings.ReplaceAll(s.Reason, "_", " ")
	}
	text, before := "", ": "
	switch s.Outcome {
	case OutcomeUpToDate:
		text = "up to date"
	case OutcomeNewVersion:
		text = "new version " + s.Version
	case OutcomeSwitching:
		text, before = "switching to "+s.Version, ", "
		if s.Stage != "" {
			text += ": " + s.Stage
		}
	case OutcomeWaiting:
		if s.Detail != "" {
			return s.Version + " needs " + s.Detail
		}
		if why == "" {
			return s.Version + " needs 'nestbox update run'"
		}
		text = s.Version + " waits"
	case OutcomeRefused:
		text = s.Version + " refused"
	case OutcomeBad:
		return s.Version + " did not run here"
	case OutcomeHeld:
		text = s.Version + " held"
	case OutcomeCheckFailed:
		text = "last check failed"
	default: // also a word that this version does not know
		text = "not checked"
	}
	if why != "" {
		text += before + why
	}
	return text
}

// Again says why a version was set aside, and that an update asked for now tries it
// once more all the same.
func (s Standing) Again() string {
	return s.Text() + "; if it is still the newest, it is tried once more."
}
