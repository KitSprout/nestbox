package extcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/apicmd"
	"nestbox/internal/cli/console"
	"nestbox/internal/cli/extask"
	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/textfmt"
)

// The operations of a change of several settings, which writes the folders'
// delivery lists as a recorded change.
const (
	opSettings = "settings"
	opConfirm  = "changes_confirm"
)

const (
	// apiSendWait is how long nestbox api send waits for a warden that is away.
	apiSendWait = apicmd.Wait
	// apiSendRetry is how often it tries meanwhile.
	apiSendRetry = 2 * time.Second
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
// answer confirmed. It gives what these were, and which folders must restart before the user
// is shown the messages that come in by it.
func deliver(r *console.Run, a extform.DeliveryArgs) (d extform.DeliveryReply, unshown string, e *api.Error) {
	if e := ask(r, extform.OpDelivery, a, &d); e != nil || len(d.Edits) == 0 {
		return d, "", e
	}
	var made struct {
		ID           string `json:"id"`
		NeedsConfirm bool   `json:"needs_confirmation"`
		Unshown      string `json:"unshown"`
	}
	if e := ask(r, opSettings, struct {
		Changes []extform.DeliveryEdit `json:"changes"`
	}{d.Edits}, &made); e != nil {
		return d, "", e
	}
	if made.ID != "" && made.NeedsConfirm {
		e = ask(r, opConfirm, struct {
			ID string `json:"id"`
		}{made.ID}, &made)
	}
	return d, made.Unshown, e
}

// theHost names the host's list, which the messages for no folder go by, whichever folders the
// extension sends to.
const theHost = "the host"

// ofWhom names whose lists the edits change.
func ofWhom(edits []extform.DeliveryEdit) (names []string) {
	for _, x := range edits {
		switch {
		case x.Folder != "":
			names = append(names, x.Folder)
		case strings.HasPrefix(x.Key, "entry."):
			names = append(names, "the entry")
		default:
			names = append(names, theHost)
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
// were changed, with the folders that must restart for it; "" for none.
func (l lists) write(r *console.Run) (string, *api.Error) {
	d, unshown, e := deliver(r, l.args)
	if e != nil {
		return "", failure("%s: %s; %s", l.were(l.due, "not changed"), strings.TrimSuffix(e.Error(), "."), byHand)
	}
	changed := ofWhom(d.Edits)
	if len(changed) == 0 {
		return "", nil
	}
	said := l.changed(changed, d.Follow)
	for _, f := range d.Own {
		if f == entryFolder {
			f = "the entry"
		}
		said += " " + strings.ToUpper(f[:1]) + f[1:] + " has a list of its own now and follows the host default no longer."
	}
	return strings.TrimSpace(said + " " + unshown), nil
}

// changed says whose lists were changed, and of the host's which messages go by it: those for
// the folders follow, which have no list of their own, and those for none.
func (l lists) changed(names, follow []string) string {
	said := l.were(names, "changed")
	if slices.Contains(names, theHost) && len(l.args.Folders) > 0 {
		by, of := "it", []string{}
		if len(names) > 1 {
			by = theHost + "'s"
		}
		for _, f := range follow {
			if f == entryFolder {
				f = "the entry"
			}
			of = append(of, f)
		}
		said += "; messages of " + l.args.Extension + " for " + textfmt.And(append(of, "no folder")) + " go by " + by
	}
	return said + "."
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

// apiInput is the JSON object nestbox api send reads without --text.
type apiInput struct {
	Title    string   `json:"title"`
	Text     string   `json:"text"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	ReplyTo  string   `json:"reply_to"`
	ID       string   `json:"id"`
	Labels   []string `json:"labels"`
	Label    string   `json:"label"`
	Expires  string   `json:"expires"`
	Handling string   `json:"handling"`
	// Person is who wrote it, for an inbox extension's message from a
	// person elsewhere.
	Person *extform.PersonInput `json:"person"`
}

// APISend sends a message as an extension, with the credential nestbox gave
// it. A warden that is away is waited for; the exit code is 0 when the
// message was taken, 3 when it was refused and 7 when it may be sent again.
func APISend(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unexpected argument %q", p.Args[0])
	}
	last := func(name string) string {
		if v := p.Flags[name]; len(v) > 0 {
			return v[len(v)-1]
		}
		return ""
	}
	a := extform.APISendArgs{From: last("from"), To: last("to"), Title: last("title"), Text: last("text"), ReplyTo: last("reply-to"),
		ID: last("id"), Labels: p.Flags["label"], Expires: last("expires"), Handling: last("handling")}
	_, typed := p.Flags["text"]
	switch {
	case typed && a.Text != "-":
	case typed:
		b, err := io.ReadAll(r.Env.Stdin)
		if err != nil {
			return failed(r, "Standard input cannot be read", err)
		}
		a.Text = strings.TrimRight(string(b), "\n")
	default:
		var in apiInput
		b, err := io.ReadAll(r.Env.Stdin)
		if err == nil {
			err = json.Unmarshal(b, &in)
		}
		if err != nil {
			return r.Usage(&c, "without --text, standard input holds one JSON object: %v", err)
		}
		a.Text = in.Text
		for _, f := range []struct {
			to *string
			v  string
		}{{&a.From, in.From}, {&a.To, in.To}, {&a.ReplyTo, in.ReplyTo},
			{&a.ID, in.ID}, {&a.Title, in.Title}, {&a.Expires, in.Expires}, {&a.Handling, in.Handling}} {
			if *f.to == "" {
				*f.to = f.v
			}
		}
		if a.Labels = append(a.Labels, in.Labels...); in.Label != "" {
			a.Labels = append(a.Labels, in.Label)
		}
		a.Person = in.Person
	}
	if v := last("person"); v != "" {
		a.Person = &extform.PersonInput{}
		if err := json.Unmarshal([]byte(v), a.Person); err != nil {
			return r.Usage(&c, "--person is one JSON object, such as {\"name\": \"amy\"}: %v", err)
		}
	}
	if a.Person != nil && strings.TrimSpace(a.Person.Name) == "" {
		return r.Usage(&c, "--person needs a name")
	}
	if a.From == "" {
		a.From = environ(r, "NESTBOX_EXT_NAME") // a program nestbox runs for the extension
	}
	if a.From == "" {
		return r.Usage(&c, "missing --from <extension>")
	}
	if strings.TrimSpace(a.Text) == "" {
		return r.Usage(&c, "the message has no text")
	}
	if a.Credential = extform.Credential(r.Env.Layout, a.From); a.Credential == "" {
		return r.PrintError(&api.Error{Code: "message_source", Exit: api.ExitNotAllowed, Message: fmt.Sprintf(
			"No installed extension %q sends messages; nothing was sent.", a.From)})
	}
	var out extform.APISendReply
	if e := askWaiting(r, extform.OpAPISend, a, &out, "nothing was sent, and nothing is kept to send later"); e != nil {
		return sendFailed(r, e)
	}
	if r.JSON {
		b, _ := json.Marshal(out)
		return r.PrintJSON(b)
	}
	if out.Duplicate { // the first one may have been read since
		return r.Result("Message %s was taken before under this id; it is not sent twice.", out.ID)
	}
	return r.Result("Message %s was taken; %s.", out.ID, out.Next.Says(r.Zone))
}

// askWaiting asks the warden as an extension's program does: a warden that
// is away is waited for a while, then the answer is to try again later.
func askWaiting(r *console.Run, op string, args, out any, nothing string) *api.Error {
	ctx, cancel := clock.WithTimeout(context.Background(), r.Env.Clock, apiSendWait)
	defer cancel()
	for {
		e := ask(r, op, args, out)
		if e == nil || e.Exit != api.ExitWardenDown {
			return e
		}
		if clock.Sleep(ctx, r.Env.Clock, apiSendRetry) != nil {
			return &api.Error{Code: e.Code, Exit: extrun.ExitLater, Message: strings.TrimSuffix(e.Message, ".") +
				"; " + nothing + ".", Where: "Send it again later."}
		}
	}
}

// apiFrom is the extension an api command runs for: --from, or the one
// nestbox runs the program for; "" with a usage error printed.
func apiFrom(r *console.Run, c console.Command, p console.Parsed) (name, credential string, code int) {
	if v := p.Flags["from"]; len(v) > 0 {
		name = v[len(v)-1]
	}
	if name == "" {
		name = environ(r, "NESTBOX_EXT_NAME")
	}
	if name == "" {
		return "", "", r.Usage(&c, "missing --from <extension>")
	}
	if credential = extform.Credential(r.Env.Layout, name); credential == "" {
		return "", "", r.PrintError(&api.Error{Code: "not_allowed", Exit: api.ExitNotAllowed, Message: fmt.Sprintf(
			"No installed extension %q has a credential; nothing was changed.", name)})
	}
	return name, credential, 0
}

// APIPeople takes an inbox extension's whole list of people from standard
// input.
func APIPeople(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unexpected argument %q", p.Args[0])
	}
	name, cred, code := apiFrom(r, c, p)
	if name == "" {
		return code
	}
	var a extform.PeopleArgs
	b, err := io.ReadAll(r.Env.Stdin)
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		err = dec.Decode(&a)
	}
	if err == nil && a.People == nil {
		err = errors.New("people is missing; an empty list [] unregisters everyone")
	}
	if err != nil {
		return r.Usage(&c, "standard input holds one JSON object {\"people\": [{\"name\": ...}]}: %v; nothing was changed", err)
	}
	a.From, a.Credential = name, cred
	var out extform.PeopleReply
	if e := askWaiting(r, extform.OpAPIPeople, a, &out, "nothing was changed"); e != nil {
		return sendFailed(r, e)
	}
	line := fmt.Sprintf("%s has %d people registered.", name, out.People)
	if r.JSON {
		b, _ := json.Marshal(out)
		return r.EmitResult(line, b)
	}
	return r.Result("%s", line)
}

// APIProgress keeps how far a message an inbox extension carries has come.
func APIProgress(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unexpected argument %q", p.Args[0])
	}
	last := func(name string) string {
		if v := p.Flags[name]; len(v) > 0 {
			return v[len(v)-1]
		}
		return ""
	}
	a := extform.ProgressArgs{ID: last("id"), State: last("state"), Note: last("note")}
	switch {
	case a.ID == "":
		return r.Usage(&c, "missing --id <id>")
	case !slices.Contains(extform.ProgressStates, a.State):
		return r.Usage(&c, "--state is one of %s", strings.Join(extform.ProgressStates, ", "))
	}
	name, cred, code := apiFrom(r, c, p)
	if name == "" {
		return code
	}
	a.From, a.Credential = name, cred
	var out extform.ProgressReply
	if e := askWaiting(r, extform.OpAPIProgress, a, &out, "nothing was changed"); e != nil {
		return sendFailed(r, e)
	}
	line := fmt.Sprintf("Message %s: %s.", out.ID, out.State)
	if r.JSON {
		b, _ := json.Marshal(out)
		return r.EmitResult(line, b)
	}
	return r.Result("%s", line)
}

// sendFailed prints why a message was not taken and gives the exit code: the
// error's own, which for one that may be sent again later is the extensions'
// code for it.
func sendFailed(r *console.Run, e *api.Error) int {
	code := r.PrintError(e)
	if e.Exit == extrun.ExitLater {
		return extrun.ExitLater
	}
	return code
}

// environ reads one variable of the command's environment.
func environ(r *console.Run, name string) string {
	env := os.Environ()
	if r.Env.Environ != nil {
		env = r.Env.Environ()
	}
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}
