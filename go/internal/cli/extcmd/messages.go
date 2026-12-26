package extcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/cli/extask"
	"nestbox/internal/clock"
	"nestbox/internal/extension"
	"nestbox/internal/textfmt"
)

// The operations of a change of several settings, which writes the folders'
// subscriptions as a recorded change.
const (
	opSettingsSave = "settings_save"
	opConfirm      = "change_confirm"
)

// Fixed values: how long nestbox api send waits for a warden that is away,
// and how often it tries meanwhile.
const (
	apiSendWait  = 60 * time.Second
	apiSendRetry = 2 * time.Second
)

// ask sends one operation and reads its answer into out.
func ask(r *console.Run, op string, args, out any) *api.Error {
	if r.Env.Client == nil {
		return failure("The warden cannot be reached.")
	}
	resp, err := r.Call(op, args)
	var e *api.Error
	switch {
	case errors.As(err, &e):
		return e
	case err != nil:
		return failure("The warden did not answer: %v.", err)
	case !resp.OK && resp.Error != nil:
		return resp.Error
	case !resp.OK:
		return failure("The warden refused and gave no reason.")
	}
	if out != nil && resp.DecodeData(out) != nil {
		return failure("The warden's answer could not be read.")
	}
	return nil
}

// delivery asks where the messages of the extension name come into
// conversations, and what would change for them to come into folders as when
// and every say; keep leaves the items there are as they are.
func delivery(r *console.Run, name string, folders []string, when, every string, keep bool) (extension.DeliveryReply, *api.Error) {
	var d extension.DeliveryReply
	e := ask(r, extension.OpDelivery, extension.DeliveryArgs{Extension: name, Folders: folders, When: when, Every: every, Keep: keep}, &d)
	return d, e
}

// messagesReady is delivery before anything is written for an extension with
// messages: nestbox must be running, since it writes the folders'
// subscriptions.
func messagesReady(r *console.Run, name, what string) (extension.DeliveryReply, *api.Error) {
	d, e := delivery(r, name, nil, "", "", false)
	if e != nil {
		return d, &api.Error{Code: e.Code, Exit: e.Exit, Message: fmt.Sprintf("nestbox sets up the messages of %s while "+
			"it runs, and it does not answer (%s); nothing was %s", name, strings.TrimSuffix(e.Message, "."), what)}
	}
	return d, nil
}

// deliver has the messages of the extension name come into the
// conversations of folders, as when and every say, and of no other folder, by
// one change of the folders' subscriptions, which the menu's answer confirmed;
// keep leaves the items there are as they are.
func deliver(r *console.Run, name string, folders []string, when, every string, keep bool) *api.Error {
	d, e := delivery(r, name, folders, when, every, keep)
	if e != nil || len(d.Edits) == 0 {
		return e
	}
	var made struct {
		ID           string `json:"id"`
		NeedsConfirm bool   `json:"needs_confirmation"`
	}
	if e := ask(r, opSettingsSave, struct {
		Keys []extension.DeliveryEdit `json:"keys"`
	}{d.Edits}, &made); e != nil {
		return e
	}
	if made.ID == "" || !made.NeedsConfirm {
		return nil
	}
	return ask(r, opConfirm, struct {
		ID string `json:"id"`
	}{made.ID}, nil)
}

// sendingOf is what the menu's answers make of an extension's messages: the
// credential it has is kept, one without gets a new one.
// What the manifest m takes is kept with them.
func sendingOf(r *console.Run, name string, m *extension.Manifest, a extask.Answers, old *extension.Sending) (extension.Sending, error) {
	s := *a.Sending
	s.Subscribe = m.Messages.Subscribe
	if old != nil && old.Credential != "" && old.Holds(extension.Credential(r.Env.Layout, name)) {
		s.Credential = old.Credential
		return s, nil
	}
	var err error
	s.Credential, err = extension.IssueCredential(r.Env.Layout, name)
	return s, err
}

// tellWarden tells the warden that the extension changed, so that what waits
// for it is tried at once, or taken back. A warden that does not answer looks
// at its next start.
func tellWarden(r *console.Run, name string) *api.Error {
	return ask(r, extension.OpChanged, extension.ChangedArgs{Extension: name}, nil)
}

// told tells the warden that the extension changed and, for one with a
// background service, says so when the warden did not hear it.
func told(r *console.Run, name string, service bool) {
	if e := tellWarden(r, name); e != nil && service {
		r.Note("The background service of %s follows this change once nestbox runs (%s).", name, strings.TrimSuffix(e.Message, "."))
	}
}

