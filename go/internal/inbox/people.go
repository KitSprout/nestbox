package inbox

// People elsewhere, reached through inbox extensions. An inbox extension
// registers the people it carries messages to; a session writes to
// person:<name> with the inbox's own tools; the message is handed to the
// extension as an item, and the extension says how far it has come. A message
// from a person comes in by nestbox api send --person, and each change of its
// state is handed back to the extension where it asks for that. Without an
// inbox extension installed none of this runs: every path starts from one.

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// RemoteHeld is the progress of a message to a person until its extension
// says more.
const RemoteHeld = "held"

// StateDeleted is the state handed back for a message from a person that was
// deleted.
const StateDeleted = "deleted"

// handedBack are the states an inbox extension is told of for a message it
// brought in.
var handedBack = []string{StateRead, StateInProgress, StateDone, StateSkipped, StateExpired, StateDeleted}

// inboxNamed says whether name is an installed inbox extension.
func inboxNamed(lay layout.Layout, name string) bool {
	s, ok := extension.SendingOf(lay, name)
	return ok && s.Inbox != nil
}

// inboxes are the installed inbox extensions that carry messages to people.
func (m *Module) inboxes() []extension.InboxExtension {
	return slices.DeleteFunc(extension.InboxExtensions(m.c.Layout()), func(x extension.InboxExtension) bool {
		return !x.Inbox.Carries(extension.KindPerson)
	})
}

