package changes

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/facts"
	"nestbox/internal/extform"
	"nestbox/internal/manifest"
	"nestbox/internal/switchlog"
)

// After a switch that the user asked for, the extensions that rest since the version in use
// does not run them are brought to their newest version, one after the other: what asked for
// the switch is the yes to it. One that does not run either, or that brings something to
// decide, stays as it is, and why is told with the result of the switch.
type after struct {
	extform.AfterSwitch
	began string                // the last switch seen under way, whose end this nestbox sees
	next  []switchlog.Extension // the extensions still to go through
}

const (
	// environWait is how long the first look waits for the login shell's environment.
	environWait = time.Minute
	// updateWait is how long the update of one is waited for; it goes on after that.
	updateWait = 20 * time.Minute
	// againFor is how long after a switch a nestbox that starts goes through them once more:
	// the one before may have ended in the middle of it.
	againFor = time.Hour
)

func (m *Module) followSwitches() {
	m.c.Handle(extform.OpAfterSwitch, func(call *core.Call) { call.Reply(m.afterSwitch()) })
	look := func() {
		switch j := m.c.Facts().Switch(); {
		case j == nil:
		case j.Result == nil:
			m.after.began = j.ID
		case m.after.began == j.ID && m.after.Switch != j.ID && bringsBack(j) && j.To == m.c.Version():
			m.goThrough(j)
		}
	}
	if j := m.c.Facts().Switch(); j != nil && j.Result != nil && m.c.Now().Sub(j.Result.At.Time) < againFor {
		m.after.began = j.ID
	}
	look()
	m.c.On(core.OnFact(facts.FactSwitch, core.Act, func(facts.Change) { look() }))
}

// bringsBack says whether the switch j has ended well and was asked for: an update by itself
// waits for such an extension instead.
func bringsBack(j *switchlog.Journal) bool {
	return j.Result.Outcome == switchlog.OutcomeDone && j.Kind != switchlog.KindClaude &&
		(j.Caller == switchlog.CallerUpdate || j.Caller == switchlog.CallerInstall)
}

func (m *Module) afterSwitch() extform.AfterSwitch {
	a := m.after.AfterSwitch
	a.Rows, a.Changing = slices.Clone(a.Rows), slices.Sorted(maps.Keys(m.busy))
	if a.Rows == nil {
		a.Rows = []extform.Brought{}
	}
	if a.Changing == nil {
		a.Changing = []string{}
	}
	return a
}

// goThrough begins with the extensions that the version which j switched to does not run.
func (m *Module) goThrough(j *switchlog.Journal) {
	m.after.AfterSwitch, m.after.next = extform.AfterSwitch{Switch: j.ID}, slices.Clone(j.Extensions)
	until := m.c.Now().Add(environWait)
	var ready func()
	ready = func() {
		if m.after.Switch != j.ID {
			return
		}
		if _, known := m.book.Environ(); !known && len(m.after.next) > 0 && m.c.Now().Before(until) {
			m.c.At(m.c.Now().Add(time.Second), core.Act, "extensions.after_switch", ready)
			return
		}
		m.nextAfter()
	}
	ready()
}

// nextAfter goes on with the next of them.
func (m *Module) nextAfter() {
	if len(m.after.next) == 0 {
		m.after.Over = true
		return
	}
	was, id := m.after.next[0], m.after.Switch
	name := was.Name
	m.after.next = m.after.next[1:]
	m.bringUp(was, m.c.Now().Add(updateWait), func(b *extform.Brought) {
		if m.after.Switch != id {
			return
		}
		if b != nil {
			b.Name = name
			m.after.Rows = append(m.after.Rows, *b)
			m.c.Log().Info("extensions.after_switch", "an extension that the version in use did not run was gone through", "extension", name, "runs", b.Runs, "why", b.Text)
		}
		m.nextAfter()
	})
}

// bringUp updates the extension, which was at a version that rests, or says why it stays; nil
// for one that is gone. A change of it that is under way is waited for until then.
func (m *Module) bringUp(was switchlog.Extension, until time.Time, done func(*extform.Brought)) {
	name := was.Name
	if m.busy[name] || m.underWay(name) {
		if m.c.Now().Before(until) {
			m.c.At(m.c.Now().Add(time.Second), core.Act, "extensions.after_switch_busy", func() { m.bringUp(was, until, done) })
			return
		}
		done(&extform.Brought{Text: stillUpdated(name)})
		return
	}
	x, row, ok := m.book.Now(name)
	if !ok {
		done(nil)
		return
	}
	if x.Problem != "" {
		m.bringOn(name, x, row, x.Problem, done)
		return
	}
	// It reads: whether it finds here what it needs is looked at with the login shell's environment.
	environ, _ := m.book.Environ()
	in := lookedFor{lay: m.c.Layout(), host: m.hostWith(environ), row: row, x: x}
	core.Go(m.c, "look_again", 0, in, func(_ context.Context, in lookedFor) ([]string, error) {
		dir := in.lay.ExtensionVersion(in.x.Name, in.row.Version)
		if in.row.Source.Kind == extform.FromFolder {
			dir = in.row.Source.Address
		}
		return manifest.CheckPrepared(dir, in.host, in.row.Environment).Problems, nil
	}, func(problems []string, _ error) {
		if len(problems) == 0 {
			text := strings.TrimSpace(name+" "+row.Version) + " runs."
			if was.Version != "" && row.Version != "" && row.Version != was.Version { // before this nestbox started
				text = updatedText(name, was.Version, row.Version)
			}
			done(&extform.Brought{Runs: true, Text: text})
			return
		}
		m.bringOn(name, x, row, strings.Join(problems, "; "), done)
	})
}

