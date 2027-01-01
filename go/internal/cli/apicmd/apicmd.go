// Package apicmd is nestbox api: one request of an extension's program, given as options
// or as one JSON object, and its answer.
package apicmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
	"nestbox/internal/extform"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/textfmt"
)

const (
	// Wait is how long a request waits for a warden that is away.
	//
	//nestbox:fixed api_send_wait
	Wait = 60 * time.Second
	// again is how often it is made meanwhile.
	again = 2 * time.Second
)

// words start the name of every command here.
const words = "api "

// textOption is the text of a message; - reads it from standard input.
const textOption = "text"

// extensionOption names the extension; it is no field of a request.
const extensionOption = "extension"

// Is says whether the command c makes a request of the contract.
func Is(c console.Command) bool {
	_, ok := says[typeOf(c)]
	return ok && strings.HasPrefix(c.Name, words)
}

func typeOf(c console.Command) string { return envelope.CommandType(strings.TrimPrefix(c.Name, words)) }

// says writes the answer to a request of each type in words.
var says = map[string]func(r *console.Run, e envelope.Envelope, of any){
	envelope.TypeConfig.Name: func(r *console.Run, _ envelope.Envelope, of any) { sayConfig(r, of.(*envelope.Config)) },
	envelope.TypeProgress.Name: func(r *console.Run, e envelope.Envelope, _ any) {
		b := e.Body.(*envelope.Progress)
		r.Say("Noted: %s is %s.", b.MessageID, b.State)
	},
	envelope.TypeTargets.Name: func(r *console.Run, e envelope.Envelope, of any) {
		asked, out := e.Body.(*envelope.Targets), of.(*envelope.Registered).LeftOut
		r.Say("Registered for %s: %d of %d.", asked.Scheme, len(asked.Targets)-len(out), len(asked.Targets))
		for _, t := range out {
			r.Note("%q was left out: %s.", t.Name, t.Reason)
		}
	},
	envelope.TypePoll.Name: func(r *console.Run, _ envelope.Envelope, of any) { sayItems(r, of.(*envelope.Polled).Items) },
	envelope.TypeSend.Name: func(r *console.Run, _ envelope.Envelope, of any) {
		a := of.(*envelope.Sent)
		if a.Duplicate { // the first one may have been read since
			r.Say("Message %s was taken before under this id; it is not sent twice.", a.MessageID)
			return
		}
		r.Say("Message %s was taken; %s.", a.MessageID, nextOf(a.Next).Says(r.Zone))
	},
	envelope.TypeStatusOf.Name:  func(r *console.Run, _ envelope.Envelope, of any) { sayStatus(r, of.(*envelope.Status)) },
	envelope.TypeInboxList.Name: func(r *console.Run, _ envelope.Envelope, of any) { sayList(r, of.(*envelope.InboxListed)) },
	envelope.TypeInboxRead.Name: func(r *console.Run, _ envelope.Envelope, of any) {
		sayMessage(r, &of.(*envelope.InboxMessage).Message)
	},
	envelope.TypeInboxClaim.Name: func(r *console.Run, _ envelope.Envelope, of any) {
		sayMessage(r, &of.(*envelope.InboxMessage).Message)
	},
	envelope.TypeInboxMark.Name: func(r *console.Run, _ envelope.Envelope, of any) {
		a := of.(*envelope.InboxMarked)
		r.Say("%s is %s.", a.MessageID, a.State)
	},
	envelope.TypeInboxReassign.Name: func(r *console.Run, e envelope.Envelope, of any) {
		a := of.(*envelope.InboxSent)
		r.Say("Message %s was handed over to %s: %s.", a.MessageID, e.Body.(*envelope.InboxReassign).To, nextOf(a.Next).Says(r.Zone))
	},
	envelope.TypeInboxReply.Name: func(r *console.Run, e envelope.Envelope, of any) {
		a := of.(*envelope.InboxSent)
		r.Say("Answer %s to %s was taken; %s.", a.MessageID, e.Body.(*envelope.InboxReply).MessageID, nextOf(a.Next).Says(r.Zone))
	},
	envelope.TypeAck.Name: func(r *console.Run, e envelope.Envelope, _ any) {
		r.Say("Noted: %s is %s.", e.ID, e.Body.(*envelope.Ack).Outcome)
	},
}

