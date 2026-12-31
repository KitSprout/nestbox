package extapi

import (
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// Side is what the inbox gives: its folders, and the messages handed to an
// inbox extension.
type Side interface {
	// Folders are this host's listed folders, the entry first.
	Folders(tx *store.Tx) ([]string, error)
	// Progress keeps how far the message id handed to the extension from has
	// come; handed is false for a message not handed to it.
	Progress(tx *store.Tx, id, from string, r messaging.Remote) (changed, handed bool, err error)
	// Nameable is what an item of a delivery list can name now, and the sessions among it
	// as a menu offers them.
	Nameable() (items.Known, []decl.ListChoice, error)
	// ListsSay is what the delivery lists do once they are changed so, in sentences.
	ListsSay(edits []extform.DeliveryEdit) []string
}

type service struct {
	c    core.Core
	side Side
}

// Start registers the handlers of the delivery questions and of the list of targets.
func Start(c core.Core, side Side) {
	s := &service{c: c, side: side}
	c.Handle(extform.OpDelivery, s.deliveryOp)
	c.Handle(OpTargets, s.targetsOp)
	core.Extensions(c).ProgressedBy(func(tx *store.Tx, name, id, state, note string) (bool, error) {
		_, handed, err := side.Progress(tx, id, name, messaging.Remote{State: state, At: c.Now().UTC(), Note: note})
		return handed, err
	})
}

func badArgs(call *core.Call, format string, a ...any) {
	call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: fmt.Sprintf(format, a...)})
}

// Inboxes are the installed inbox extensions, each with the schemes of its targets.
func Inboxes(known installed.Known) []extform.InboxExtension {
	return slices.DeleteFunc(known.Inboxes(), func(x extform.InboxExtension) bool { return len(x.Inbox.Schemes) == 0 })
}

// TargetsArgs are what inbox_targets and nestbox inbox targets take.
type TargetsArgs struct{}

// TargetsReply is whom a session can write to.
type TargetsReply struct {
	Host       string           `json:"host" doc:"this host's name"`
	Extensions []TargetsCarrier `json:"extensions" doc:"each extension that a row names in via; empty without one"`
	Rows       []TargetRow      `json:"rows" doc:"this host's folders, then the targets that extensions registered, each folder of one as a row of its own"`
}

// TargetsCarrier is one inbox extension as the list of targets names it.
type TargetsCarrier struct {
	Name    string `json:"name" doc:"the extension"`
	State   string `json:"state" doc:"ok, or problem, as nestbox extensions shows it"`
	Service string `json:"service" doc:"the state of its background service, as nestbox extensions shows it, or - without one"`
}

// TargetRow is one target.
type TargetRow struct {
	Target string  `json:"target" doc:"what to write as to"`
	Via    *string `json:"via" doc:"the extension that registered it and carries messages to it; null for a folder"`
	Title  *string `json:"title" doc:"its name as people read it; null for a folder, and for a target registered without one"`
}

// targetsOp lists whom a session can write to.
func (s *service) targetsOp(call *core.Call) {
	call.Later()
	core.Extensions(s.c).Listed("", func(rows []extform.Listed, err error) {
		if err != nil {
			call.FailErr(logx.Code(err, "file_read"))
			return
		}
		s.targets(call, rows)
	})
}

func (s *service) targets(call *core.Call, listed []extform.Listed) {
	out := TargetsReply{Host: s.c.Host(), Extensions: []TargetsCarrier{}, Rows: []TargetRow{}}
	var all map[string][]extform.Target
	list := Inboxes(core.Extensions(s.c))
	err := s.c.Tx(func(tx *store.Tx) error {
		folders, err := s.side.Folders(tx)
		if err != nil {
			return err
		}
		for _, f := range folders {
			out.Rows = append(out.Rows, TargetRow{Target: f})
		}
		if len(list) == 0 {
			return nil
		}
		all, err = core.Extensions(s.c).Targets(tx)
		return err
	})
	if err != nil {
		call.FailErr(err)
		return
	}
	for _, x := range list {
		rows := rowsOf(x, all[x.Name])
		if len(rows) == 0 {
			continue
		}
		out.Rows = append(out.Rows, rows...)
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
	}
	call.Reply(out)
}

// rowsOf are the targets that x registered, each folder of one as a row of its own.
func rowsOf(x extform.InboxExtension, targets []extform.Target) (rows []TargetRow) {
	for _, t := range targets {
		scheme, ok := x.Inbox.Scheme(t.Scheme)
		if !ok {
			continue // of a manifest before
		}
		var title *string
		if t.Title != "" {
			title = &t.Title
		}
		folders := []string{""}
		if scheme.Folders {
			folders = append(folders, t.Folders...)
		}
		for _, folder := range folders {
			rows = append(rows, TargetRow{Target: manifest.TargetAddress{Scheme: t.Scheme, Name: t.Name, Folder: folder}.String(), Via: &x.Name, Title: title})
		}
	}
	return rows
}