func (m *Module) bringOn(name string, x *extform.Installed, row extform.Row, problem string, done func(*extform.Brought)) {
	rests := func(why, then string) {
		done(&extform.Brought{Text: strings.TrimRight(why, ". ") + ". " + then})
	}
	again := "Run 'nestbox extensions update " + name + "'."
	switch {
	case m.ownWord(name):
		rests(name+" cannot run, since nestbox has a command of this name", "Run 'nestbox extensions remove "+name+"', then add it again with --as <another name>.")
		return
	case row.Source.Kind == extform.FromFolder:
		rests(name+" cannot run: "+problem, "Its files are in "+m.home(row.Source.Address)+"; change them there.")
		return
	}
	m.find(lookedFor{x: x, row: row}, nil, func(l *looked, err error) {
		if err != nil {
			rests(err.Error(), again)
			return
		}
		if l.nothing != "" {
			m.leave(l.token)
			rests(l.nothing, again)
			return
		}
		if fresh := decides(x, l); len(fresh) > 0 {
			m.leave(l.token)
			rests(fmt.Sprintf("%s stays at version %s: version %s brings something to decide (%s)", name, l.was, l.version, strings.Join(fresh, "; ")), again)
			return
		}
		content, _ := json.Marshal(extform.UpdateContent{Extension: name, Look: l.token})
		var late *core.Timer
		m.ends[name] = func(why string) {
			delete(m.ends, name)
			late.Stop()
			if now, _, there := m.book.Now(name); why == "" && there {
				why = now.Problem
			}
			if why != "" {
				rests(why, again)
				return
			}
			done(&extform.Brought{Runs: true, Text: updatedText(name, l.was, l.version)})
		}
		late = m.c.At(m.c.Now().Add(updateWait), core.Act, "extensions.after_switch_late", func() {
			if m.ends[name] != nil {
				delete(m.ends, name)
				done(&extform.Brought{Text: stillUpdated(name)})
			}
		})
		m.c.Changes().ProposeThen(change.Proposal{Kind: extform.KindUpdate, Content: content, Made: true}, func(_ change.Proposed, err error) {
			if end := m.ends[name]; err != nil && end != nil {
				end(err.Error())
			}
		})
	})
}

// underWay says whether a change of the extension is recorded that has not ended, which this
// nestbox may still have to take up.
func (m *Module) underWay(name string) bool {
	all, err := m.c.Changes().Records()
	return err == nil && slices.ContainsFunc(all, func(r confirm.Record) bool {
		return r.State == confirm.Applying && slices.ContainsFunc(target(name), func(t confirm.Target) bool { return slices.Contains(r.Targets, t) })
	})
}

func updatedText(name, was, now string) string {
	return fmt.Sprintf("%s was updated from version %s to %s and runs again.", name, was, now)
}

func stillUpdated(name string) string {
	return name + " is still being updated; 'nestbox extensions' shows how it stands."
}

// tellEnd says to who waits for it how the change of the extension ended, "" where it was made.
func (m *Module) tellEnd(name, why string) {
	if end := m.ends[name]; end != nil {
		end(why)
	}
}

// ownWord says whether nestbox has a command of the name.
func (m *Module) ownWord(name string) bool {
	var words []string
	for _, d := range m.c.Declarations() {
		for _, c := range d.Commands() {
			word, _, _ := strings.Cut(c.Name, " ")
			words = append(words, word)
		}
	}
	return manifest.Reserved(name, words)
}

// decides is what the version found asks of the user: a choice that is new, and what it may
// do that it could not before.
func decides(x *extform.Installed, l *looked) []string {
	was, err := manifest.Parse([]byte(l.row.Manifest), "")
	if err != nil { // this nestbox does not read it: what was agreed to stands in the record
		was = agreed(x.Record, l.m)
	}
	g := extform.Gain(x, was, l.m)
	if fresh := slices.Concat(g.Labels, g.Permissions); len(fresh) > 0 {
		return fresh
	}
	return gainsMore(l, x, x.With(l.m, g.Record), g)
}

// agreed are the capabilities that the record says the user agreed to, as the manifest m of a
// later version would word them.
func agreed(r extform.Record, m *manifest.Manifest) *manifest.Manifest {
	was := &manifest.Manifest{}
	if s := r.Messages; s != nil && m.Messages != nil {
		messages := *m.Messages
		messages.Subscribe = s.Subscribe
		if len(s.Folders) == 0 {
			messages.Send = ""
		}
		was.Messages, was.Inbox = &messages, s.Inbox
	}
	if r.Fetch != nil {
		was.Fetch = m.Fetch
	}
	if r.Report != nil {
		was.Report = m.Report
	}
	if r.ServiceAsked {
		was.Service = m.Service
	}
	if r.HealthEvery > 0 {
		was.Health = m.Health
	}
	return was
}
