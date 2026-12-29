// Package listdesk is the inbox's side of the delivery lists: what a list may hold, and what
// the user reads before and after a change of one.
package listdesk

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/able"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/reading"
	"nestbox/internal/inbox/sessions"
	"nestbox/internal/inbox/subscribe"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// Desk is the inbox's side of the delivery lists: what a list may hold, what the user
// reads before and after a change of one, whoever asked for it, and since when each item
// stands there.
type Desk struct {
	o Options
	// lists are the delivery lists that count, by folder, and before what each was until
	// it was changed last.
	lists, before map[string][]any
}

// Options are what a ListDesk is built with.
type Options struct {
	C core.Core
	// Read is a reading of the inbox with the lists that suppose puts in.
	Read func(tx *store.Tx, suppose func(*plan.Input)) (*reading.View, error)
	// Handling is how a session takes what the extension sends.
	Handling func(extension string) string
}

// New is a desk that knows no list yet; Keep reads them.
func New(o Options) *Desk { return &Desk{o: o} }

// Keep has the inbox know since when each item stands in its list.
func (d *Desk) Keep() {
	set := d.o.C.Settings()
	keys := notice.Timings(set)
	for _, f := range append([]string{"", core.EntryFolder}, set.Folders()...) {
		list, own := lists.Own(set, f)
		if !own {
			continue
		}
		for _, it := range list {
			keys = append(keys, tables.ItemKey{List: f, Item: lists.Text(it)})
		}
	}
	if err := d.o.C.Tx(func(tx *store.Tx) error { return tables.KeepItems(tx, d.o.C.Now(), keys) }); err != nil {
		d.o.C.Log().WarnErr("inbox.lists", logx.Code(err, "db_write"), "since when an item stands in its list could not be recorded")
	}
	was := d.lists
	d.lists = map[string][]any{}
	for _, f := range append([]string{"", core.EntryFolder}, set.Folders()...) {
		d.lists[f] = lists.Effective(set, f)
	}
	if was == nil {
		was = d.lists
	}
	for f := range d.lists { // what a list was before it was changed last
		if d.before == nil {
			d.before = map[string][]any{}
		}
		if !slices.EqualFunc(d.lists[f], was[f], func(a, b any) bool { return lists.Text(a) == lists.Text(b) }) || d.before[f] == nil {
			d.before[f] = was[f]
		}
	}
}

// Refused says why a delivery list cannot be set as now.
func (d *Desk) Refused(key, folder, was, now string) error {
	list, is := lists.Of(key, folder)
	if !is && !notice.IsKey(key) {
		return nil
	}
	k, err := parties.Nameable(d.o.C)
	if err != nil {
		return err
	}
	if !is {
		return notice.Refused(key, now, k)
	}
	k.New = able.Opens(d.o.C)
	return lists.Refuse(list, was, now, k)
}

// Says tells of a delivery list that was changed what its text does not show.
func (d *Desk) Says(key, folder string) string {
	list, is := lists.Of(key, folder)
	if !is {
		return notice.Says(d.o.C.Settings(), key, parties.Hosts(d.o.C))
	}
	return d.listSays(list, nil)
}

