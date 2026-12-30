package lists

import (
	"cmp"
	"fmt"
	"nestbox/internal/core/reach"
	"slices"
	"strings"
	"time"

	"nestbox/internal/inbox/items"
	"nestbox/internal/textfmt"
)

// Changed is a list that was changed, with what there is to know beside its text.
type Changed struct {
	Now, Was items.List
	Host     items.List // the host's list, which alone counts for messages of no folder
	// Waiting are, by the index of the item that decides for them now, how many
	// messages wait and come in by it, and since when the oldest does.
	Waiting map[int]Waiting
	// Data says that an extension's messages are information for a session, and not
	// something to act on.
	Data func(extension string) bool
	// SendersOnly says that the sessions of a folder are told only how many messages there
	// are and from whom, so that nothing is said of how Claude takes them.
	SendersOnly func(folder string) bool
	// Mode is the permission mode of a session, by its address, and by <folder>/new that
	// of a new one.
	Mode func(session string) reach.Mode
	// Quiet says that nothing tells the user of messages that nobody has.
	Quiet bool
	// Told are the items, by their index, of which how many wait and who had their messages
	// is told already, New those that the change put in: of others nothing is told but that
	// they never decide. nil: all are new and nothing is told.
	Told, New map[int]bool
	// Carriers are the installed extensions that bring in the messages of a target.
	Carriers func(target string) []string
}

// Waiting are messages that wait.
type Waiting struct {
	Messages int
	Oldest   time.Time
}

// Says is what the items of the list do that is not plain from their text, in
// sentences; "" for nothing.
func (c Changed) Says(zone *time.Location) string {
	var out []string
	say := func(format string, a ...any) {
		if s := fmt.Sprintf(format, a...); !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	idle := map[int]bool{}
	for _, x := range c.Now.Idle(c.Carriers) {
		idle[x.Item] = true
		if x.By == items.Nothing {
			say("Item %d matches no message.", x.Item+1)
		} else {
			say("Item %d never decides: item %d takes all it matches.", x.Item+1, x.By+1)
		}
	}
	for i, it := range c.Now.Items {
		if c.New != nil && !c.New[i] {
			continue
		}
		if it.Held != "" {
			say("Item %d keeps its messages in the inbox: %s.", i+1, it.Held)
		}
		if idle[i] || it.Way == items.Manual {
			continue
		}
		way, _ := items.WayOf(it.Way)
		where := it.Session.Address
		if it.Session.New && it.Session.Folder == "" && c.Now.Folder == "" {
			say("Item %d opens a new session in each message's own folder: a message of no folder waits in the inbox.", i+1)
		}
		if !it.Session.New && where == "" && (!it.Kinds.Given || slices.Contains(it.Kinds.Values, items.KindMessage)) {
			say("Item %d names no session: a message that was sent to none waits in the inbox.", i+1)
		}
		if w := c.Waiting[i]; w.Messages > 0 && !c.Told[i] {
			say("%s and %s in by item %d, the oldest from %s.", count(w.Messages), comes(w.Messages), i+1, textfmt.Time(w.Oldest, zone))
		}
		if before := c.before(it); before != "" && !c.Told[i] {
			say("What item %d matches came into %s until now.", i+1, before)
		}
		if way.Alone {
			in := "its session"
			if where != "" {
				in = where
			}
			if it.Session.New {
				say("Each new session that item %d opens spends usage, about 48,000 tokens or more in its first turn.", i+1)
			} else {
				say("Each turn that item %d begins spends usage and reads the whole context of %s.", i+1, in)
			}
			for _, s := range it.From.Values {
				if it.OneLine || c.SendersOnly(cmp.Or(it.Session.Folder, c.Now.Folder)) {
					break
				}
				names := []string{s.Extension}
				if s.Target != "" && c.Carriers != nil {
					names = c.Carriers(s.Target)
				}
				for _, name := range names {
					if name != "" && c.Data(name) {
						say("Claude tells you about the messages of %s and does not act on them; 'nestbox extensions set %s' changes that.", name, name)
					}
				}
			}
		}
		if c.Now.Folder != "" {
			for _, s := range it.From.Values {
				if s.Extension != "" && !c.hostNames(s) {
					say("Messages of %s for no folder go by defaults.deliver alone, where no item for them names a session.", s.Extension)
				}
			}
		}
		if f := cmp.Or(it.Session.Folder, c.Now.Folder); it.Session.New && f != "" && c.Mode(f+"/new").Stops {
			say("A new session in %s asks before it runs commands, so its turn can wait there for your answer.", f)
		}
		if where == "" {
			continue
		}
		switch mode := c.Mode(where); {
		case way.Alone && mode.Stops:
			say("%s asks before it runs commands, so a turn can wait there for your answer.", where)
		case it.Way == items.AskFirst && mode.Denies:
			say("%s is in the mode %s, which denies the question: its messages come in when you next speak there.", where, mode.Word)
		}
		say("Once %s is archived, its messages wait in the inbox until an item names another session.", where)
		if c.Quiet {
			say("Nothing tells you of messages that wait so; 'nestbox settings set inbox.notice.way next_turn' has nestbox do it.")
		}
	}
	return strings.Join(out, " ")
}

// hostNames says that an item of the host's list for the sender names a session.
func (c Changed) hostNames(s items.Sender) bool {
	return slices.ContainsFunc(c.Host.Items, func(it items.Item) bool {
		return it.Session.Named() && (!it.From.Given || slices.Contains(it.From.Values, s))
	})
}

// before is the session that another one takes the messages of the item from: the one
// that the item of the former list named which took them all.
func (c Changed) before(it items.Item) string {
	if !it.Session.Named() {
		return ""
	}
	for _, was := range c.Was.Items {
		had := was.Session.Address
		was.Session = items.Session{}
		one := it
		one.Session = items.Session{}
		if len((items.List{Items: []items.Item{was, one}}).Idle(c.Carriers)) == 0 {
			continue
		}
		if had != it.Session.Address {
			return had
		}
		return ""
	}
	return ""
}

func count(n int) string {
	if n == 1 {
		return "1 message is waiting"
	}
	return fmt.Sprintf("%d messages are waiting", n)
}

func comes(n int) string {
	if n == 1 {
		return "comes"
	}
	return "come"
}