// Senders are those that an item of a delivery list can be ticked for: the folders, the
// extensions that send messages, and the targets that extensions registered.
func Senders(tx *store.Tx, known installed.Extensions, folders []string) (out []decl.ListChoice, err error) {
	for _, f := range folders {
		out = append(out, decl.ListChoice{Value: f, Label: f})
	}
	for _, v := range known.Versions() {
		if s, ok := known.Sending(v.Name); ok && (len(s.Folders) > 0 || s.Inbox != nil) {
			out = append(out, decl.ListChoice{Value: extform.Address(v.Name), Label: extform.Address(v.Name)})
		}
	}
	list := Inboxes(known)
	if len(list) == 0 {
		return out, nil
	}
	all, err := known.Targets(tx)
	for _, x := range list {
		for _, r := range rowsOf(x, all[x.Name]) {
			c := decl.ListChoice{Value: r.Target, Label: r.Target}
			if r.Title != nil {
				c.Label += "  " + *r.Title
			}
			if !slices.ContainsFunc(out, func(o decl.ListChoice) bool { return o.Value == c.Value }) {
				out = append(out, c)
			}
		}
	}
	return out, err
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

// Find is the inbox extension among those installed that registered the target at, as to
// names it, and the address as a message keeps it; else the reason and the sentence of the
// refusal.
func Find(tx *store.Tx, known installed.Extensions, at manifest.TargetAddress, to string) (x extform.InboxExtension, address, reason, why string) {
	unknown := func(format string, a ...any) (extform.InboxExtension, string, string, string) {
		return x, "", "target_unknown", fmt.Sprintf(format, a...)
	}
	var list []extform.InboxExtension
	kind := at.Scheme
	for _, e := range Inboxes(known) {
		if s, ok := e.Inbox.Scheme(at.Scheme); ok {
			list, kind = append(list, e), s.Names[0]
		}
	}
	if len(list) == 0 {
		return unknown("This host has no folder or session %s; nothing was sent.", to)
	}
	name, bad := manifest.TargetName(at.Name)
	all, err := known.Targets(tx)
	if err != nil {
		return unknown("The targets cannot be read; nothing was sent.")
	}
	var found []string
	folders := false
	for _, e := range list {
		if bad == nil && (at.Extension == "" || at.Extension == e.Name) && slices.ContainsFunc(all[e.Name], func(t extform.Target) bool {
			return t.Scheme == at.Scheme && t.Name == name
		}) {
			s, _ := e.Inbox.Scheme(at.Scheme)
			found, x, folders = append(found, e.Name), e, s.Folders
		}
	}
	switch {
	case len(found) == 0:
		return unknown("No %s %s is registered; call inbox_targets to see whom this session can write to. Nothing was sent.", kind, strings.TrimSpace(to))
	case len(found) > 1:
		return x, "", "target_ambiguous", fmt.Sprintf("%s %s is registered by %s; nothing was sent. Write %s:%s@%s, or another of them, to pick one.",
			manifest.Capital(kind), name, manifest.AndList(found), at.Scheme, name, found[0])
	case at.Folder != "" && !folders:
		return unknown("A %s has no folders: write %s:%s. Nothing was sent.", kind, at.Scheme, name)
	}
	at.Name = name
	return x, at.String(), "", ""
}

// Carriers are the installed inbox extensions that bring in the messages of a target: those
// that registered it, else those that have its scheme.
func Carriers(tx *store.Tx, known installed.Extensions, target string) (registered []string, err error) {
	at, ok := manifest.TargetOf(target)
	if !ok {
		return nil, nil
	}
	all, err := known.Targets(tx)
	var declared []string
	for _, e := range Inboxes(known) {
		if _, has := e.Inbox.Scheme(at.Scheme); !has {
			continue
		}
		declared = append(declared, e.Name)
		if slices.ContainsFunc(all[e.Name], func(t extform.Target) bool { return t.Scheme == at.Scheme && t.Name == at.Name }) {
			registered = append(registered, e.Name)
		}
	}
	if len(registered) == 0 {
		return declared, err
	}
	return registered, err
}

// Elsewhere is the refusal of an x/y whose x is no host this host knows, with the address
// it may be meant for: of the first scheme whose targets have folders. "" where there is
// none.
func Elsewhere(list []extform.InboxExtension, to string) string {
	host, folder, _ := strings.Cut(to, "/")
	if folder == "" || strings.Contains(folder, "/") {
		return ""
	}
	for _, x := range list {
		for _, s := range x.Inbox.Schemes {
			if s.Folders {
				return fmt.Sprintf("This host knows no host %s; to write to a %s through an inbox extension, write %s:%s. Nothing was sent.",
					host, s.Names[0], s.Scheme, to)
			}
		}
	}
	return ""
}

// TargetOf is what the target of the address is, by the extension's declaration in, such as
// person; TargetsOf is the same of several.
func TargetOf(in *manifest.Inbox, address string) string { return namesOf(in, address)[0] }

func TargetsOf(in *manifest.Inbox, address string) string { return namesOf(in, address)[1] }

func namesOf(in *manifest.Inbox, address string) []string {
	if at, ok := manifest.TargetOf(address); ok {
		if s, ok := in.Scheme(at.Scheme); ok && len(s.Names) == 2 {
			return s.Names
		}
	}
	return []string{"target", "targets"}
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