// readsNothing are the requests all of whose fields can be left out: without options
// they do not wait for standard input.
var readsNothing = map[string]bool{envelope.TypeConfig.Name: true, envelope.TypePoll.Name: true, envelope.TypeInboxList.Name: true}

// Run makes the request that the command line gives, waits for a warden that is away and
// prints the answer. All its tries are one request with one id.
func Run(r *console.Run, c console.Command, p console.Parsed) int {
	began := clock.Calendar(r.Env.Clock.Now())
	e := envelope.Envelope{Type: typeOf(c), ID: newID()}
	if len(p.Args) > 0 {
		return Wrong(r, c, fmt.Errorf("unexpected argument %q", p.Args[0]))
	}
	given := maps.Clone(p.Flags)
	delete(given, extensionOption)
	e, line, refused := request(r, e, given)
	if b, is := e.Body.(*envelope.Send); is && refused == nil && b.SourceMsgID == "" {
		// All the tries are one message, also where the answer to the first was lost.
		b.SourceMsgID = e.ID
		var err error
		if line, err = envelope.Encode(e); err != nil {
			refused = envelope.Refuse(envelope.BadArguments, "%v", err)
		}
	}
	if refused != nil {
		return refuse(r, c.Synopsis, e, refused)
	}
	name := environ(r, "NESTBOX_EXT_NAME")
	if v := p.Flags[extensionOption]; len(v) > 0 {
		name = v[len(v)-1]
	}
	if name == "" {
		return refuse(r, c.Synopsis, e, envelope.Refuse(envelope.BadArguments, "--extension is missing: whose request it is"))
	}
	credential := extform.Credential(r.Env.Layout, name)
	if credential == "" {
		return refuse(r, c.Synopsis, e, envelope.Refuse(envelope.NotAllowed, "no credential of an extension %q can be read", name))
	}
	return answered(r, c, e, ask(r, extform.RequestArgs{Extension: name, Credential: credential, Request: line, Began: began}, e))
}

// Wrong refuses a command line of which not even the options could be read.
func Wrong(r *console.Run, c console.Command, err error) int {
	return refuse(r, c.Synopsis, envelope.Envelope{Type: typeOf(c), ID: newID()}, envelope.Refuse(envelope.BadArguments, "%v", err))
}

// Group says whether the first word of a command line is that of the requests.
func Group(word string) bool { return word+" " == words }

// Unknown refuses the request that word names, of which this version has no command.
func Unknown(r *console.Run, word string) int {
	why := envelope.Refuse(envelope.UnknownOperation, "this version of nestbox has no request %q", word)
	e := envelope.Envelope{Type: envelope.CommandType(word), ID: newID()}
	return refuse(r, "nestbox help api", e, why)
}

func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b) // it never fails
	return "cli-" + hex.EncodeToString(b)
}

// request reads the request from the options, or from standard input where there are none.
func request(r *console.Run, e envelope.Envelope, given map[string][]string) (envelope.Envelope, []byte, *envelope.Error) {
	if v := given[textOption]; len(v) > 0 && v[len(v)-1] == "-" {
		b, err := io.ReadAll(io.LimitReader(r.Env.Stdin, envelope.ChannelLineMax+2))
		if err != nil {
			return e, nil, envelope.Refuse(envelope.BadArguments, "standard input cannot be read: %v", err)
		}
		given[textOption] = []string{strings.TrimRight(string(b), "\n")}
	}
	if v := given["from"]; e.Type == envelope.TypeSend.Name && len(v) > 0 && !strings.Contains(v[len(v)-1], ":") {
		return e, nil, fromAnExtension("--from")
	}
	if refused := times(r, given); refused != nil {
		return e, nil, refused
	}
	if len(given) > 0 || readsNothing[e.Type] {
		return envelope.FromOptions(e.Type, e.ID, given)
	}
	b, err := io.ReadAll(io.LimitReader(r.Env.Stdin, envelope.ChannelLineMax+2))
	if err != nil {
		return e, nil, envelope.Refuse(envelope.BadArguments, "standard input cannot be read: %v", err)
	}
	if refused := ofBefore(e.Type, b); refused != nil {
		return e, nil, refused
	}
	return envelope.FromObject(e.Type, e.ID, b)
}

