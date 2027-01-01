package listdesk

// The page of the settings menu on which a delivery list is changed. The menu holds the
// list as text and asks here for each change of it, so that what an item is, which rows it
// has and what fits there is said in one place. Nothing is stored: saving is a change of
// the settings like any other.

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/able"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// Page answers the menu with a delivery list as it holds it, with one change made of it.
func (d *Desk) Page(call *core.Call) {
	var a decl.ListAsk
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	list, is := lists.Of(a.Key, a.Folder)
	set := d.o.C.Settings()
	if !is || list != "" && list != core.EntryFolder && !set.HasFolder(list) {
		badArgs(call, "%s of %q is no delivery list.", a.Key, a.Folder)
		return
	}
	draft, err := lists.ReadDraft(set, list, a.List, a.Host)
	if err != nil {
		badArgs(call, "The list cannot be read: %s.", err)
		return
	}
	var w parties.World
	var senders []decl.ListChoice
	if err := d.o.C.Tx(func(tx *store.Tx) (err error) {
		if w, err = parties.Look(d.o.C, tx); err == nil {
			senders, err = extapi.Senders(tx, core.Extensions(d.o.C), w.Folders)
		}
		return err
	}); err != nil {
		call.FailErr(logx.Code(err, "db_read"))
		return
	}
	out := decl.ListShown{}
	if a.Do != nil {
		if err := draft.Do(*a.Do, named(d.o.C, w)); err != nil {
			out.Refused = sentence(err)
		}
	}
	v := lists.View{Known: parties.Known(d.o.C, w), Offer: items.Offer{Senders: senders, Sessions: sessionsFor(d.o.C, w, list)}}
	if able.Opens(d.o.C) {
		v.Offer.New = items.NewSessions(w.Folders, list)
	}
	for _, s := range w.Sessions {
		if s.Gone && s.Address != "" {
			v.Archived = append(v.Archived, parties.WithoutHost(s.Address))
			if s.BackendGone {
				v.Ended = append(v.Ended, parties.WithoutHost(s.Address))
			}
		}
	}
	changed := draft.Changes()
	f := d.listFacts(changed)
	of := f.Page(changed[len(changed)-1], draft.Host(f.Names), notice.Off(set))
	v.Carriers, v.Of = f.Carriers, func(i int) ([]string, map[string][]string) { return of[i].Says, of[i].Notes }
	v.Saves = func(idle func(items.Item) string) []string { return f.Saves(changed[len(changed)-1], idle) }
	draft.Show(&out, v)
	call.Reply(out)
}

// named is what an item can name anew: a session that does not come back is none.
func named(c core.Core, w parties.World) items.Known {
	w.Sessions = slices.DeleteFunc(slices.Clone(w.Sessions), func(s records.SessionRecord) bool { return s.Gone })
	k := parties.Known(c, w)
	k.New = able.Opens(c)
	return k
}

// Nameable is what an item can name anew now, and the sessions among it as a menu offers
// them.
func (d *Desk) Nameable() (k items.Known, sessions []decl.ListChoice, err error) {
	err = d.o.C.Tx(func(tx *store.Tx) error {
		w, err := parties.Look(d.o.C, tx)
		k, sessions = named(d.o.C, w), sessionsFor(d.o.C, w, "")
		return err
	})
	return k, sessions, err
}

// sessionsFor are the sessions that an item of the folder's list may name, for "" those of
// every folder: the open ones first, then the newest.
func sessionsFor(c core.Core, w parties.World, folder string) []decl.ListChoice {
	var of []records.SessionRecord
	for _, s := range w.Sessions {
		if s.Address != "" && !s.Gone && c.Facts().OfAccountInUse(s.Organization) && (folder == "" || s.Folder == folder) {
			of = append(of, s)
		}
	}
	slices.SortStableFunc(of, func(a, b records.SessionRecord) int {
		if a.Active != b.Active {
			if a.Active {
				return -1
			}
			return 1
		}
		return b.Updated.Compare(a.Updated)
	})
	out := make([]decl.ListChoice, 0, len(of))
	for _, s := range of {
		address := parties.WithoutHost(s.Address)
		out = append(out, decl.ListChoice{Value: address, Label: strings.TrimSpace(address + "  " + s.Title)})
	}
	return out
}

// sentence is an error as a sentence, without the place that a list has it at.
func sentence(err error) string {
	if in := errors.Unwrap(err); in != nil && strings.HasPrefix(err.Error(), "item ") {
		err = in
	}
	return strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
}

// EditsSay is what the lists do once they are changed so, in sentences.
func (d *Desk) EditsSay(edits []extform.DeliveryEdit) (out []string) {
	if len(edits) == 0 {
		return nil
	}
	set := d.o.C.Settings()
	var changed []change.ListChange
	for _, e := range edits {
		list, _ := lists.Of(e.Key, e.Folder)
		_, own := lists.Own(set, list)
		changed = append(changed, change.ListChange{Key: e.Key, Folder: list, Was: lists.KeyDefaults.Text(lists.Effective(set, list)), Now: e.Value, Leaves: !own})
	}
	f := d.listFacts(changed)
	for _, c := range changed {
		for _, s := range f.Saves(c, nil) {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

func badArgs(call *core.Call, format string, a ...any) {
	call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: fmt.Sprintf(format, a...)})
}
