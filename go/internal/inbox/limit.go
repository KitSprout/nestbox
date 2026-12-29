package inbox

import (
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/core/turns"
	"nestbox/internal/inbox/plan"
)

// What keeps nestbox from beginning turns beside the sessions themselves: a usage limit
// that is met, and what their version of Claude Code does not do.

// limitsMet are the usage limit of the account and, by session, the one that its own newest
// turn met. The account's is told by the readings or by a turn that failed with it, and
// is over with the first turn, begun since, that ends well: the figures can be used up and
// the work go on all the same. A session's own holds beside that, since a limit can be
// that of the model it works with.
func limitsMet(read records.UsageLimit, sessions []records.SessionRecord, inUse func(organization string) bool) (account plan.Limit, own map[string]plan.Limit) {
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
	capLine     = "session_line"
	capQuestion = "user_question"
	capRecord   = "session_record"
)

// able is what is known of a version's capability, as a plan takes it.
func able(c core.Core, version, capability string) plan.Ability {
	f, _ := records.Capability(c, version, capability)
	return plan.Ability{No: f.Result == claudecheck.No, Tried: f.Tried}
}

// try takes the one try a day of what the version counts as without; false where it was
// taken already.
func try(c core.Core, version string, kind plan.Kind) bool {
	names := []string{capLine}
	if kind == plan.KindQuestion {
		names = append(names, capQuestion)
	}
	for _, name := range names {
		if f, _ := records.Capability(c, version, name); f.Result == claudecheck.No && f.Try != nil && !f.Try() {
			return false
		}
	}
	return true
}