func fromAnExtension(what string) *envelope.Error {
	return envelope.Refuse(envelope.BadArguments, "%s is whose message an inbox extension brings in, an address such as person:amy; the extension that sends is named by --extension", what)
}

// ofBefore refuses the object of a send as extensions of interface 1 wrote it: what the
// contract does not know is passed over, and a message would then never expire.
func ofBefore(typ string, object []byte) *envelope.Error {
	var o struct{ From, Expires any }
	if typ != envelope.TypeSend.Name || json.Unmarshal(object, &o) != nil {
		return nil
	}
	if from, is := o.From.(string); is && from != "" && !strings.Contains(from, ":") {
		return fromAnExtension("from")
	}
	if o.Expires != nil {
		return envelope.Refuse(envelope.BadArguments, "expires is no field of a send: when a message ends is expires_at, a time such as 2026-12-31T09:30:00Z")
	}
	return nil
}

// times puts the times given as options, which are written as for every other command, into
// the form of the contract.
func times(r *console.Run, given map[string][]string) *envelope.Error {
	for name, read := range map[string]func(string, time.Time, *time.Location) (time.Time, error){
		"since": textfmt.ReadTime, "until": textfmt.ReadTime, "expires-at": textfmt.ReadTimeAhead} {
		if v := given[name]; len(v) > 0 {
			t, err := read(v[len(v)-1], r.Env.Clock.Now(), r.Zone)
			if err != nil {
				return envelope.Refuse(envelope.BadArguments, "%s: %v", name, err)
			}
			given[name] = []string{t.UTC().Format(time.RFC3339Nano)}
		}
	}
	return nil
}

// waits is how long the request asks nestbox to wait before it answers.
func waits(e envelope.Envelope) time.Duration {
	if p, ok := e.Body.(*envelope.Poll); ok && p.Wait != nil {
		return time.Duration(*p.Wait)
	}
	return 0
}

// WaitOf is that of the arguments of a request, as they go to nestbox.
func WaitOf(args json.RawMessage) time.Duration {
	var a extform.RequestArgs
	if json.Unmarshal(args, &a) != nil {
		return 0
	}
	e, _ := envelope.Decode(a.Request)
	return waits(e)
}

// ask makes the request e until there is an answer or the wait for a warden is over, which
// is as much longer as nestbox may take for the answer. One that is made again waits for
// what is left of its time.
func ask(r *console.Run, a extform.RequestArgs, e envelope.Envelope) *envelope.Answer {
	wait, start := waits(e), r.Env.Clock.Now()
	ctx, cancel := clock.WithTimeout(context.Background(), r.Env.Clock, wait+Wait)
	defer cancel()
	for {
		if p, ok := e.Body.(*envelope.Poll); ok && wait > 0 {
			q, left := *p, envelope.Duration(max(wait-r.Env.Clock.Now().Sub(start), 0).Truncate(time.Second))
			if q.Wait = &left; left == 0 {
				q.Wait = nil
			}
			if line, err := envelope.Encode(envelope.Envelope{Type: e.Type, ID: e.ID, Body: &q}); err == nil {
				a.Request = line
			}
		}
		answer, away := once(r, a)
		if !away || clock.Sleep(ctx, r.Env.Clock, again) != nil {
			return answer
		}
	}
}

// once makes the request once; away says that no warden took it, or one that is not ready.
func once(r *console.Run, a extform.RequestArgs) (answer *envelope.Answer, away bool) {
	failed := func(format string, with ...any) *envelope.Answer {
		return &envelope.Answer{Error: envelope.Refuse(envelope.Internal, format, with...)}
	}
	if r.Env.Client == nil {
		return failed("nestbox cannot be reached"), false
	}
	resp, err := r.Call(extform.OpRequest, a)
	var e *api.Error
	if err != nil && !errors.As(err, &e) {
		return failed("nestbox did not answer: %v", err), false
	}
	if e == nil && !resp.OK {
		if e = resp.Error; e == nil {
			return failed("nestbox refused and gave no reason"), false
		}
	}
	if e != nil {
		why := strings.TrimSuffix(e.Message, ".")
		if e.Exit == api.ExitWardenDown || e.Code == api.CodeStarting {
			return failed("%s; nothing was done, make the request again later", why), true
		}
		return failed("%s", why), false
	}
	var reply extform.RequestReply
	if err := resp.DecodeData(&reply); err != nil {
		return failed("the answer of nestbox cannot be read: %v", err), false
	}
	got, refused := envelope.DecodeOwn(reply.Answer)
	if of, ok := got.Body.(*envelope.Answer); ok && refused == nil {
		return of, false
	}
	return failed("the answer of nestbox cannot be read"), false
}

