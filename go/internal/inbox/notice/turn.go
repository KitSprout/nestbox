package notice

import (
	"context"
	"slices"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// Op asks for what the user is shown at the end of a turn, or below an answer.
const Op = "hook_notice"

// Args name the hook's event and its request.
type Args struct {
	Event string `json:"event"`
	ID    string `json:"id,omitempty"`
}

// Reply is what the user is shown; "" for nothing.
type Reply struct {
	Text string `json:"text"`
}

// Declare lists what the notices declare.
func Declare(d *decl.Decl) {
	d.Key(Keys()...)
	d.Op(decl.Op{Name: Op, Kind: decl.HookRequest, Args: Args{}, Reply: Reply{},
		Doc: "Give what the user is shown at the end of a turn that they began, or below its first answer: the notices of unclaimed messages and of open events. Claude is not given it."})
}

// Hears says that the hook asks for a notice at the event.
func Hears(event string) bool {
	return event == decl.HookStop || event == decl.HookMessageDisplay
}

// Turn is what is kept in memory of the notices in a session's turn.
type Turn struct {
	User   bool // the user began it
	Looked bool // the session listed or read the inbox in it
	// LookedAtEvents says that it listed the events.
	LookedAtEvents bool
	// Over says that the session started anew since, so that the turn has ended though no
	// hook told it.
	Over bool
	// answered: a text of Claude's was shown in it.
	answered bool
	// done are the notices that were shown in it, and texts what each text of the
	// hook's told of.
	done  []string
	texts map[string][]string
}

// Due are the notices that the event can show in the turn. It is asked at the end of a turn,
// and, where a form stands below an answer, for each text of Claude's: only the first of a
// turn has one below it, since nothing tells which is the last. What stands below an answer
// does not reach the app from a session that nestbox opened: there all is shown at the end.
func (t *Turn) Due(c core.Core, event string, opened bool) []string {
	below := event == decl.HookMessageDisplay
	if !t.User || !Hears(event) || below && (t.answered || opened) {
		return nil
	}
	t.answered = t.answered || below
	return slices.DeleteFunc(slices.Clone(Names), func(name string) bool {
		s := Of(c.Settings(), name, nil)
		return slices.Contains(t.done, name) || !s.Shows(below) && !(opened && s.Turn)
	})
}

// Source is what the texts of the notices are made from: the plan, by the session's address,
// and what it names.
type Source struct {
	For      func(name string) plan.Telling
	Settings map[string]Setting
	Message  func(id string) form.Message
	Events   map[string]events.Event
	Opened   bool // the session is one that nestbox opened
}

// Text is what the event shows of the notices that are due, for the hook's request id.
func (t *Turn) Text(event, id string, due []string, s Source) string {
	below := event == decl.HookMessageDisplay
	var out, what []string
	for _, name := range due {
		tells := s.For(name)
		format := s.Settings[name].Form(tells.First)
		switch {
		case below || !Below(format):
		case s.Opened:
			format = FoldedLine
		default: // the first text is past, or the service has no hook for it yet
			format = s.Settings[name].format
		}
		if len(tells.What) == 0 || Below(format) != below {
			continue
		}
		var rows []Row
		for _, x := range tells.What {
			if name == plan.NoticeEvents {
				rows = append(rows, eventRow(s.Events[x]))
			} else {
				rows = append(rows, messageRow(s.Message(x), tells.SendersOnly))
			}
		}
		out, what, t.done = append(out, Text(name, format, rows)), append(what, tells.What...), append(t.done, name)
	}
	if len(out) == 0 {
		return ""
	}
	if t.texts == nil {
		t.texts = map[string][]string{}
	}
	t.texts[id] = what
	if below {
		return strings.Join(out, "\n\n")
	}
	return strings.Join(out, "\n")
}

// Written is what the text for the request told of, which the hook has written.
func (t *Turn) Written(id string) []string {
	what := t.texts[id]
	delete(t.texts, id)
	return what
}

func eventRow(e events.Event) Row {
	r := Row{Sender: e.Code, Words: strings.TrimSuffix(e.What, ".")}
	if e.Folder != "" {
		r.Words = e.Folder + ": " + r.Words
	}
	return r
}

func messageRow(m form.Message, senderOnly bool) Row {
	r := Row{Sender: form.ShortSender(m), Words: m.Body}
	if senderOnly {
		r.Words = ""
	}
	return r
}

// Open are the open events that need the user, by their names.
func Open(c core.Core, tx *store.Tx) (map[string]events.Event, error) {
	open, err := c.Events().ListTx(context.Background(), tx, false)
	if err != nil {
		return nil, err
	}
	out := map[string]events.Event{}
	for _, e := range open {
		if e.NeedsUser() {
			out[events.Name(e.ID)] = e
		}
	}
	return out, nil
}

// Read are the settings of the notices, and, where one is on, what the plan goes by: with
// the open events, and what was told, by the sessions' addresses.
func Read(c core.Core, tx *store.Tx, hosts []string, addressOf func(string) string) (map[string]Setting, plan.Notices, map[string]events.Event, error) {
	set := map[string]Setting{}
	for _, name := range Names {
		set[name] = Of(c.Settings(), name, hosts)
	}
	in := plan.Notices{Inbox: set[plan.NoticeInbox].Notice, Events: set[plan.NoticeEvents].Notice}
	if !in.Inbox.Turn && !in.Events.Turn {
		return set, plan.Notices{}, nil, nil
	}
	told, err := tables.Noticed(tx)
	if err != nil {
		return nil, in, nil, err
	}
	for _, t := range told {
		t.Session = addressOf(t.Session)
		in.Told = append(in.Told, t)
	}
	if !in.Events.Turn {
		return set, in, nil, nil
	}
	open, err := Open(c, tx)
	for id, e := range open {
		in.Open = append(in.Open, plan.Event{ID: id, Code: e.Code, Opened: e.Started})
	}
	slices.SortFunc(in.Open, func(a, b plan.Event) int { return a.Opened.Compare(b.Opened)*2 + strings.Compare(a.ID, b.ID) })
	return set, in, open, err
}

// Forget deletes what was told of messages and events that are no more.
func Forget(c core.Core) {
	err := c.Tx(func(tx *store.Tx) error {
		open, err := Open(c, tx)
		if err != nil {
			return err
		}
		ids := make([]string, 0, len(open))
		for id := range open {
			ids = append(ids, id)
		}
		return tables.ForgetNoticed(tx, ids)
	})
	if err != nil {
		c.Log().WarnErr("inbox.sweep", logx.Code(err, "db_write"), "what was told of messages and events that are gone could not be deleted")
	}
}

// Places are the folders in whose sessions a notice can be shown at the end of a turn: in the
// sessions of their services, and in those that nestbox opened, where every form is.
type Places struct{ services, opened []string }

// PlacesOf are the places by the settings in force.
func PlacesOf(c core.Core) *Places {
	set, p := c.Settings(), &Places{}
	for _, f := range append(set.Folders(), core.EntryFolder) {
		end, below := In(set, f)
		if end {
			p.services = append(p.services, f)
		}
		if end || below {
			p.opened = append(p.opened, f)
		}
	}
	return p
}

// At says whether the folder is among them.
func (p *Places) At(folder string, opened bool) bool {
	switch {
	case p == nil:
		return false
	case opened:
		return slices.Contains(p.opened, folder)
	}
	return slices.Contains(p.services, folder)
}
