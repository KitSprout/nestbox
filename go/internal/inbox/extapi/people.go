package extapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// kindFolder is a folder of this host among the targets.
const kindFolder = "folder"

// Side is what the inbox gives: its folders, and the messages handed to an
// inbox extension.
type Side interface {
	// Folders are this host's listed folders, the entry first.
	Folders(tx *store.Tx) ([]string, error)
	// Progress keeps how far the message id handed to the extension from has
	// come; handed is false for a message not handed to it.
	Progress(tx *store.Tx, id, from string, r messaging.Remote) (changed, handed bool, err error)
}

type service struct {
	c    core.Core
	side Side
}

// Start registers the handlers of the api's people, progress and delivery
// questions, and of the list of targets.
func Start(c core.Core, side Side) {
	s := &service{c: c, side: side}
	c.Handle(extension.OpAPIPeople, s.peopleOp)
	c.Handle(extension.OpAPIProgress, s.progressOp)
	c.Handle(extension.OpDelivery, s.deliveryOp)
	c.Handle(OpTargets, s.targetsOp)
	core.Extensions(c).CountTargets(s.count)
}

func badArgs(call *core.Call, format string, a ...any) {
	call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: fmt.Sprintf(format, a...)})
}

// Inboxes are the installed inbox extensions that carry messages to people.
func Inboxes(known installed.Known) []extension.InboxExtension {
	return slices.DeleteFunc(known.Inboxes(), func(x extension.InboxExtension) bool {
		return !x.Inbox.Carries(manifest.KindPerson)
	})
}

func foldersText(f []string) string {
	if len(f) == 0 {
		return ""
	}
	b, _ := json.Marshal(f)
	return string(b)
}

// ReplacePeople puts the list of the extension name in place of its earlier
// one.
func ReplacePeople(tx *store.Tx, name string, people []extension.Person) error {
	if _, err := tx.Exec(`DELETE FROM extension_people WHERE extension = ?`, name); err != nil {
		return err
	}
	for i, p := range people {
		if _, err := tx.Exec(`INSERT INTO extension_people (extension, pos, name, title, folders) VALUES (?, ?, ?, ?, ?)`,
			name, i, p.Name, p.Title, foldersText(p.Folders)); err != nil {
			return err
		}
	}
	return nil
}

// Registered are the people of each extension, by its name.
func Registered(tx *store.Tx) (map[string][]extension.Person, error) {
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
		if folders != "" {
			_ = json.Unmarshal([]byte(folders), &p.Folders)
		}
		out[ext] = append(out[ext], p)
	}
	return out, rows.Err()
}

// count is how many targets each extension registered, by their scheme.
func (s *service) count() map[string]map[string]int {
	out := map[string]map[string]int{}
	err := s.c.Tx(func(tx *store.Tx) error {
		all, err := Registered(tx)
		for name, people := range all {
			out[name] = map[string]int{manifest.KindPerson: len(people)}
		}
		return err
	})
	if err != nil {
		s.c.Log().WarnErr("inbox.people", logx.Code(err, "db_read"), "the people could not be counted")
	}
	return out
}

// peopleOp takes an inbox extension's list of people.
func (s *service) peopleOp(call *core.Call) {
	var a extension.PeopleArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	call.Later()
	core.Extensions(s.c).Fresh(a.From, func() { s.people(call, a) })
}

