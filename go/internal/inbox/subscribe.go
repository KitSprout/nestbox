package inbox

// What a session asks for that says which messages come into it, and the words of every
// change of a delivery list that a session asks for: inbox_subscribe and
// inbox_unsubscribe make one change of the settings, which waits for the user's yes. Where
// an item goes and what the user reads the package subscribe says; here is what it goes by.

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/sessions"
	"nestbox/internal/inbox/subscribe"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// SubscribeReply is the change that waits for the user's yes, or in Nothing why there is
// none.
type SubscribeReply struct {
	change.Proposed
	Nothing string `json:"nothing,omitempty"`
}

func renderSubscribe(reply json.RawMessage, out decl.Out) error {
	var r SubscribeReply
	if err := json.Unmarshal(reply, &r); err != nil || r.Nothing == "" {
		return errors.Join(err, change.RenderProposed(reply, out))
	}
	out.Verbatim(r.Nothing)
	return nil
}

// subscribeOp asks for the change that has messages come into the calling session, or no
// longer. The login is read first, since what waits is said of the account in use.
func (m *Module) subscribeOp(call *core.Call, in bool) {
	var a SubscribeArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if in && len(a.Items) == 0 {
		badArgs(call, "Name in items which messages are to come in, such as {\"from\": \"docs\", \"way\": \"next_turn\"}.")
		return
	}
	records.WithLogin(m.c, call, func() { m.subscribe(call, a.Items, in) })
}

func (m *Module) subscribe(call *core.Call, given []any, in bool) {
	var known items.Known
	stand := subscribe.Stand{Folder: call.Caller.Folder}
	err := m.c.Tx(func(tx *store.Tx) error {
		w, err := parties.Look(m.c, tx)
		known = parties.Known(m.c, w)
		for _, s := range w.Sessions {
			if s.ID == call.Caller.Session && !s.Gone {
				stand.Session = parties.WithoutHost(s.Address)
			}
		}
		return err
	})
	if err != nil {
		call.FailErr(logx.Code(err, "db_read"))
		return
	}
	if stand.Session == "" {
		call.Fail(refusedErr("nestbox does not know this session's address yet, which an item has to name; try again in a moment."))
		return
	}
	set := m.c.Settings()
	stand.Own, stand.HasOwn = lists.Own(set, stand.Folder)
	stand.Host, _ = lists.Own(set, "")
	host := m.listHost()
	var edits []change.ListEdit
	nothing := "Nothing was asked for: no item names " + stand.Session + ", so nothing comes in here by one."
	if in {
		if given, err = stand.Named(given, host); err == nil {
			for i, it := range given {
				if e := items.Check("", it, known); e != nil && err == nil {
					err = &itemError{i + 1, e}
				}
			}
		}
		if err == nil {
			edits, err = stand.Subscribe(given, host)
			nothing = "Nothing was asked for: the messages come into " + stand.Session + " in that way already."
		}
	} else {
		edits, err = stand.Unsubscribe(given, host)
	}
	if err != nil {
		badArgs(call, "Nothing was asked for: %s.", err)
		return
	}
	if len(edits) == 0 {
		call.Reply(SubscribeReply{Nothing: nothing})
		return
	}
	p, err := m.c.Changes().Propose(change.Proposal{Kind: change.KindSettings, Content: change.OfLists(edits), Caller: call.Caller, Made: true})
	if err != nil {
		call.FailErr(err)
		return
	}
	call.Reply(SubscribeReply{Proposed: p})
}

type itemError struct {
	n   int
	err error
}

func (e *itemError) Error() string { return "item " + strconv.Itoa(e.n) + ": " + e.err.Error() }

// listHost is what items are held against each other by.
func (m *Module) listHost() subscribe.Host {
	return subscribe.Host{Names: parties.Hosts(m.c), Carriers: m.carriers()}
}

// carriers gives the installed extensions that bring in the messages of a target: those
// that registered it, else those whose manifest has its scheme.
func (m *Module) carriers() func(target string) []string {
	known := map[string][]string{}
	return func(target string) []string {
		by, there := known[target]
		if !there {
			_ = m.c.Tx(func(tx *store.Tx) (err error) { by, err = extapi.Carriers(tx, core.Extensions(m.c), target); return })
			known[target] = by
		}
		return by
	}
}

// listKeeper is the inbox's side of a change of the delivery lists.
func (m *Module) listKeeper() change.Lists {
	return change.Lists{
		Owns: func(key string) bool {
			return slices.ContainsFunc(lists.Keys(), func(k decl.Key) bool { return k.Name() == key })
		},
		Place: func(now string, p change.Placing) (string, error) {
			next, err := m.listHost().PlaceText(now, p)
			if gone := (*subscribe.ErrChanged)(nil); errors.As(err, &gone) {
				return "", change.Refuse("changed_since", "The delivery list was changed meanwhile, so nothing was changed: "+gone.Item+" is not in it any more. Ask for it anew.")
			}
			return next, err
		},
		Asked: func(l []change.ListChange) []string { return m.listFacts(l).Asked(l) },
		Undo:  func(c change.ListChange) change.Placing { return subscribe.Undo(c) },
		More:  func(l []change.ListChange, made bool) []string { return m.listFacts(nil).More(l, made) },
		Done:  m.listsDone,
	}
}