// saveStatus writes a message's status; a message from a person whose state
// changed is handed back to the extension that brought it in.
func (m *Module) saveStatus(tx *store.Tx, r record) error {
	old := ""
	if r.Source.Type == SourcePerson {
		if err := tx.QueryRow(`SELECT state FROM inbox_history WHERE msg_id = ?`, r.ID).Scan(&old); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if err := storeStatus(tx, r); err != nil {
		return err
	}
	if r.Source.Type == SourcePerson && old != r.State {
		return m.handBack(tx, r, r.State)
	}
	return nil
}

// handBack writes an item of the kind state for the inbox extension that
// brought r in, when it takes such items.
func (m *Module) handBack(tx *store.Tx, r record, state string) error {
	if r.Source.Type != SourcePerson || r.Via == "" || !slices.Contains(handedBack, state) {
		return nil
	}
	s, ok := extension.SendingOf(m.c.Layout(), r.Via)
	if !ok || s.Inbox == nil || !extension.Takes(s.Subscribe, extension.TakesState) {
		return nil
	}
	now := m.c.Now()
	it := record{Message: Message{Schema: schema, ID: "msg-" + logx.NewCID(now), Kind: KindState, Source: Source{Type: SourceNestbox},
		Target: Target{Type: TargetExtension, Address: extension.Address(r.Via)}, CreatedAt: now, ReplyTo: r.ID,
		Ended:     &Ended{State: state, SourceMsgID: r.SourceMsgID},
		Body:      fmt.Sprintf("The message from %s is %s: %s", fromText(r.Message), strings.ReplaceAll(state, "_", " "), firstWords(r.Body, firstWordsMax)),
		ExpiresAt: lastDay(nil, now)}}
	it.State, it.StateChangedAt, it.UnreadSince = StateUnread, now, now
	it.step(Step{At: now, What: stepWritten, By: "nestbox", State: StateUnread})
	if err := insert(tx, it); err != nil {
		return err
	}
	tx.AfterCommit(func() {
		m.armExpiry()
		m.hand.Look()
	})
	return nil
}

// replacePeople puts the list of the extension name in place of its earlier
// one.
func replacePeople(tx *store.Tx, name string, people []extension.Person) error {
	if _, err := tx.Exec(`DELETE FROM extension_people WHERE extension = ?`, name); err != nil {
		return err
	}
	for i, p := range people {
		if _, err := tx.Exec(`INSERT INTO extension_people (extension, pos, name, title, folders) VALUES (?, ?, ?, ?, ?)`,
			name, i, p.Name, p.Title, jsonText(p.Folders)); err != nil {
			return err
		}
	}
	return nil
}

// registered are the people of each extension, by its name.
func registered(tx *store.Tx) (map[string][]extension.Person, error) {
	rows, err := tx.Query(`SELECT extension, name, title, folders FROM extension_people ORDER BY extension, pos`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]extension.Person{}
	for rows.Next() {
		var ext, folders string
		var p extension.Person
		if err := rows.Scan(&ext, &p.Name, &p.Title, &folders); err != nil {
			return nil, err
		}
		fromJSON(folders, &p.Folders)
		out[ext] = append(out[ext], p)
	}
	return out, rows.Err()
}

// dropPeople takes away the people of the extensions that are no longer
// installed inbox extensions.
func (m *Module) dropPeople(tx *store.Tx) error {
	all, err := registered(tx)
	if err != nil {
		return err
	}
	for name := range all {
		if !inboxNamed(m.c.Layout(), name) {
			if err := replacePeople(tx, name, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// person is a target that names a person, as a write finds it.
type person struct {
	target resolved
	via    extension.InboxExtension
}

// resolvePerson reads a target of the form person:<name>[/<folder>], and an
// x/y whose x is no host this host knows while an inbox extension is
// installed. handled is false for any other target, which goes on as before.
func (m *Module) resolvePerson(tx *store.Tx, w world, d *Draft) (p person, handled bool, why *Refusal) {
	name, folder, isPerson := extension.PersonOf(d.To)
	if !isPerson {
		return person{}, false, nil
	}
	if d.ReplyTo != "" && d.Kind == KindReply {
		// A reply goes back through the extension that brought the message in.
		if orig, err := get(tx, d.ReplyTo); err == nil && orig.Source.Type == SourcePerson {
			for _, x := range m.inboxes() {
				if x.Name == orig.Via {
					return person{target: resolved{Target: Target{Type: TargetPerson, Address: orig.Source.Address}}, via: x}, true, nil
				}
			}
			return person{}, true, &Refusal{Reason: ReasonExtensionRemoved, Message: fmt.Sprintf("Message %s came in through "+
				"extension %s, which was removed, so the reply cannot be carried back; nothing was sent.", orig.ID, orig.Via)}
		}
	}
	list := m.inboxes()
	if len(list) == 0 {
		return person{}, true, &Refusal{Reason: ReasonTargetUnknown, Message: fmt.Sprintf("This host has no folder or session %s; nothing was sent.", d.To)}
	}
	unknown := &Refusal{Reason: ReasonTargetUnknown, Message: fmt.Sprintf("No person %s is registered; call inbox_targets to "+
		"see whom this session can write to. Nothing was sent.", strings.TrimSpace(d.To))}
	if extension.CheckPersonName(name) != nil {
		return person{}, true, unknown
	}
	all, err := registered(tx)
	if err != nil {
		return person{}, true, &Refusal{Reason: ReasonTargetUnknown, Message: "The people cannot be read; nothing was sent."}
	}
	var found []extension.InboxExtension
	for _, x := range list {
		if slices.ContainsFunc(all[x.Name], func(p extension.Person) bool { return p.Name == name }) {
			found = append(found, x)
		}
	}
	switch len(found) {
	case 0:
		return person{}, true, unknown
	case 1:
		return person{target: resolved{Target: Target{Type: TargetPerson, Address: extension.PersonAddress(name, folder)}}, via: found[0]}, true, nil
	}
	names := make([]string, len(found))
	for i, x := range found {
		names[i] = x.Name
	}
	return person{}, true, &Refusal{Reason: ReasonTargetAmbiguous, Message: fmt.Sprintf("Person %s is registered by %s; "+
		"nothing was sent.", name, strings.Join(names, " and "))}
}

// otherHostRefusal is the refusal of an x/y whose x is no host this host
// knows, while an inbox extension is installed: it may be meant for a person.
func (m *Module) otherHostRefusal(to string) *Refusal {
	to = strings.TrimSpace(to)
	if strings.Count(to, "/") != 1 || len(m.inboxes()) == 0 {
		return nil
	}
	host, _, _ := strings.Cut(to, "/")
	return &Refusal{Reason: ReasonTargetUnknown, Message: fmt.Sprintf("This host knows no host %s; to write to a person "+
		"through an inbox extension, write person:%s. Nothing was sent.", host, to)}
}

// mayWritePerson says why the draft's sender may not write to a person
// through the extension x; nil when it may.
func mayWritePerson(d *Draft, x extension.InboxExtension) *Refusal {
	if d.Kind == KindReply && d.ReplyTo != "" {
		return nil
	}
	if d.Source.Type != SourceSession || !x.Sending.From.In(d.Source.Folder) {
		return &Refusal{Reason: ReasonNotAllowed, Message: fmt.Sprintf("Sessions of %s may not write to people through "+
			"extension %s; run 'nestbox extensions set %s' in a terminal to allow it.", orNone(d.Source.Folder), x.Name, x.Name)}
	}
	if _, matches := extension.TakeFor(x.Sending.Subscribe, KindMessage, namesOf(d.Source), d.Labels); !matches {
		return &Refusal{Reason: ReasonNotAllowed, Message: fmt.Sprintf("Extension %s takes only %s; nothing was sent.",
			x.Name, extension.What(x.Sending.Subscribe))}
	}
	return nil
}

// peopleOp takes an inbox extension's list of people.
func (m *Module) peopleOp(call *core.Call) {
	var a extension.PeopleArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	s, ok := extension.SendingOf(m.c.Layout(), a.From)
	switch {
	case !ok || !s.Holds(a.Credential):
		call.Fail(&api.Error{Code: "not_allowed", Exit: api.ExitNotAllowed, Message: fmt.Sprintf("No installed extension %q "+
			"has this credential; nothing was changed.", a.From)})
		return
	case s.Inbox == nil:
		call.Fail(&api.Error{Code: "not_allowed", Exit: api.ExitNotAllowed, Message: fmt.Sprintf("Extension %s is no inbox "+
			"extension: its manifest has no inbox. Nothing was changed.", a.From)})
		return
	}
	if a.People == nil {
		badArgs(call, "people: the list is missing; an empty list [] unregisters everyone. Nothing was changed.")
		return
	}
	seen := map[string]bool{}
	for i, p := range a.People {
		at := fmt.Sprintf("person %d", i+1)
		if p.Name != "" {
			at = fmt.Sprintf("person %d (%s)", i+1, p.Name)
		}
		var bad string
		if err := extension.CheckPersonName(p.Name); err != nil {
			bad = err.Error()
		} else if seen[p.Name] {
			bad = "the name is there twice"
		} else if strings.ContainsAny(p.Title, "\n\r") {
			bad = "a title is one line"
		}
		for _, f := range p.Folders {
			if f == "" || strings.ContainsAny(f, "/ \n\r") {
				bad = fmt.Sprintf("the folder %q is no folder's name", f)
			}
		}
		if bad != "" {
			badArgs(call, "%s: %s; the list was not taken.", at, bad)
			return
		}
		seen[p.Name] = true
	}
	if err := m.c.Tx(func(tx *store.Tx) error { return replacePeople(tx, a.From, a.People) }); err != nil {
		call.FailErr(logx.Code(err, "db_write"))
		return
	}
	m.c.Log().Info("inbox.people", "an inbox extension registered its people", "extension", a.From, "people", len(a.People))
	call.Reply(extension.PeopleReply{People: len(a.People)})
}

// progressOp keeps how far a message to a person has come, as the extension
// that carries it says.
func (m *Module) progressOp(call *core.Call) {
	var a extension.ProgressArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if !slices.Contains(extension.ProgressStates, a.State) {
		badArgs(call, "state: %q is none of %s.", a.State, strings.Join(extension.ProgressStates, ", "))
		return
	}
	notAllowed := &api.Error{Code: "not_allowed", Exit: api.ExitNotAllowed, Message: fmt.Sprintf("Message %s was not handed "+
		"to extension %s; nothing was changed.", a.ID, a.From)}
	if s, ok := extension.SendingOf(m.c.Layout(), a.From); !ok || !s.Holds(a.Credential) || s.Inbox == nil {
		call.Fail(notAllowed)
		return
	}
	note := strings.Join(strings.Fields(a.Note), " ")
	if r := []rune(note); len(r) > extension.ProgressNoteMax {
		note = string(r[:extension.ProgressNoteMax])
	}
	var out extension.ProgressReply
	err := m.c.Tx(func(tx *store.Tx) error {
		r, err := get(tx, a.ID)
		if errors.Is(err, errNoMessage) || err == nil && (r.Target.Type != TargetPerson || r.Via != a.From) {
			return errNotHanded
		}
		if err != nil {
			return err
		}
		out = extension.ProgressReply{ID: r.ID, State: a.State, Change: r.Remote == nil || r.Remote.State != a.State}
		r.Remote = &Remote{State: a.State, At: m.c.Now().UTC(), Note: note}
		return storeStatus(tx, r)
	})
	switch {
	case errors.Is(err, errNotHanded):
		call.Fail(notAllowed)
	case err != nil:
		call.FailErr(logx.Code(err, "db_write"))
	default:
		call.Reply(out)
	}
}

var errNotHanded = errors.New("not handed to the extension")

// TargetsArgs are what inbox_targets and nestbox inbox targets take.
type TargetsArgs struct{}

// TargetsReply is whom a session can write to.
type TargetsReply struct {
	Host       string           `json:"host" doc:"this host's name"`
	Extensions []TargetsCarrier `json:"extensions" doc:"each inbox extension, which carries messages to people elsewhere; empty without one"`
	Rows       []TargetRow      `json:"rows" doc:"this host's folders, then each inbox extension's people"`
}

// TargetsCarrier is one inbox extension as the list of targets names it.
type TargetsCarrier struct {
	Name    string `json:"name" doc:"the extension"`
	State   string `json:"state" doc:"ok, or problem, as nestbox extensions shows it"`
	Service string `json:"service" doc:"its background service: running, starting, restarting, off, or - without one"`
}

// TargetRow is one target.
type TargetRow struct {
	Target string  `json:"target" doc:"what to write as to"`
	Kind   string  `json:"kind" doc:"folder or person"`
	Via    *string `json:"via" doc:"the inbox extension that carries messages to the person; null for a folder"`
	Title  *string `json:"title" doc:"the person's title; null for a folder, and for a person registered without one"`
}

// targetsOp lists whom a session can write to.
func (m *Module) targetsOp(call *core.Call) {
	out := TargetsReply{Host: m.c.Host(), Extensions: []TargetsCarrier{}, Rows: []TargetRow{}}
	var all map[string][]extension.Person
	list := m.inboxes()
	err := m.c.Tx(func(tx *store.Tx) error {
		w, err := m.lookWorld(tx)
		if err != nil {
			return err
		}
		for _, f := range w.folders {
			out.Rows = append(out.Rows, TargetRow{Target: f, Kind: TargetFolder})
		}
		if len(list) == 0 {
			return nil
		}
		all, err = registered(tx)
		return err
	})
	if err != nil {
		call.FailErr(err)
		return
	}
	listed := extension.ListAll(m.c.Layout(), extension.ThisHost(m.c.Version()))
	for _, x := range list {
		c := TargetsCarrier{Name: x.Name, State: "problem", Service: "-"}
		for _, e := range listed.Extensions {
			if e.Name == x.Name {
				c.State = e.State
				if e.Service != nil {
					c.Service = e.Service.State
				}
			}
		}
		out.Extensions = append(out.Extensions, c)
		via := x.Name
		for _, p := range all[x.Name] {
			var title *string
			if p.Title != "" {
				t := p.Title
				title = &t
			}
			out.Rows = append(out.Rows, TargetRow{Target: extension.PersonAddress(p.Name, ""), Kind: extension.KindPerson, Via: &via, Title: title})
			for _, f := range p.Folders {
				out.Rows = append(out.Rows, TargetRow{Target: extension.PersonAddress(p.Name, f), Kind: extension.KindPerson, Via: &via, Title: title})
			}
		}
	}
	if call.Tool == "" {
		call.Reply(out)
		return
	}
	call.Reply(targetsText(out))
}

// targetsText is the list of targets as a tool gives it.
func targetsText(t TargetsReply) string {
	var b strings.Builder
	fmt.Fprintf(&b, "This host (%s), its folders:", t.Host)
	for _, r := range t.Rows {
		if r.Kind == TargetFolder {
			b.WriteString(" " + r.Target)
		}
	}
	b.WriteString("\n")
	for _, c := range t.Extensions {
		fmt.Fprintf(&b, "People through %s (%s):\n", c.Name, c.State)
		n := 0
		for _, r := range t.Rows {
			if r.Via == nil || *r.Via != c.Name {
				continue
			}
			n++
			if r.Title != nil {
				fmt.Fprintf(&b, "  %s (%s)\n", r.Target, *r.Title)
			} else {
				fmt.Fprintf(&b, "  %s\n", r.Target)
			}
		}
		if n == 0 {
			b.WriteString("  none registered\n")
		}
	}
	return b.String()
}

// personTitle is how a list names a person who wrote: their title or name,
// with the extension that brought the message in and where they wrote.
func personTitle(r Message) string {
	if r.Source.Type != SourcePerson || r.Person == nil {
		return ""
	}
	who := r.Person.Name
	if r.Person.Title != nil && *r.Person.Title != "" {
		who = *r.Person.Title
	}
	where := ""
	if r.Person.Device != nil && *r.Person.Device != "" {
		where = *r.Person.Device
	} else if r.Person.Host != nil && *r.Person.Host != "" {
		where = *r.Person.Host
	}
	if where == "" {
		return fmt.Sprintf("%s (via %s)", who, r.Via)
	}
	return fmt.Sprintf("%s (via %s, %s)", who, r.Via, where)
}

// personOf is the person of nestbox api send --person, as a message keeps it.
func personOf(p *extension.PersonInput) *Person {
	if p == nil {
		return nil
	}
	opt := func(s string) *string {
		if s = strings.TrimSpace(s); s == "" {
			return nil
		}
		return &s
	}
	return &Person{Name: p.Name, AccountID: opt(p.AccountID), Title: opt(p.Title), Mail: opt(p.Mail), Device: opt(p.Device),
		Host: opt(p.Host), SentAt: opt(p.SentAt)}
}
