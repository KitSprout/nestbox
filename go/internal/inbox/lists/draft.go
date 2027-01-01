package lists

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/decl"
	"nestbox/internal/inbox/items"
	"nestbox/internal/settings"
)

// Draft is a list as it is changed in the settings menu and not saved yet. Its items stand
// as the settings file has them, so that what is not changed is written back as it was,
// whatever it is.
type Draft struct {
	folder  string // whose list it is; "" for the host's
	own     []any
	has     bool   // it has items of its own; else the host's count
	host    []any  // the host's list as it is changed
	stands  string // the list that counts now, by which an item is new or changed
	hostNow string // the host's now
	stored  bool   // the folder has a list of its own now
}

// ReadDraft reads the list of a folder, "" for the host's, as the menu holds it: list ""
// where it has none of its own, and host the host's then.
func ReadDraft(set *settings.Set, folder, list, host string) (*Draft, error) {
	d := &Draft{folder: folder, has: list != "" || folder == "", stands: KeyDefaults.Text(Effective(set, folder)), hostNow: KeyDefaults.Text(Effective(set, ""))}
	switch folder {
	case "":
		d.stored = KeyDefaults.Own(set, "") != ""
	default:
		_, d.stored = Own(set, folder)
	}
	var err, hostErr error
	d.own, err = KeyDefaults.Read(list)
	d.host, hostErr = KeyDefaults.Read(host)
	return d, errors.Join(err, hostErr)
}

// raw is the list that counts.
func (d *Draft) raw() []any {
	if d.has {
		return d.own
	}
	return d.host
}

// Do makes one change. A folder that follows the host's list gets a copy of it by the first.
func (d *Draft) Do(do decl.ListDo, k items.Known) error {
	next := slices.Clone(d.raw())
	if do.What != decl.ListAdd && (do.Item < 0 || do.Item >= len(next)) {
		return errors.New("the list has no such item")
	}
	switch do.What {
	case decl.ListAdd:
		next = append(next, items.Blank())
	case decl.ListDrop:
		next = slices.Delete(next, do.Item, do.Item+1)
	case decl.ListMove:
		if do.To < 0 || do.To >= len(next) {
			return errors.New("the list has no such place")
		}
		it := next[do.Item]
		next = slices.Insert(slices.Delete(next, do.Item, do.Item+1), do.To, it)
	case decl.ListSet:
		if err := items.Settable(next[do.Item], do.Field, k.Hosts); err != nil {
			return err
		}
		it, err := items.With(next[do.Item], do.Field, do.Values, k.Hosts)
		if err != nil {
			return err
		}
		if err := Refuse(d.folder, d.stands, KeyDefaults.Text([]any{it}), k); err != nil {
			return err
		}
		next[do.Item] = it
	default:
		return fmt.Errorf("a list has no change %q", do.What)
	}
	d.own, d.has = next, true
	return nil
}

// text is the list as its file is to have it; "" where nothing is to stand there: a folder
// that followed the host's list and has the same again follows it still.
func (d *Draft) text() string {
	text := KeyDefaults.Text(d.own)
	switch {
	case !d.has:
		return ""
	case d.stored:
	case d.folder == "" && len(d.own) == 0, d.folder != "" && text == KeyDefaults.Text(d.host):
		return ""
	}
	return text
}

// View is what a draft is shown against.
type View struct {
	Known    items.Known // every session, an archived one too
	Archived []string    // those that do not come back
	Ended    []string    // those of them that were not archived
	Offer    items.Offer
	Carriers func(target string) []string
	// Of is what the item i does: says as a whole, and notes by the field they are about.
	Of func(i int) (says []string, notes map[string][]string)
	// Saves is what saving the draft does; idle says why an item does nothing, "" where it does.
	Saves func(idle func(items.Item) string) []string
}

// Changes are the lists that the draft makes other ones of, or shows: its own, or the
// host's where it has none, and before it the host's where that is changed too.
func (d *Draft) Changes() []change.ListChange {
	host := change.ListChange{Key: KeyDefaults.Name(), Was: d.hostNow, Now: KeyDefaults.Text(d.host)}
	c := change.ListChange{Key: KeyFolder.Name(), Folder: d.folder, Was: d.stands, Now: KeyDefaults.Text(d.raw()), Leaves: !d.stored && d.text() != ""}
	switch {
	case d.folder == "":
		host.Now = KeyDefaults.Text(d.own)
		return []change.ListChange{host}
	case d.text() == "" && !d.stored:
		return []change.ListChange{host}
	case d.folder == core.EntryFolder:
		c.Key = KeyEntry.Name()
	}
	c.Returns = d.text() == ""
	return []change.ListChange{host, c}
}