// listSays tells that of a list; isNew, where it is given, says which items a change put in
// that was told of already.
func (d *Desk) listSays(list string, isNew func(item any) bool) string {
	c := lists.Changed{Quiet: notice.Off(d.o.C.Settings()), Data: d.isData, Carriers: d.carriers(), Waiting: map[int]lists.Waiting{}}
	err := d.o.C.Tx(func(tx *store.Tx) error {
		v, err := d.o.Read(tx, func(*plan.Input) {})
		if err != nil {
			return err
		}
		c.Now, c.Host, c.SendersOnly = v.In.Default.List, v.In.Default.List, sendersOnly(v)
		if own, has := v.In.Lists[list]; has {
			c.Now = own.List
		} else if list != "" {
			return nil // it follows the host's list again
		}
		c.Was = items.Read(list, d.before[list], nil)
		if isNew != nil {
			c.New = map[int]bool{}
			for i, it := range c.Now.Items {
				c.New[i] = isNew(it.Written)
			}
			c.Told = c.New
		}
		for id, p := range v.Plan().Decisions {
			if p.Item < 0 || p.List != c.Now.Folder || !p.Next.ComesIn() {
				continue
			}
			w := c.Waiting[p.Item]
			if at := v.Messages[id].CreatedAt; w.Messages == 0 || at.Before(w.Oldest) {
				w.Oldest = at
			}
			w.Messages++
			c.Waiting[p.Item] = w
		}
		modes := map[string]string{}
		for _, it := range c.Now.Items {
			if f := cmp.Or(it.Session.Folder, c.Now.Folder); it.Session.New && f != "" {
				modes[f+"/new"] = records.StartMode(d.o.C, f)
			}
			if f := it.Session.Folder; it.Session.Address != "" {
				modes[it.Session.Address] = records.StartMode(d.o.C, f)
				list, err := records.Talks(d.o.C, tx, f)
				if err != nil && !errors.Is(err, records.ErrNoReader) {
					return err
				}
				for _, t := range list {
					if t.ID == v.ID(it.Session.Address) && t.Mode != "" {
						modes[it.Session.Address] = t.Mode
					}
				}
			}
		}
		c.Mode = func(session string) string { return modes[session] }
		return nil
	})
	if err != nil || c.Mode == nil {
		return ""
	}
	return c.Says(time.Local)
}

// sendersOnly gives the folders whose sessions are told only of the senders, as the plan
// that brings messages in has them.
func sendersOnly(v *reading.View) func(folder string) bool {
	return func(folder string) bool { return v.In.Folders[folder].SenderOnly }
}

// isData says whether a session takes the extension's messages as information alone.
func (d *Desk) isData(name string) bool {
	return d.o.Handling(name) == extension.HandlingData
}

// Host is what items are held against each other by.
func (d *Desk) Host() subscribe.Host {
	return subscribe.Host{Names: parties.Hosts(d.o.C), Carriers: d.carriers()}
}

// carriers gives the installed extensions that bring in the messages of a target: those
// that registered it, else those whose manifest has its scheme.
func (d *Desk) carriers() func(target string) []string {
	known := map[string][]string{}
	return func(target string) []string {
		by, there := known[target]
		if !there {
			_ = d.o.C.Tx(func(tx *store.Tx) (err error) { by, err = extapi.Carriers(tx, core.Extensions(d.o.C), target); return })
			known[target] = by
		}
		return by
	}
}

// Keeper is the inbox's side of a change of the delivery lists.
func (d *Desk) Keeper() change.Lists {
	return change.Lists{
		Owns: func(key string) bool {
			return slices.ContainsFunc(lists.Keys(), func(k decl.Key) bool { return k.Name() == key })
		},
		Place: func(now string, p change.Placing) (string, error) {
			next, err := d.Host().PlaceText(now, p)
			if gone := (*subscribe.ErrChanged)(nil); errors.As(err, &gone) {
				return "", change.Refuse("changed_since", "The delivery list was changed meanwhile, so nothing was changed: "+gone.Item+" is not in it any more. Ask for it anew.")
			}
			return next, err
		},
		Asked: func(l []change.ListChange) []string { return d.listFacts(l).Asked(l) },
		Undo:  func(c change.ListChange) change.Placing { return subscribe.Undo(c) },
		More:  func(l []change.ListChange, made bool) []string { return d.listFacts(nil).More(l, made) },
		Done:  d.listsDone,
	}
}

