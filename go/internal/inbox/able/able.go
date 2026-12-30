// Package able tells what keeps nestbox from beginning turns beside what the sessions do at
// the time: a usage limit that is met, and what a version of Claude Code does not do; and it
// has the words for it.
package able

import (
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/core/turns"
	"nestbox/internal/inbox/plan"
)

// Limits are the usage limit of the account and, by session, the one that its own newest
// turn met. The account's is told by the readings or by a turn that failed with it, and
// is over with the first turn, begun since, that ends well: the figures can be used up and
// the work go on all the same. A session's own holds beside that, since a limit can be
// that of the model it works with.
func Limits(read records.UsageLimit, sessions []records.SessionRecord, inUse func(organization string) bool) (account plan.Limit, own map[string]plan.Limit) {
	var well time.Time // when the last turn that ended well began
	met := plan.Limit{}
	own = map[string]plan.Limit{}
	of := func(t turns.Turn) plan.Limit {
		l := plan.Limit{Met: true, Since: t.Ended}
		if read.Met && read.Reset.After(t.Ended) {
			l.Reset = read.Reset
		}
		return l
	}
	for _, s := range sessions {
		if !inUse(s.Organization) {
			continue
		}
		for i, t := range s.Turns {
			switch last := i == len(s.Turns)-1 || i == len(s.Turns)-2 && s.Turns.Newest().Runs(); {
			case t.End == turns.Usual || t.End == turns.Recorded:
				if t.Began.After(well) {
					well = t.Began
				}
			case t.End == turns.Failed && claudetext.LimitMet(t.Class):
				if t.Ended.After(met.Since) {
					met = of(t)
				}
				if last {
					own[s.ID] = of(t)
				}
			}
		}
	}
	if account = (plan.Limit{Met: read.Met, Since: read.Since, Reset: read.Reset}); met.Since.After(account.Since) {
		account = met
	}
	if well.After(account.Since) {
		account = plan.Limit{}
	}
	return account, own
}

// The capabilities that a line of nestbox's needs, and what tells which session takes it.
const (
	Line     = "session_line"
	Wake     = "session_wake"
	Question = "user_question"
	Record   = "session_record"
	opens    = "background_session"
)

// Of is what is known of a version's capability, as a plan takes it.
func Of(c core.Core, version, capability string) plan.Ability {
	f, _ := records.Capability(c, version, capability)
	return plan.Ability{No: f.Result == claudecheck.No, Tried: f.Tried}
}

// Opens says whether the Claude Code in use can open a session for messages, as far as is
// known.
func Opens(c core.Core) bool {
	f, _ := records.Capability(c, c.Facts().ClaudeInUse(), opens)
	return f.Result != claudecheck.No
}

// Try takes the one try a day of what the version counts as without; false where it was
// taken already.
func Try(c core.Core, version string, kind plan.Kind, woke bool) bool {
	names := []string{Line}
	if woke {
		names[0] = Wake
	}
	if kind == plan.KindQuestion {
		names = append(names, Question)
	}
	for _, name := range names {
		if f, _ := records.Capability(c, version, name); f.Result == claudecheck.No && f.Try != nil && !f.Try() {
			return false
		}
	}
	return true
}

// Behind is why no new session opens yet, where all that work wait for the user.
const Behind = "each new session that works on messages waits for an answer from you: %s; the next opens once one of them has ended its turn"

// Whys are the reasons beside a step, in words.
var Whys = map[plan.Why]string{
	plan.WhyLine:    "no hook of nestbox's waits in its session, and without one its permission mode takes no turn that nestbox begins, or not until its service starts again",
	plan.WhyClosed:  "Claude Code's setting crossSessionInbound keeps out what comes from outside, a turn that nestbox begins too",
	plan.WhyPassed:  "its session did not take nestbox's last line, or showed no question",
	plan.WhyVersion: "its version of Claude Code takes no turn that nestbox begins",
	plan.WhyRecord:  "Claude Code's record of its sessions could not be read",
	plan.WhyDenied:  "its session is in the mode dontAsk, which denies the question",
	plan.WhyLimit:   "the account's usage limit is reached",
	plan.WhyVain:    "what nestbox began for it did not bring it in; it tries that ever more seldom, and then no more by itself",
	plan.WhyTold:    "its session was told of it in one line",
}
