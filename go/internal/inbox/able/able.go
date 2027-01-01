// Package able tells what keeps nestbox from beginning turns beside what the sessions do at
// the time: a usage limit that is met, and that no session can be opened; and it has the words
// for it.
package able

import (
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/reach"
	"nestbox/internal/core/records"
	"nestbox/internal/core/turns"
	"nestbox/internal/inbox/plan"
)

// Limits are the usage limit of the account and, by session, the one that its own newest
// turn met. The account's is told by the readings or by a turn that failed with it, and
// is over with the first turn, begun since, that ends well: the figures can be used up and
// the work go on all the same. A session's own holds beside that, since a limit can be
// that of the model it works with.
func Limits(read records.UsageLimit, sessions []records.SessionRecord, inUse func(organization string) bool, limited func(folder, class string) bool) (account plan.Limit, own map[string]plan.Limit) {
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
			case t.End == turns.Failed && limited(s.Folder, t.Class):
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

// Opens says whether a session can be opened for messages in some folder, as far as is known.
func Opens(c core.Core) bool {
	return len(core.Ways(c)) == 0 || slices.ContainsFunc(core.Ways(c), reach.Way.Opens)
}

// Behind is why no new session opens yet, where all that work wait for the user.
const Behind = "each new session that works on messages waits for an answer from you: %s; the next opens once one of them has ended its turn"

var whys = map[plan.Why]string{
	plan.WhyLimit: "the account's usage limit is reached",
	plan.WhyVain:  "nestbox tried to bring it in and it did not work; it tries less and less often, then stops",
	plan.WhyTold:  "its session was told of it in one line",
}

// Ended is WhyVain where nestbox tries no more.
const Ended = "nestbox tried several times to bring it in and it did not work, so it no longer tries by itself"

// Says is the reason beside a step, in words: the inbox's own, or that of the way into the
// folder's sessions.
func Says(c core.Core, folder string, why plan.Why) string {
	if s := whys[why]; s != "" || why == "" {
		return s
	}
	return core.WayOf(c, folder).Says(why)
}
