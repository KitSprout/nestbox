package extcmd

import (
	"errors"
	"fmt"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/cli/extask"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
)

// The operations of a change of several settings, which writes the folders'
// delivery lists as a recorded change.
const (
	opSettings = "settings"
	opConfirm  = "changes_confirm"
)

// ask sends one operation and reads its answer into out.
func ask(r *console.Run, op string, args, out any) *api.Error {
	if r.Env.Client == nil {
		return failure("nestbox's background process cannot be reached.")
	}
	resp, err := r.Call(op, args)
	var e *api.Error
	switch {
	case errors.As(err, &e):
		return e
	case err != nil:
		return failure("nestbox did not answer: %v.", err)
	case !resp.OK && resp.Error != nil:
		return resp.Error
	case !resp.OK:
		return failure("nestbox refused and gave no reason.")
	}
	if out != nil && resp.DecodeData(out) != nil {
		return failure("nestbox's answer could not be read.")
	}
	return nil
}

// messagesReady has asks ask how the messages of the extension name come into the sessions of
// the folders that it sends to, had, before anything is written for an extension with
// messages: nestbox must be running, since it writes the delivery lists.
func messagesReady(r *console.Run, asks *extask.Asker, name string, had []string, what string) *api.Error {
	asks.Deliver = func(folders []string, shown *extform.DeliveryShown, do *decl.ListDo) (d extform.DeliveryReply, _ error) {
		if e := ask(r, extform.OpDelivery, extform.DeliveryArgs{Extension: name, Folders: folders, Had: notNil(had), Shown: shown, Do: do}, &d); e != nil {
			return d, e
		}
		return d, nil
	}
	e := ask(r, extform.OpDelivery, extform.DeliveryArgs{Extension: name, Folders: had, Had: notNil(had)}, &asks.Now)
	if e != nil {
		return &api.Error{Code: e.Code, Exit: e.Exit, Message: fmt.Sprintf("nestbox sets up the messages of %s while "+
			"it runs, and it does not answer (%s); nothing was %s", name, strings.TrimSuffix(e.Message, "."), what)}
	}
	return nil
}

// entryFolder is the entry's name among the folders.
const entryFolder = "entry"

func notNil(names []string) []string { return append([]string{}, names...) }

// deliver changes the delivery lists as a says, by one change, which the menu's
// answer confirmed. It gives whose lists were changed, and who has one of its own by that.
func deliver(r *console.Run, a extform.DeliveryArgs) (changed, own []string, e *api.Error) {
	var d extform.DeliveryReply
	if e := ask(r, extform.OpDelivery, a, &d); e != nil || len(d.Edits) == 0 {
		return nil, nil, e
	}
	var made struct {
		ID           string `json:"id"`
		NeedsConfirm bool   `json:"needs_confirmation"`
	}
	if e := ask(r, opSettings, struct {
		Changes []extform.DeliveryEdit `json:"changes"`
	}{d.Edits}, &made); e != nil {
		return nil, nil, e
	}
	if made.ID != "" && made.NeedsConfirm {
		e = ask(r, opConfirm, struct {
			ID string `json:"id"`
		}{made.ID}, nil)
	}
	return ofWhom(d.Edits), d.Own, e
}

// ofWhom names whose lists the edits change.
func ofWhom(edits []extform.DeliveryEdit) (names []string) {
	for _, x := range edits {
		switch {
		case x.Folder != "":
			names = append(names, x.Folder)
		case strings.HasPrefix(x.Key, "entry."):
			names = append(names, "the entry")
		default:
			names = append(names, "the host")
		}
	}
	return names
}

// lists is what an answer in the menu does to the folders' delivery lists. It is known
// before anything is written: once the extension's record has the new folders, a next
// Save finds nothing in them that anybody chose.
type lists struct {
	args extform.DeliveryArgs
	due  []string // whose lists are to change
}

// listsFor asks what a does for the extension name. had are the folders that it sent to so
// far. What was not picked in the menu leaves their lists as they are, and a folder newly
// chosen gets what is shown, manual where that differs. what is what is not done where
// nestbox does not answer.
func listsFor(r *console.Run, name string, had []string, a extask.Answers, what string) (lists, *api.Error) {
	args := extform.DeliveryArgs{Extension: name, Folders: a.Sending.Folders, Had: notNil(had), Shown: &a.Delivery.Shown}
	var d extform.DeliveryReply
	if e := ask(r, extform.OpDelivery, args, &d); e != nil {
		return lists{}, &api.Error{Code: e.Code, Exit: e.Exit, Message: strings.TrimSuffix(e.Message, ".") + "; nothing was " + what + "."}
	}
	return lists{args, ofWhom(d.Edits)}, nil
}

// write changes the lists, as they are by then, and gives the sentence that names whose
// were changed, "" for none.
func (l lists) write(r *console.Run) (string, *api.Error) {
	changed, own, e := deliver(r, l.args)
	if e != nil {
		return "", failure("%s: %s; %s", l.were(l.due, "not changed"), strings.TrimSuffix(e.Error(), "."), byHand)
	}
	if len(changed) == 0 {
		return "", nil
	}
	said := l.were(changed, "changed") + "."
	for _, f := range own {
		if f == entryFolder {
			f = "the entry"
		}
		said += " " + strings.ToUpper(f[:1]) + f[1:] + " has a list of its own now and follows the host default no longer."
	}
	return said, nil
}

// waiting says of a change that is not applied yet that the lists do not follow it.
func (l lists) waiting() string {
	if len(l.due) == 0 {
		return ""
	}
	return l.were(l.due, "not changed") + "; " + byHand + "."
}

// byHand is how a list is changed that did not follow the extension's record.
const byHand = "change them with 'nestbox settings set --folder <name>'"

func (lists) were(names []string, how string) string {
	switch n := len(names); n {
	case 0:
		return "The delivery lists were " + how
	case 1:
		return "The delivery list of " + names[0] + " was " + how
	default:
		return "The delivery lists of " + strings.Join(names[:n-1], ", ") + " and " + names[n-1] + " were " + how
	}
}

// also is a sentence more in what is said.
func (s *standing) also(more string) { s.said = strings.TrimSpace(s.said + " " + more) }
