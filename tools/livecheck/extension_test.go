package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// extFake plays the extension's part of the world: adding and removing it,
// its messages and what nestbox hands to its program.
type extFake struct {
	added bool
	msgs  []messageRow
	own   map[string]string // the extension's own ids, with the message of each
	n     int
	// Faults to play: notTaken keeps the item from the program, twice takes
	// one id twice, anywhere lets it send to every folder, silent has the
	// program answer nothing, late has an update try nothing at once.
	notTaken, twice, anywhere, silent, late bool
	// lists has the inbox list what the extension is told of its own messages.
	lists bool
	// waits keeps a message for an automatic turn waiting.
	waits bool
}

func (e *extFake) write(m messageRow) string {
	e.n++
	m.ID = fmt.Sprintf("msg-01EXT%02d", e.n)
	e.msgs = append(e.msgs, m)
	return m.ID
}

func (e *extFake) find(id string) *messageRow {
	for i := range e.msgs {
		if e.msgs[i].ID == id {
			return &e.msgs[i]
		}
	}
	return nil
}

func option(args []string, name string) string {
	if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// hand gives an item to the extension's program, as the run's own take.sh
// keeps it.
func (w *world) hand(m *messageRow, state, own string) {
	p := w.l.p
	if _, err := os.Stat(p.Away); err == nil || w.ext.notTaken {
		f, err := os.OpenFile(p.Tried, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		must(w.t, err)
		_, err = fmt.Fprintln(f, m.ID, m.Kind)
		must(w.t, errors.Join(err, f.Close()))
		at := w.l.clk.Now().Add(time.Minute)
		m.Next = &nextStep{What: "retry", At: &at}
		return
	}
	dir := filepath.Join(p.Data, "extensions", extName, "data")
	must(w.t, os.MkdirAll(dir, 0o700))
	b, _ := json.Marshal(map[string]any{"id": m.ID, "kind": m.Kind, "text": m.Text, "from": m.From, "state": state, "source_msg_id": own})
	must(w.t, os.WriteFile(filepath.Join(p.Items, m.ID+".run"), []byte("nestbox\n"+realPath(dir)+"\n"), 0o600))
	must(w.t, os.WriteFile(filepath.Join(p.Items, m.ID+".json"), b, 0o600))
	m.State, m.Next = "read", nil
}

// tryItems hands over the items that wait: those due at now, or every one
// for the zero time.
func (w *world) tryItems(now time.Time) {
	for i := range w.ext.msgs {
		if m := &w.ext.msgs[i]; m.Kind == "state" && m.State != "read" && (now.IsZero() || !m.Next.At.After(now)) {
			w.hand(m, "read", endedID)
		}
	}
}

// extension answers the commands of the extension's steps; the world is
// locked.
func (w *world) extension(line string, c Cmd) (Result, bool) {
	e := &w.ext
	args := c.Args[1:]
	ok := func(out string) (Result, bool) { return Result{Stdout: out}, true }
	switch {
	case strings.HasPrefix(line, "extensions add "):
		if !slices.Equal(c.Menu, extMenu) || !c.Terminal {
			w.t.Errorf("extensions add: the choices %v on a terminal %v", c.Menu, c.Terminal)
		}
		if _, err := os.Stat(filepath.Join(args[2], "nestbox-extension.json")); err != nil {
			w.t.Error(err)
		}
		e.added = true
		f := w.listed[workName]
		f.items = append(f.items, map[string]any{"from": extAddress})
		return ok("livecheck was added; run 'nestbox help livecheck' to see its commands.\r\n")
	case strings.HasPrefix(line, "extensions remove "):
		e.added = false
		w.listed[workName].items = nil
		return Result{Stdout: "Remove livecheck? [y/N] y\r\nlivecheck was removed.\r\n", Answered: 1}, true
	case line == "extensions --json":
		rows := []any{}
		if e.added {
			rows = append(rows, map[string]any{"name": extName, "state": "ok", "reason": nil})
		}
		b, _ := json.Marshal(map[string]any{"schema": 3, "rows": rows})
		return ok(string(b))
	case strings.HasPrefix(line, "extensions update "):
		b, err := os.ReadFile(filepath.Join(w.l.p.Ext, extManifest))
		if must(w.t, err); !e.late && strings.Contains(string(b), `"version": "1.0.1"`) { // else nothing is new
			w.tryItems(time.Time{})
		}
		return ok("livecheck runs in place.\r\n")
	case strings.HasPrefix(line, "api send "):
		if option(args, "--to") == entryName && !e.anywhere {
			return Result{Code: 3, Stderr: "error: livecheck may not send to entry\n"}, true
		}
		id := option(args, "--source-msg-id")
		if held, again := e.own[id]; again && !e.twice {
			return ok("Message " + held + " was taken; it comes in only when the user asks for it in a session.\n")
		}
		to := option(args, "--to") // without it the message is of no folder
		if to != "" {
			to = w.l.cfg.HostName + "/" + to
		}
		m := e.write(messageRow{Kind: "message", State: "unclaimed", From: extAddress, To: to,
			Text: option(args, "--text"), CreatedAt: w.l.clk.Now()}) // of no certain session
		if l := w.listed[workName]; len(l.items) == 1 && l.items[0].(map[string]any)["way"] == "automatic" && !e.waits {
			m := e.find(m) // a turn begins with it by itself
			m.State, m.Session, m.ChangedAt = "read", w.l.cfg.HostName+"/"+workName+"/1", w.l.clk.Now()
		}
		if e.own == nil {
			e.own = map[string]string{}
		}
		e.own[id] = m
		return ok("Message " + m + " was taken; it comes in only when the user asks for it in a session.\n")
	case strings.HasPrefix(line, "inbox mark "):
		m := e.find(args[2])
		m.State, m.Next = args[3], nil
		it := e.write(messageRow{Kind: "state", State: "unread", From: "nestbox", To: extAddress, ReplyTo: m.ID,
			Text: "The message was read: " + m.Text, CreatedAt: w.l.clk.Now()})
		w.hand(e.find(it), "read", endedID)
		return ok("Message " + m.ID + " is read.\n")
	case line == "inbox", line == "inbox --all":
		w.tryItems(w.l.clk.Now())
		out := "ID  STATE  NEXT  FROM  TO  RECEIVED  SESSION  TEXT\n"
		for _, m := range e.msgs {
			if m.Kind == "state" && !e.lists {
				continue
			}
			out += m.ID + "  " + m.State + "  " + m.next() + " 08:01  " + m.From + "  " + m.To + "  " + m.Text + "\n"
		}
		return ok(out)
	case strings.HasPrefix(line, "inbox ") && strings.HasSuffix(line, "--json"):
		b, _ := json.Marshal(map[string]any{"schema": 3, "rows": w.extMessages(line), "total": 0})
		return ok(string(b))
	}
	return Result{}, false
}

// extMessages are the extension's messages an inbox list shows.
func (w *world) extMessages(line string) []messageRow {
	out := []messageRow{}
	folder := option(strings.Fields(line), "--folder")
	for _, m := range w.ext.msgs {
		if m.Kind == "state" {
			continue // in no list
		}
		ended := !m.waits()
		if strings.Contains(line, "--all") || !ended && (folder == "" || strings.HasSuffix(m.To, "/"+folder)) {
			out = append(out, m)
		}
	}
	return out
}

// The run adds its extension in the menu, sends with it, has it told how a
// message ended and removes it before the folder is disabled; no step gives a
// session a prompt.
func TestTheExtensionsStepsInAWholeRun(t *testing.T) {
	w, l := newWorld(t)
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d; failed: %v", code, l.failed)
	}
	send := "nestbox api send --extension livecheck --to work --source-msg-id notice-1 --text live-check-notice"
	order := []string{"nestbox add " + l.p.Work, "nestbox extensions add " + l.p.Ext, "nestbox folders --json", send, "nestbox inbox --folder work --verbose --json",
		send, "nestbox api send --extension livecheck --to entry", "nestbox inbox mark msg-01EXT02 read", "nestbox extensions update livecheck",
		"nestbox extensions remove livecheck", "nestbox disable work"}
	if at := inOrder(w.calls, order); at != "" {
		t.Fatalf("out of order at %q:\n%s", at, strings.Join(w.calls, "\n"))
	}
	if cap := captureOf(l); !strings.Contains(cap, "Kind:state") || !strings.Contains(cap, "in its menu: Enter on Sends messages to, Space on work, Enter, ") {
		t.Errorf("the capture does not show the item or the choices")
	}
}

// What goes wrong between nestbox and an extension fails its step.
func TestTheExtensionsStepsFail(t *testing.T) {
	for name, c := range map[string]struct {
		fault func(*extFake)
		want  string
	}{
		"the item is not handed over": {func(e *extFake) { e.notTaken = true }, "the program has the item not within"},
		"an update tries nothing":     {func(e *extFake) { e.late = true }, "the update did not have it tried at once"},
		"the item is listed":          {func(e *extFake) { e.lists = true }, "lists what the extension is told of its own message"},
		"one id is taken twice":       {func(e *extFake) { e.twice = true }, "holds 2 messages live-check-notice, not one"},
		"a folder not chosen":         {func(e *extFake) { e.anywhere = true }, "exit code 0, expected 3"},
	} {
		t.Run(name, func(t *testing.T) {
			w, l := newWorld(t)
			c.fault(&w.ext)
			if code := l.Run(context.Background()); code != 1 || !strings.Contains(strings.Join(l.failed, "\n"), c.want) {
				t.Errorf("exit %d; no failure saying %q: %v", code, c.want, l.failed)
			}
		})
	}
}

// An extension that gives no answer fails turn 7.
func TestTurnSevenFailsWithoutTheAnswer(t *testing.T) {
	w, l, _ := newTurnWorld(t)
	w.ext.silent = true
	l.Run(context.Background())
	if failed := strings.Join(l.failed, "\n"); !strings.Contains(failed, "the extension's answer is in the inbox not within") {
		t.Errorf("failures: %s", failed)
	}
}

// A message for an automatic turn comes in without a prompt; one that waits fails the step,
// and the list is taken out in either case.
func TestAMessageThatComesInByItself(t *testing.T) {
	for _, waits := range []bool{false, true} {
		w, l, _ := newTurnWorld(t)
		w.ext.waits = waits
		code := l.Run(context.Background())
		failed := strings.Join(l.failed, "\n")
		if (code != 0) != waits || strings.Contains(failed, "the message did not come into nb-live/work/1 within") != waits {
			t.Errorf("waits %v: exit %d, %s", waits, code, failed)
		}
		order := []string{`nestbox settings set folder.deliver [{from = "extension:livecheck", way = "automatic", session = "work/1"}] --folder work`,
			"nestbox api send --extension livecheck --to work --source-msg-id notice-3", "nestbox settings set folder.deliver --remove --folder work", "nestbox remove mail"}
		if at := inOrder(w.calls, order); at != "" {
			t.Errorf("waits %v: out of order at %q", waits, at)
		}
	}
}

// The extension's program, run as nestbox runs it, with a stand-in for the
// installed copy: it does nothing for another data location, says when the
// outside is away, keeps the item and answers a message.
func TestTheExtensionsProgram(t *testing.T) {
	_, l := newWorld(t)
	for _, d := range []string{l.p.Ext, l.p.Items, filepath.Dir(l.p.Bin)} {
		must(t, os.MkdirAll(d, 0o700))
	}
	if p := l.writeExtension(); p != nil {
		t.Fatal(p)
	}
	must(t, os.WriteFile(l.p.Bin, []byte("#!/bin/sh\necho \"$*\" > '"+l.p.Items+"/sent'\n"), 0o700))
	r := &realRunner{dir: t.TempDir(), clock: realClock{}}
	run := func(home, kind string) Result {
		return r.Run(context.Background(), Cmd{Args: []string{"/bin/sh", "-c", `echo '{"id":"m1","kind":"` + kind + `"}' | "$0"`, filepath.Join(l.p.Ext, "take.sh")},
			Env: []string{"PATH=/usr/bin:/bin", dataHomeVar + "=" + home, "NESTBOX_EXT_ITEM_ID=m1", "NESTBOX_EXT_ITEM_KIND=" + kind,
				"NESTBOX_EXT_ITEM_TEXT=" + jobText, "NESTBOX_EXT_CALLER=nestbox"}, Dir: l.p.Items, Timeout: time.Minute})
	}
	if res := run("/elsewhere", "message"); res.Code != 1 {
		t.Errorf("another data location: %+v", res)
	}
	must(t, os.WriteFile(l.p.Away, nil, 0o600))
	if res := run(l.p.DataHome, "message"); res.Code != 6 {
		t.Errorf("away: %+v", res)
	}
	if b, _ := os.ReadFile(l.p.Tried); string(b) != "m1 message\n" {
		t.Errorf("away it noted %q", b)
	}
	must(t, os.Remove(l.p.Away))
	if _, ok := l.readItem("m1"); ok {
		t.Error("an item was kept before one was taken")
	}
	if res := run(l.p.DataHome, "status"); res.Code != 0 {
		t.Errorf("status: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(l.p.Items, "sent")); err == nil {
		t.Error("a status was answered")
	}
	if res := run(l.p.DataHome, "message"); res.Code != 0 {
		t.Errorf("message: %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(l.p.Items, "sent")); string(b) != "api send --reply-to m1 --text live-check-done: live-check-job\n" {
		t.Errorf("sent %q", b)
	}
	if it, ok := l.readItem("m1"); !ok || it.Kind != "message" || it.Caller != "nestbox" || realPath(it.Dir) != realPath(l.p.Items) {
		t.Errorf("kept %+v %v", it, ok)
	}
}