// answered prints the answer and gives its exit code.
func answered(r *console.Run, c console.Command, e envelope.Envelope, a *envelope.Answer) int {
	if a.Error != nil {
		return refuse(r, c.Synopsis, e, a.Error)
	}
	of, err := a.To(e.Type)
	if err != nil {
		return refuse(r, c.Synopsis, e, envelope.Refuse(envelope.Internal, "the answer of nestbox cannot be read: %v", err))
	}
	if r.JSON {
		emit(r, e, a)
	} else {
		says[e.Type](r, e, of)
	}
	return envelope.ExitTaken
}

// refuse prints why the request was not done; form is that of the command.
func refuse(r *console.Run, form string, e envelope.Envelope, why *envelope.Error) int {
	code := why.Exit()
	if r.JSON {
		emit(r, e, &envelope.Answer{Error: why})
		return code
	}
	if code == envelope.ExitUsage {
		return r.UsageError(why.Message, form)
	}
	r.Errf("%s", why.Message)
	return code
}

// emit prints the envelope answer to the request e, on one line.
func emit(r *console.Run, e envelope.Envelope, a *envelope.Answer) {
	if err := envelope.Write(r.Env.Stdout, envelope.Envelope{Type: envelope.TypeAnswer.Name, ID: e.ID, Body: a}); err != nil {
		r.Errf("%v", err)
	}
}

// sayItems shows the items that were asked for, a line for each and its text below it.
func sayItems(r *console.Run, items []envelope.Envelope) {
	if len(items) == 0 {
		r.Say("Nothing waits.")
	}
	for _, e := range items {
		it := e.Body.(*envelope.Item)
		s := fmt.Sprintf("%s  %s", e.ID, it.Kind)
		if it.From != "" {
			s += " from " + it.From
		}
		if it.State != "" {
			s += fmt.Sprintf(": %s is %s", it.ReplyTo, it.State)
		}
		r.Say("%s", s)
		if it.Text != "" {
			r.Say("%s", it.Text)
		}
	}
}

// sayConfig shows what the user chose, each value under the name that --json gives it.
func sayConfig(r *console.Run, c *envelope.Config) {
	r.Say("%s %s", c.Name, c.Version)
	b, err := json.Marshal(c.Choices)
	var choices map[string]json.RawMessage
	if err == nil {
		err = json.Unmarshal(b, &choices)
	}
	if err != nil {
		r.Errf("%v", err)
		return
	}
	var rows [][2]string
	for _, part := range slices.Sorted(maps.Keys(choices)) {
		rows = append(rows, flat(part, choices[part])...)
	}
	for _, scheme := range slices.Sorted(maps.Keys(c.Targets)) {
		names := make([]string, 0, len(c.Targets[scheme]))
		for _, t := range c.Targets[scheme] {
			names = append(names, t.Name)
		}
		rows = append(rows, [2]string{"targets." + scheme, strings.Join(names, ", ")})
	}
	if len(c.Skipped) > 0 {
		rows = append(rows, [2]string{"skipped", strings.Join(c.Skipped, ", ")})
	}
	r.Prose().Entries(2, rows)
}

// flat are the values of an object by their paths.
func flat(path string, raw json.RawMessage) [][2]string {
	var of map[string]json.RawMessage
	if json.Unmarshal(raw, &of) == nil && of != nil {
		var out [][2]string
		for _, k := range slices.Sorted(maps.Keys(of)) {
			out = append(out, flat(path+"."+k, of[k])...)
		}
		return out
	}
	var text string
	var list []string
	switch {
	case json.Unmarshal(raw, &list) == nil && list != nil:
		text = strings.Join(list, ", ")
	case bytes.Equal(raw, []byte("null")):
		text = "-"
	case json.Unmarshal(raw, &text) != nil:
		text = string(raw)
	}
	return [][2]string{{path, text}}
}

// environ reads one variable of the command's environment.
func environ(r *console.Run, name string) string {
	env := os.Environ
	if r.Env.Environ != nil {
		env = r.Env.Environ
	}
	for _, kv := range env() {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}
