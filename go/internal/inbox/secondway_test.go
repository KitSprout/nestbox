package inbox_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/reach"
	"nestbox/internal/core/turns"
	"nestbox/internal/decl"
)

// otherTool is a way into the sessions of another tool: those of the folder web. It has no
// hook, no line and no box; its turns are begun by a call and its texts asked for by none.
type otherTool struct {
	reach.Nowhere
	c     core.Core
	begun []reach.Begin
	busy  map[string]bool
}

func (*otherTool) Name() string           { return "othertool" }
func (*otherTool) Declare(*decl.Decl)     {}
func (*otherTool) Has(folder string) bool { return folder == "web" }
func (o *otherTool) Start(c core.Core) error {
	o.c = c
	c.Contribute(core.WayPart(o))
	return nil
}

func (o *otherTool) Read(context.Context) (reach.State, error) { return o.busy, nil }

func (o *otherTool) Reading(state reach.State) func(reach.Session) reach.Here {
	busy, looked := state.(map[string]bool)
	return func(s reach.Session) reach.Here {
		here := reach.Here{Can: func(a reach.Ask) reach.Answer {
			if a.Kind == reach.Question {
				return reach.Answer{Why: "asks_nobody"}
			}
			return reach.Answer{May: true, Ready: true, Unseen: true}
		}}
		if looked {
			if here.Status = reach.Idle; busy[s.Record.ID] {
				here.Status = reach.Busy
			}
		}
		return here
	}
}

func (o *otherTool) Begin(b reach.Begin, done func(error)) bool {
	o.begun = append(o.begun, b)
	done(nil)
	return true
}

func (*otherTool) Text(w reach.Words) string { return fmt.Sprintf("case %d", w.Case) }
func (*otherTool) Says(why reach.Why) string { return "another tool: " + string(why) }

// A second way into sessions, beside the one that is there: messages come in, are shown and
// are told of through it, and the inbox knows no more of it than package reach has.
func TestMessagesComeInThroughAnotherToolsWay(t *testing.T) {
	t.Parallel()
	const automatic, asks = "defaults.deliver = [{way = \"automatic\"}]\n", "defaults.deliver = [{way = \"ask_first\"}]\n"
	o := &otherTool{busy: map[string]bool{}}
	w := newWorldWith(t, opt{settings: automatic}, o)
	w.open("s", "notes", "1")
	w.open("a", "web", "1")
	w.h.Advance(time.Minute)
	side := core.Inbox(o.c)

	id := w.mustSend("s", "a", "the build is red")
	w.h.Advance(time.Second)
	if len(o.begun) != 1 || o.begun[0].Session != "a" || o.begun[0].Folder != "web" || o.begun[0].Messages != 1 || len(w.lines)+len(w.wakes) != 0 {
		t.Fatalf("begun: %+v, and by the other way %q %q", o.begun, w.lines, w.wakes)
	}
	at := w.c.Now()
	for i := range w.sessions { // as whoever keeps the sessions records it
		if w.sessions[i].ID == "a" {
			w.sessions[i].Turns = turns.List{{Began: at}}
		}
	}
	side.Began(reach.Turn{Session: "a", Folder: "web", At: at, Kind: reach.Delivery, ID: o.begun[0].ID})
	g := side.Give(reach.Moment{Session: "a", Folder: "web", ID: "t1", Login: true})
	if g.Fill == nil {
		t.Fatal("nothing is given")
	}
	text := g.Fill(8000)
	if !strings.HasPrefix(text, fmt.Sprintf("case %d\n", reach.Delivered)) || !strings.Contains(text, "the build is red") {
		t.Errorf("given: %s", text)
	}
	side.Arrived("a", "t1")
	if got := w.state(id); got != "read" {
		t.Errorf("the message is %s", got)
	}
	shown := side.Show(reach.Place{Session: "a", Folder: "web", ID: "d1", Above: true})
	if len(shown.Messages) != 1 || !strings.HasSuffix(shown.Messages[0], "\n\nthe build is red") {
		t.Errorf("shown: %q", shown.Messages)
	}
	side.Seen("a", "d1")
	if again := side.Show(reach.Place{Session: "a", Folder: "web", ID: "d2", Above: true}); len(again.Messages) != 0 {
		t.Errorf("shown again: %q", again.Messages)
	}
	w.h.Settle()

	// Its own reasons are told in its own words, and the other folder goes by its own way.
	w.settings(w.h.Layout.HostSettings, asks)
	if why := w.read(w.mustSend("s", "a", "and now?")).Why; why != "another tool: asks_nobody" {
		t.Errorf("why: %q", why)
	}
	w.settings(w.h.Layout.HostSettings, automatic)
	w.status["s"] = "idle"
	w.mustSend("a", "s", "green again")
	w.h.Advance(time.Minute)
	if len(w.lines) != 1 || slices.ContainsFunc(o.begun, func(b reach.Begin) bool { return b.Session == "s" }) {
		t.Errorf("into the first tool's session: %q; asked of the second: %+v", w.lines, o.begun)
	}
}