// listsDone says what is true once lists were changed: which messages come into which
// session, the items in their lists, and what these do that their text does not show.
func (m *Module) listsDone(l []change.ListChange) []string {
	f := m.listFacts(l)
	out := []string{strings.Join(f.Done(l), " "), strings.Join(f.More(l, true), " ")}
	for _, c := range l {
		list := c.Folder
		says := m.listSays(list, func(raw any) bool {
			return !slices.ContainsFunc(lists.ItemsOf(c.Was), func(x any) bool { return lists.Text(x) == lists.Text(raw) })
		})
		if says != "" && !slices.Contains(out, says) {
			out = append(out, says)
		}
	}
	return out
}

// listFacts is what the texts on changed lists go by, the messages that wait counted as
// the lists are to be.
func (m *Module) listFacts(changed []change.ListChange) subscribe.Facts {
	f := subscribe.Facts{Host: m.listHost(), Zone: time.Local, Waiting: map[string]subscribe.Waiting{},
		Handling: func(ext string) string {
			how, _ := m.handling(Message{Source: Source{Type: SourceExtension, ID: ext}}, "")
			return how
		},
		PeersData: m.peersData}
	talks := map[string]records.Talk{}
	err := m.c.Tx(func(tx *store.Tx) error {
		folders := map[string]bool{}
		v, err := m.readWith(tx, nil, func(in *plan.Input) {
			for _, c := range changed {
				l := plan.List{List: items.Read(c.Folder, lists.ItemsOf(c.Now), f.Names)}
				l.Since = make([]time.Time, len(l.Items))
				for i := range l.Since {
					l.Since[i] = in.Now
				}
				for _, it := range l.Items {
					folders[it.Session.Folder] = true
				}
				if c.Folder == "" {
					in.Default = l
				} else {
					in.Lists[c.Folder] = l
				}
			}
		})
		if err != nil {
			return err
		}
		for folder := range folders {
			list, err := records.Talks(m.c, tx, folder)
			if err != nil && !errors.Is(err, records.ErrNoReader) {
				return err
			}
			for _, t := range list {
				talks[v.address(t.ID)] = t
			}
		}
		for id, d := range v.Plan().Decisions {
			l := v.in.Default
			if d.List != "" {
				l = v.in.Lists[d.List]
			}
			if d.Item < 0 || d.Item >= len(l.Items) || !d.Next.ComesIn() {
				continue
			}
			key := lists.Text(l.Items[d.Item].Written)
			w, more := f.Waiting[key]
			if at := v.messages[id].CreatedAt; !more || at.Before(w.Oldest) {
				w.Oldest = at
			}
			w.Now = (w.Now || !more) && (d.Next.Action == plan.Now || d.Next.Action == plan.NewSession)
			w.Messages++
			f.Waiting[key] = w
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.subscribe", logx.Code(err, "db_read"), "what waits for the sessions could not be read")
	}
	f.Tokens = func(session string) int64 { return talks[session].Tokens }
	f.Mode = func(session string) string {
		if mode := talks[session].Mode; mode != "" {
			return mode
		}
		folder, _, _ := strings.Cut(session, "/")
		return records.StartMode(m.c, folder)
	}
	f.Opens = m.opens
	f.Line = func(session string) subscribe.Line {
		folder, _, _ := strings.Cut(session, "/")
		for _, s := range core.Opened(m.c).All() { // which keeps the settings that it began with
			if parties.WithoutHost(s.Address) == session {
				return subscribe.Line{Now: records.TakesLine(m.c, folder, sessions.Number(session), f.Mode(session))}
			}
		}
		return subscribe.Line{Now: records.TakesLine(m.c, folder, 0, f.Mode(session)), Later: records.TakesLineLater(m.c, folder)}
	}
	return f
}

// modeSkips is the permission mode in which a session skips permission questions.
const modeSkips = "bypassPermissions"

// opens are the folders, of the one named or for "" of those that go by the host's list,
// into whose sessions an item that begins turns lets more than it brings in itself: such a
// session takes a line from outside only with a setting that lets in other sessions' too.
func (m *Module) opens(folder string) (out []string) {
	set := m.c.Settings()
	all := []string{folder}
	if folder == "" {
		all = slices.DeleteFunc(append([]string{core.EntryFolder}, set.Folders()...), func(f string) bool { _, own := lists.Own(set, f); return own })
	}
	for _, f := range all {
		skips := records.StartMode(m.c, f) == modeSkips
		_ = m.c.Tx(func(tx *store.Tx) error {
			list, err := records.Talks(m.c, tx, f)
			skips = skips || slices.ContainsFunc(list, func(t records.Talk) bool { return t.Open && t.Mode == modeSkips })
			return err
		})
		if skips && records.TakesLineLater(m.c, f) {
			out = append(out, f)
		}
	}
	return out
}

// peersData says whether the messages of other sessions are information alone in the
// folder, for "" in every folder.
func (m *Module) peersData(folder string) bool {
	set := m.c.Settings()
	if folder != "" {
		return peersDataIn(set, folder)
	}
	return !slices.ContainsFunc(append([]string{core.EntryFolder}, set.Folders()...), func(f string) bool { return !peersDataIn(set, f) })
}

func peersDataIn(set *settings.Set, folder string) bool { return messaging.DataFor(set, folder) }