// deliverAs has the messages of the extension name come in as the answers
// say: into no conversation when Manual. Unless the way was chosen again in
// the menu, the items the folders have are kept as they are, and a folder
// newly chosen gets the way shown; one written by hand that the menu does not
// offer gives it the item of the next turn.
func deliverAs(r *console.Run, name string, a extask.Answers) *api.Error {
	if a.Sending == nil || a.Delivery == extask.Manual {
		return deliver(r, name, nil, "", "", false)
	}
	when, every := a.Delivery, a.Every
	if !extask.Offered(when) {
		when, every = "", ""
	}
	return deliver(r, name, a.Sending.Folders, when, every, !a.Rechosen)
}

// setUpMessages writes what was chosen for the messages of an extension just
// placed, and the folders' subscriptions; "" when all of it was done, else
// what was not.
func setUpMessages(r *console.Run, name string, m *extension.Manifest, a extask.Answers, old *extension.Sending) string {
	if a.Sending == nil {
		return ""
	}
	s, err := sendingOf(r, name, m, a, old)
	if err == nil {
		err = extension.SaveSending(r.Env.Layout, r.Env.Clock, name, s)
	}
	if err != nil {
		return fmt.Sprintf("its messages were not set up (%v); run 'nestbox extensions set %s'", err, name)
	}
	if m.Messages.Send == "" { // nobody was asked where its messages come in
		return ""
	}
	if e := deliverAs(r, name, a); e != nil {
		return fmt.Sprintf("the folders' subscriptions were not changed (%s); run 'nestbox extensions set %s'",
			strings.TrimSuffix(e.Error(), "."), name)
	}
	return ""
}

// apiInput is the JSON object nestbox api send reads without --text.
type apiInput struct {
	Text     string   `json:"text"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	ReplyTo  string   `json:"reply_to"`
	ID       string   `json:"id"`
	Labels   []string `json:"labels"`
	Label    string   `json:"label"`
	Expires  string   `json:"expires"`
	Handling string   `json:"handling"`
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
	a := extension.APISendArgs{From: last("from"), To: last("to"), Text: last("text"), ReplyTo: last("reply-to"),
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
			{&a.ID, in.ID}, {&a.Expires, in.Expires}, {&a.Handling, in.Handling}} {
			if *f.to == "" {
				*f.to = f.v
			}
		}
		if a.Labels = append(a.Labels, in.Labels...); in.Label != "" {
			a.Labels = append(a.Labels, in.Label)
		}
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
	if a.Credential = extension.Credential(r.Env.Layout, a.From); a.Credential == "" {
		return r.PrintError(&api.Error{Code: "message_source", Exit: api.ExitNotAllowed, Message: fmt.Sprintf(
			"No installed extension %q sends messages; nothing was sent.", a.From)})
	}
	ctx, cancel := clock.WithTimeout(context.Background(), r.Env.Clock, apiSendWait)
	defer cancel()
	var out extension.APISendReply
	for {
		e := ask(r, extension.OpAPISend, a, &out)
		if e == nil {
			break
		}
		if e.Exit != api.ExitWardenDown {
			return sendFailed(r, e)
		}
		if clock.Sleep(ctx, r.Env.Clock, apiSendRetry) != nil {
			return sendFailed(r, &api.Error{Code: e.Code, Exit: extension.ExitLater, Message: strings.TrimSuffix(e.Message, ".") +
				"; nothing was sent, and nothing is kept to send later.", Where: "Send it again later."})
		}
	}
	if r.JSON {
		b, _ := json.Marshal(out)
		return r.PrintJSON(b)
	}
	if out.Duplicate { // the first one may have been read since
		return r.Result("Message %s was taken before under this id; it is not sent twice.", out.ID)
	}
	return r.Result("Message %s was taken; %s.", out.ID, nextWords(out.Next, r.Zone))
}

// nextWords says what happens next with a message that was taken.
func nextWords(n *extension.Next, zone *time.Location) string {
	switch {
	case n == nil:
	case n.What == extension.NextTurn:
		return "it comes into a conversation at your next turn there"
	case n.What == extension.NextSession:
		return "it comes into the next new conversation"
	case n.What == extension.NextAfter:
		return "it is held back until " + textfmt.Time(*n.At, zone) + " and comes in after that"
	case n.What == extension.NextExpires:
		return "it is held back and expires before it comes in, at " + textfmt.Time(*n.At, zone)
	}
	return "it waits in the inbox until it is asked for, or until a conversation that subscribes to it is open again"
}

// sendFailed prints why a message was not taken and gives the exit code: the
// error's own, which for one that may be sent again later is the extensions'
// code for it.
func sendFailed(r *console.Run, e *api.Error) int {
	code := r.PrintError(e)
	if e.Exit == extension.ExitLater {
		return extension.ExitLater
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