// listsDone says what is true once lists were changed: which messages come into which
// session, the items in their lists, and what these do that their text does not show.
func (d *Desk) listsDone(l []change.ListChange) []string {
	f := d.listFacts(l)
	out := []string{strings.Join(f.Done(l), " "), strings.Join(f.More(l, true), " ")}
	for _, c := range l {
		list := c.Folder
		says := d.listSays(list, func(raw any) bool {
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
func (d *Desk) listFacts(changed []change.ListChange) subscribe.Facts {
	f := subscribe.Facts{Host: d.Host(), Zone: time.Local, Waiting: map[string]subscribe.Waiting{},
		Handling: d.o.Handling, PeersData: d.peersData, SendersOnly: func(string) bool { return false }}
	talks := map[string]records.Talk{}
	err := d.o.C.Tx(func(tx *store.Tx) error {
		folders := map[string]bool{}
		v, err := d.o.Read(tx, func(in *plan.Input) {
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
		f.SendersOnly = sendersOnly(v)
		for folder := range folders {
			list, err := records.Talks(d.o.C, tx, folder)
			if err != nil && !errors.Is(err, records.ErrNoReader) {
				return err
			}
			for _, t := range list {
				talks[v.Address(t.ID)] = t
			}
		}
		for id, p := range v.Plan().Decisions {
			l := v.In.Default
			if p.List != "" {
				l = v.In.Lists[p.List]
			}
			if p.Item < 0 || p.Item >= len(l.Items) || !p.Next.ComesIn() {
				continue
			}
			key := lists.Text(l.Items[p.Item].Written)
			w, more := f.Waiting[key]
			if at := v.Messages[id].CreatedAt; !more || at.Before(w.Oldest) {
				w.Oldest = at
			}
			w.Now = (w.Now || !more) && (p.Next.Action == plan.Now || p.Next.Action == plan.NewSession)
			w.Messages++
			f.Waiting[key] = w
		}
		return nil
	})
	if err != nil {
		d.o.C.Log().WarnErr("inbox.subscribe", logx.Code(err, "db_read"), "what waits for the sessions could not be read")
	}
	f.Tokens = func(session string) int64 { return talks[session].Tokens }
	f.Mode = func(session string) string {
		if mode := talks[session].Mode; mode != "" {
			return mode
		}
		folder, _, _ := strings.Cut(session, "/")
		return records.StartMode(d.o.C, folder)
	}
	f.Opens = d.opens
	f.Line = func(session string) subscribe.Line {
		folder, _, _ := strings.Cut(session, "/")
		for _, s := range core.Opened(d.o.C).All() { // which keeps the settings that it began with
			if parties.WithoutHost(s.Address) == session {
				return subscribe.Line{Now: records.TakesLine(d.o.C, folder, sessions.Number(session), f.Mode(session))}
			}
		}
		return subscribe.Line{Now: records.TakesLine(d.o.C, folder, 0, f.Mode(session)), Later: records.TakesLineLater(d.o.C, folder)}
	}
	return f
}

// modeSkips is the permission mode in which a session skips permission questions.
const modeSkips = "bypassPermissions"

// opens are the folders, of the one named or for "" of those that go by the host's list,
// into whose sessions an item that begins turns lets more than it brings in itself: such a
// session takes a line from outside only with a setting that lets in other sessions' too.
func (d *Desk) opens(folder string) (out []string) {
	set := d.o.C.Settings()
	all := []string{folder}
	if folder == "" {
		all = slices.DeleteFunc(append([]string{core.EntryFolder}, set.Folders()...), func(f string) bool { _, own := lists.Own(set, f); return own })
	}
	for _, f := range all {
		skips := records.StartMode(d.o.C, f) == modeSkips
		_ = d.o.C.Tx(func(tx *store.Tx) error {
			list, err := records.Talks(d.o.C, tx, f)
			skips = skips || slices.ContainsFunc(list, func(t records.Talk) bool { return t.Open && t.Mode == modeSkips })
			return err
		})
		if skips && records.TakesLineLater(d.o.C, f) {
			out = append(out, f)
		}
	}
	return out
}

// peersData says whether the messages of other sessions are information alone in the
// folder, for "" in every folder.
func (d *Desk) peersData(folder string) bool {
	set := d.o.C.Settings()
	if folder != "" {
		return peersDataIn(set, folder)
	}
	return !slices.ContainsFunc(append([]string{core.EntryFolder}, set.Folders()...), func(f string) bool { return !peersDataIn(set, f) })
}

func peersDataIn(set *settings.Set, folder string) bool { return messaging.DataFor(set, folder) }
