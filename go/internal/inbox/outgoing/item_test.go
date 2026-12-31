package outgoing

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/manifest"
)

var at = time.Date(2026, 12, 31, 9, 30, 0, 0, time.UTC)

func own(source, via string) *stored.Record {
	r := &stored.Record{Message: form.Message{ID: "msg-0", SourceMsgID: "b-1", Source: form.Source{Type: source, ID: "ci"}, Via: via}}
	return r
}

// A state that was written for one interface is given to the other in its own words, or is
// an item that this one does not have, as after an update and after a way back.
func TestAStateIsGivenInTheWordsOfTheInterface(t *testing.T) {
	sent, brought := own(parties.SourceExtension, ""), own(parties.SourcePerson, "ci")
	for name, c := range map[string]struct {
		e            form.Ended
		orig         *stored.Record
		former, line string
	}{
		"read, of one it sent":        {form.Ended{State: "read"}, sent, "status done " + ownRead, "read "},
		"written under 1":             {form.Ended{State: "read", Reason: ownRead}, nil, "status done " + ownRead, "read "},
		"expired":                     {form.Ended{State: "expired"}, sent, "status expired " + ownExpired, "expired "},
		"unclaimed":                   {form.Ended{State: "unclaimed", Reason: "needs_session"}, sent, " unclaimed ", "unclaimed needs_session"},
		"read, of one it brought in":  {form.Ended{State: "read"}, brought, "state read ", "read "},
		"deleted, so nothing is left": {form.Ended{State: "deleted"}, nil, "state deleted ", "deleted "},
		"unread, brought in":          {form.Ended{State: "unread"}, brought, " unread ", "unread "},
	} {
		c.e.SourceMsgID = "b-1"
		it := Of(stored.Record{Message: form.Message{ID: "msg-1", Kind: manifest.TakesState, CreatedAt: at, ReplyTo: "msg-0", Ended: &c.e}}, c.orig, "ci", nil, nil)
		if got := it.Former.Kind + " " + it.Former.State + " " + it.Former.Reason; got != c.former {
			t.Errorf("%s: interface 1 %q, want %q", name, got, c.former)
		}
		if got := it.State + " " + it.Reason; got != c.line || it.Kind != manifest.TakesState || it.SourceMsgID != "b-1" || it.ReplyTo != "msg-0" {
			t.Errorf("%s: %q, want %q", name, got, c.line)
		}
	}
}

func TestWhoWroteAnItemIsNamedByAnAddress(t *testing.T) {
	message := func(src form.Source, target form.Target) stored.Record {
		return stored.Record{Message: form.Message{ID: "msg-1", Kind: manifest.TakesMessage, CreatedAt: at, Body: "x", Source: src, Target: target, Via: "relay",
			Person: &form.Person{Name: "amy", Title: new(string)}}}
	}
	itself := form.Target{Type: parties.TargetExtension, Address: "extension:ci"}
	titles := map[string]string{"s1": "Plan\nof work"}
	for name, c := range map[string]struct {
		r    stored.Record
		want string
	}{
		"a session":                    {message(form.Source{Type: parties.SourceSession, ID: "s1", Address: "box/web/1", Folder: "web"}, itself), "box/web/1|Plan of work"},
		"one without an address":       {message(form.Source{Type: parties.SourceSession, ID: "s2", Folder: "web"}, itself), "box/web|"},
		"one opened by hand":           {message(form.Source{Type: parties.SourceFolder, ID: "box/web", Address: "box/web", Folder: "web"}, itself), "box/web|"},
		"somebody of another":          {message(form.Source{Type: parties.SourcePerson, ID: "amy", Address: "person:amy"}, itself), "person:amy|amy (via relay)"},
		"for a target, whoever it was": {message(form.Source{Type: parties.SourcePerson, ID: "amy", Address: "person:amy"}, form.Target{Type: parties.TargetPerson, Address: "ticket:1", Via: "ci"}), "|"},
	} {
		if it := Of(c.r, nil, "ci", []string{"box"}, titles); it.From+"|"+it.FromTitle != c.want {
			t.Errorf("%s: %q, want %q", name, it.From+"|"+it.FromTitle, c.want)
		}
	}
}

// The week is nestbox's own; an end that the sender gave is told.
func TestTheEndOfValidityOfItsSenderIsGiven(t *testing.T) {
	r := stored.Record{Message: form.Message{ID: "msg-1", Kind: manifest.TakesMessage, CreatedAt: at, Body: "x", Target: form.Target{Type: parties.TargetExtension, Address: "extension:ci"}}}
	r.ExpiresAt = LastDay(nil, at)
	if it := Of(r, nil, "ci", nil, nil); it.ExpiresAt != nil {
		t.Errorf("the week: %v", it.ExpiresAt)
	}
	early := at.Add(time.Hour)
	r.ExpiresAt = LastDay(&early, at)
	b, err := Of(r, nil, "ci", nil, nil).Input(2)
	if err != nil || !strings.HasSuffix(string(b), `"to":"extension:ci","expires_at":"2026-12-31T10:30:00Z"}`+"\n") {
		t.Errorf("an hour: %s %v", b, err)
	}
}

func TestATextTooLongForAVariableIsOnStandardInputOnly(t *testing.T) {
	r := stored.Record{Message: form.Message{ID: "msg-1", Kind: manifest.TakesMessage, CreatedAt: at, Body: strings.Repeat("x", variableMax+1), Target: form.Target{Type: parties.TargetExtension, Address: "extension:ci"},
		Source: form.Source{Type: parties.SourceSession, Address: "a\x00b"}}}
	it := Of(r, nil, "ci", nil, nil)
	for number := 1; number <= 2; number++ {
		if v := it.Variables(number); len(v) != 2 || v["ID"] != "msg-1" || v["KIND"] != "message" {
			t.Errorf("interface %d: %d variables", number, len(v))
		}
		if b, err := it.Input(number); err != nil || len(b) < variableMax {
			t.Errorf("interface %d on standard input: %d %v", number, len(b), err)
		}
	}
}