func (s *service) people(call *core.Call, a extension.PeopleArgs) {
	x, ok := core.Extensions(s.c).Sending(a.From)
	switch {
	case !ok || !x.Holds(a.Credential):
		call.Fail(&api.Error{Code: "not_allowed", Exit: api.ExitNotAllowed, Message: fmt.Sprintf("No installed extension %q "+
			"has this credential; nothing was changed.", a.From)})
		return
	case x.Inbox == nil:
		call.Fail(&api.Error{Code: "not_allowed", Exit: api.ExitNotAllowed, Message: fmt.Sprintf("Extension %s is no inbox "+
			"extension: its manifest has no inbox. Nothing was changed.", a.From)})
		return
	}
	if why := core.Extensions(s.c).Silent(a.From); why != "" {
		call.Fail(&api.Error{Code: "not_allowed", Exit: api.ExitNotAllowed, Message: fmt.Sprintf("Extension %s cannot be used "+
			"now: %s; nothing was changed.", a.From, why)})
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
		if err := manifest.CheckPersonName(p.Name); err != nil {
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
	if err := s.c.Tx(func(tx *store.Tx) error { return ReplacePeople(tx, a.From, a.People) }); err != nil {
		call.FailErr(logx.Code(err, "db_write"))
		return
	}
	s.c.Log().Info("inbox.people", "an inbox extension registered its people", "extension", a.From, "people", len(a.People))
	call.Reply(extension.PeopleReply{People: len(a.People)})
}

// progressOp keeps how far a message to a person has come, as the extension
// that carries it says.
func (s *service) progressOp(call *core.Call) {
	var a extension.ProgressArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if !slices.Contains(extension.ProgressStates, a.State) {
		badArgs(call, "state: %q is none of %s.", a.State, strings.Join(extension.ProgressStates, ", "))
		return
	}
	call.Later()
	core.Extensions(s.c).Fresh(a.From, func() { s.progress(call, a) })
}

func (s *service) progress(call *core.Call, a extension.ProgressArgs) {
	notAllowed := &api.Error{Code: "not_allowed", Exit: api.ExitNotAllowed, Message: fmt.Sprintf("Message %s was not handed "+
		"to extension %s; nothing was changed.", a.ID, a.From)}
	if x, ok := core.Extensions(s.c).Sending(a.From); !ok || !x.Holds(a.Credential) || x.Inbox == nil {
		call.Fail(notAllowed)
		return
	}
	if why := core.Extensions(s.c).Silent(a.From); why != "" {
		call.Fail(&api.Error{Code: "not_allowed", Exit: api.ExitNotAllowed, Message: fmt.Sprintf("Extension %s cannot be used "+
			"now: %s; nothing was changed.", a.From, why)})
		return
	}
	note := extension.CutReason(strings.Join(strings.Fields(a.Note), " "))
	var out extension.ProgressReply
	err := s.c.Tx(func(tx *store.Tx) error {
		changed, handed, err := s.side.Progress(tx, a.ID, a.From, messaging.Remote{State: a.State, At: s.c.Now().UTC(), Note: note})
		if err == nil && !handed {
			return errNotHanded
		}
		out = extension.ProgressReply{ID: a.ID, State: a.State, Change: changed}
		return err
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
func (s *service) targetsOp(call *core.Call) {
	call.Later()
	core.Extensions(s.c).Listed("", func(rows []extension.Listed, err error) {
		if err != nil {
			call.FailErr(logx.Code(err, "file_read"))
			return
		}
		s.targets(call, rows)
	})
}

func (s *service) targets(call *core.Call, listed []extension.Listed) {
	out := TargetsReply{Host: s.c.Host(), Extensions: []TargetsCarrier{}, Rows: []TargetRow{}}
	var all map[string][]extension.Person
	list := Inboxes(core.Extensions(s.c))
	err := s.c.Tx(func(tx *store.Tx) error {
		folders, err := s.side.Folders(tx)
		if err != nil {
			return err
		}
		for _, f := range folders {
			out.Rows = append(out.Rows, TargetRow{Target: f, Kind: kindFolder})
		}
		if len(list) == 0 {
			return nil
		}
		all, err = Registered(tx)
		return err
	})
	if err != nil {
		call.FailErr(err)
		return
	}
	for _, x := range list {
		c := TargetsCarrier{Name: x.Name, State: "problem", Service: "-"}
		for _, e := range listed {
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
			out.Rows = append(out.Rows, TargetRow{Target: manifest.PersonAddress(p.Name, ""), Kind: manifest.KindPerson, Via: &via, Title: title})
			for _, f := range p.Folders {
				out.Rows = append(out.Rows, TargetRow{Target: manifest.PersonAddress(p.Name, f), Kind: manifest.KindPerson, Via: &via, Title: title})
			}
		}
	}
	call.Reply(out)
}

// Person is who wrote a message from elsewhere, as the inbox extension that
// brought it in says.
type Person struct {
	Name      string  `json:"name" doc:"the person's name"`
	AccountID *string `json:"account_id" doc:"their account; null when not given"`
	Title     *string `json:"title" doc:"the name they are shown by; null when not given"`
	Mail      *string `json:"mail" doc:"their mail address; null when not given"`
	Device    *string `json:"device" doc:"the device they wrote on; null when not given"`
	Host      *string `json:"host" doc:"the host they wrote on; null when not given"`
	SentAt    *string `json:"sent_at" doc:"when they sent it, as the extension gave it; null when not given"`
}

// PersonOf is the person of nestbox api send --person, as a message keeps it.
func PersonOf(p *extension.PersonInput) *Person {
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

// Find is the inbox extension of list that registered the person name, as
// to names them; else the reason and the sentence of the refusal.
func Find(tx *store.Tx, list []extension.InboxExtension, name, to string) (x extension.InboxExtension, reason, why string) {
	if len(list) == 0 {
		return x, "target_unknown", fmt.Sprintf("This host has no folder or session %s; nothing was sent.", to)
	}
	unknown := fmt.Sprintf("No person %s is registered; call inbox_targets to see whom this session can write to. "+
		"Nothing was sent.", strings.TrimSpace(to))
	if manifest.CheckPersonName(name) != nil {
		return x, "target_unknown", unknown
	}
	all, err := Registered(tx)
	if err != nil {
		return x, "target_unknown", "The people cannot be read; nothing was sent."
	}
	var found []string
	for _, e := range list {
		if slices.ContainsFunc(all[e.Name], func(p extension.Person) bool { return p.Name == name }) {
			found, x = append(found, e.Name), e
		}
	}
	switch len(found) {
	case 0:
		return x, "target_unknown", unknown
	case 1:
		return x, "", ""
	}
	return x, "target_ambiguous", fmt.Sprintf("Person %s is registered by %s; nothing was sent.", name, strings.Join(found, " and "))
}

// MayWrite says why a sender may not write to people through x; "" when it
// may. A session of folder may where the extension's row allows the folder
// and an entry of the kind message takes the sender, by its names, and labels.
func MayWrite(x extension.InboxExtension, session bool, folder string, names, labels []string) string {
	if !session || !x.Sending.From.In(folder) {
		if folder == "" {
			folder = "none"
		}
		return fmt.Sprintf("Sessions of %s may not write to people through extension %s; run 'nestbox extensions set %s' "+
			"in a terminal to allow it.", folder, x.Name, x.Name)
	}
	if _, ok := manifest.TakeFor(x.Sending.Subscribe, manifest.TakesMessage, names, labels); !ok {
		return fmt.Sprintf("Extension %s takes only %s; nothing was sent.", x.Name, manifest.What(x.Sending.Subscribe))
	}
	return ""
}

// Title is how a list names a person who wrote: their title or name, with
// the extension that brought the message in, via, and where they wrote.
func Title(p *Person, via string) string {
	if p == nil {
		return ""
	}
	who, where := p.Name, ""
	if p.Title != nil && *p.Title != "" {
		who = *p.Title
	}
	if p.Device != nil && *p.Device != "" {
		where = *p.Device
	} else if p.Host != nil && *p.Host != "" {
		where = *p.Host
	}
	if where == "" {
		return fmt.Sprintf("%s (via %s)", who, via)
	}
	return fmt.Sprintf("%s (via %s, %s)", who, via, where)
}