// Host is the host's list as it is changed, read.
func (d *Draft) Host(hosts []string) items.List {
	raw := d.host
	if d.folder == "" {
		raw = d.own
	}
	return items.Read("", raw, hosts)
}

// Show puts the draft into words.
func (d *Draft) Show(out *decl.ListShown, v View) {
	out.List, out.About, out.Items = d.text(), d.about(), []decl.ListItem{}
	folder, raw := d.folder, d.raw()
	if out.List == "" {
		folder = ""
	}
	read := items.Read(folder, raw, v.Known.Hosts)
	l := read.Against(v.Known)
	idle := map[int]items.Idle{}
	for _, x := range l.Idle(v.Carriers) {
		idle[x.Item] = x
	}
	for i, it := range l.Items {
		x := decl.ListItem{Name: it.Name(), Tail: read.Items[i].Tail(), Rows: it.Rows(v.Offer)} // the way as it is written
		if read.Items[i].ReadOnly() {                                                           // of another version, or written wrongly
			x.Name, x.Tail = strings.TrimSuffix(strings.TrimPrefix(KeyDefaults.Text([]any{it.Written}), "["), "]"), ""
		}
		x.Marks = marks(it, idle, i, folder, v)
		if len(x.Marks) == 0 {
			var notes map[string][]string
			x.Says, notes = v.Of(i)
			for j := range x.Rows {
				x.Rows[j].Notes = notes[x.Rows[j].Field]
			}
		}
		out.Items = append(out.Items, x)
	}
	if c := d.Changes(); c[len(c)-1].Was == c[len(c)-1].Now && !c[len(c)-1].Leaves && !c[len(c)-1].Returns {
		return
	}
	out.Says = v.Saves(func(it items.Item) string {
		for i := range l.Items {
			if Text(l.Items[i].Written) == Text(it.Written) && len(out.Items[i].Marks) > 0 {
				return fmt.Sprintf("Row %d: %s", i+1, strings.Join(out.Items[i].Marks, " "))
			}
		}
		return ""
	})
}

// marks say why the item does nothing, or less than it says.
func marks(it items.Item, idle map[int]items.Idle, i int, folder string, v View) (out []string) {
	for _, u := range it.Unknown {
		out = append(out, "This version of nestbox does not know "+u+", which matches nothing.")
	}
	s := it.Session
	elsewhere := folder != "" && s.Folder != "" && s.Folder != folder // no message can come in by it
	switch {
	case elsewhere:
	case it.Held != "":
		out = append(out, "Its messages wait in the inbox: "+it.Held+".")
	case it.Away:
		out = append(out, s.Address+" belongs to another account, which is not in use.")
	case slices.Contains(v.Ended, s.Address):
		out = append(out, "It needs another session: "+s.Address+" has ended.")
	case slices.Contains(v.Archived, s.Address):
		out = append(out, "It needs another session: "+s.Address+" is archived.")
	}
	x, is := idle[i]
	switch {
	case !is || len(it.Unknown) > 0 && x.By == items.Nothing:
	case x.By != items.Nothing:
		out = append(out, fmt.Sprintf("Never decides: row %d takes its messages.", x.By+1))
	case elsewhere:
		out = append(out, "Never decides: its session is of "+s.Folder+", and this list is for "+folder+".")
	default:
		out = append(out, "Matches no message.")
	}
	return out
}

func (d *Draft) about() string {
	const first = "The first row that matches a message decides; what none matches waits in the inbox."
	who := d.folder
	if who == core.EntryFolder {
		who = "the entry"
	}
	switch follows := d.text() == ""; {
	case d.folder == "":
		return first + " This list counts for every folder without its own, and alone for messages of no folder."
	case follows:
		return first + " These are the host default's: " + who + " has no list of its own. The first change here gives it a copy, which follows the host default no longer."
	case !d.stored:
		return first + " Once saved, " + who + " has this list of its own and follows the host default no longer."
	}
	return first
}
