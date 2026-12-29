package inbox

// The page of the settings menu on which a delivery list is changed. The menu holds the
// list as text and asks here for each change of it, so that what an item is, which rows it
// has and what fits there is said in one place. Nothing is stored: saving is a change of
// the settings like any other.

import (
	"errors"
	"slices"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// listPage shows a delivery list as the menu holds it, with one change made of it.
func (m *Module) listPage(call *core.Call) {
	var a decl.ListAsk
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	list, is := lists.Of(a.Key, a.Folder)
	set := m.c.Settings()
	if !is || list != "" && list != core.EntryFolder && !set.HasFolder(list) {
		badArgs(call, "%s of %q is no delivery list.", a.Key, a.Folder)
		return
	}
	d, err := lists.ReadDraft(set, list, a.List, a.Host)
	if err != nil {
		badArgs(call, "The list cannot be read: %s.", err)
		return
	}
	var w parties.World
	var senders []decl.ListChoice
	if err := m.c.Tx(func(tx *store.Tx) (err error) {
		if w, err = parties.Look(m.c, tx); err == nil {
			senders, err = extapi.Senders(tx, core.Extensions(m.c), w.Folders)
		}
		return err
	}); err != nil {
		call.FailErr(logx.Code(err, "db_read"))
		return
	}
	out := decl.ListShown{}
	if a.Do != nil {
		if err := d.Do(*a.Do, named(m.c, w)); err != nil {
			out.Refused = sentence(err)
		}
	}
	v := lists.View{Known: parties.Known(m.c, w), Offer: items.Offer{Senders: senders, Sessions: sessionsFor(m.c, w, list)}}
	for _, s := range w.Sessions {
		if s.Gone && s.Address != "" {
			v.Archived = append(v.Archived, parties.WithoutHost(s.Address))
		}
	}
	changed := d.Changes()
	f := m.listFacts(changed)
	of := f.Page(changed[len(changed)-1], d.Host(f.Names), notice.Off(set))
	v.Carriers, v.Of = f.Carriers, func(i int) ([]string, map[string][]string) { return of[i].Says, of[i].Notes }
	d.Show(&out, v)
	if c := changed[len(changed)-1]; c.Was != c.Now || c.Leaves || c.Returns {
		out.Says = f.Asked([]change.ListChange{c})
	}
	call.Reply(out)
}

// named is what an item can name anew: a session that does not come back is none.
func named(c core.Core, w parties.World) items.Known {
	w.Sessions = slices.DeleteFunc(slices.Clone(w.Sessions), func(s records.SessionRecord) bool { return s.Gone })
	return parties.Known(c, w)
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
