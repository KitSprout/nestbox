package changes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/extform"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
)

func updateAsked(r change.PlanRequest) (c extform.UpdateContent, err error) {
	if err := json.Unmarshal(r.Content, &c); err != nil || c.Extension == "" {
		return c, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: "The update of an extension needs extension, its installed name."}
	}
	return c, nil
}

func (m *Module) lookUpdate(r change.PlanRequest, done func(any, error)) {
	c, err := updateAsked(r)
	var in lookedFor
	if err == nil && c.Look == "" {
		in.back = c.Back
		in.x, in.row, err = m.installed(c.Extension, 0)
	}
	if err != nil {
		done(nil, err)
		return
	}
	m.prepared(r, c.Look, in, done)
}

func (m *Module) planUpdate(r change.PlanRequest) (change.Plan, error) {
	l, _ := r.Found.(*looked)
	if l == nil && r.RevertOf != "" { // the way back is on this host, and fetched from nowhere
		c, err := updateAsked(r)
		if err != nil {
			return change.Plan{}, err
		}
		x, now, err := m.installed(c.Extension, 0)
		if err != nil {
			return change.Plan{}, err
		}
		environ, _ := m.book.Environ()
		in := lookedFor{lay: m.c.Layout(), clk: m.c.Clock(), host: m.hostWith(environ), back: true, x: x, row: now, environ: environ, home: m.home}
		if l, err = lookForUpdate(context.Background(), in); err != nil {
			return change.Plan{}, err
		}
	}
	if l == nil {
		return change.Plan{}, errNoLook
	}
	p, err := m.statedUpdate(r, l)
	if err != nil {
		m.letGo(details{Look: l.token, Copy: l.copy})
	}
	return p, err
}

// statedUpdate says which version is to run, and what is new in it.
func (m *Module) statedUpdate(r change.PlanRequest, l *looked) (change.Plan, error) {
	c, err := updateAsked(r)
	if err != nil {
		return change.Plan{}, err
	}
	x, now, err := m.installed(c.Extension, l.from)
	if err != nil {
		return change.Plan{}, err
	}
	name := x.Name
	was := extform.AgreedTo(now.Record, now.Manifest, l.m)
	g := extform.Gain(x, was, l.m)
	ch := Chooser{Name: name, M: l.m, Home: m.c.Layout().Home, Folders: m.folders()}
	first := ch.Kept(g.Record)
	next, err := ch.Choose(g.Record, c.Choices)
	if err != nil {
		return change.Plan{}, refuse("%v", err)
	}
	was0, y := x.With(l.m, first), x.With(l.m, next)
	before, after := ChoiceRows(was0), ChoiceRows(y)
	d := details{From: now.Revision, Manifest: digest(l.text), Look: l.token, Copy: l.copy, Version: l.version, Was: l.was, At: &l.source,
		Before: kept(open(now.Record, l.m)), After: kept(open(next, l.m)), Secrets: c.Secrets, Edited: l.text != now.Manifest, What: l.what,
		Setup: len(l.m.Environment) > 0 && l.what != goesBack}
	var lines []string
	for i, w := range after {
		switch fresh := slices.Contains(g.Labels, w[0]); {
		case fresh && secretAsk(l.m, w[0]) == "":
			d.Rows = append(d.Rows, row{Label: w[0], New: w[1]})
			lines = append(lines, w[0]+": "+w[1])
		case !fresh && w[1] != before[i][1]:
			return change.Plan{}, refuse("%q is chosen for %s already, and an update takes only what is new in it; change it with a change of the kind %s", w[0], name, extform.KindSet)
		}
	}
	for _, s := range l.m.Settings {
		switch _, has := y.Value(s); {
		case slices.Contains(c.Secrets, s.Key):
			lines = append(lines, s.Ask+": given, not shown")
		case s.Secret && !has && !s.Optional:
			lines = append(lines, s.Ask+": a secret; it is given at a terminal only: nestbox extensions set "+name)
		}
	}
	if why := ch.Missing(was0, y); why == "" {
		if why = ch.Missing(nil, y); why != "" && r.RevertOf == "" {
			return change.Plan{}, refuse("%s", why)
		}
	}
	for _, p := range g.Permissions {
		lines = append(lines, "Permission: "+p)
	}
	if g.Service && !next.ServiceOff {
		lines = append(lines, "Without its background service: choices with service {on: false} updates it and leaves the service off")
	}
	if g.Service && next.ServiceOff {
		d.Off = l.m.Service.Without
	}
	if was != nil {
		if gone := commandsGone(name, was, l.m); gone != "" {
			lines = append(lines, "Commands that go: "+gone)
		}
	}
	lines = append(lines, dropped(now.Record, l.m)...)
	if l.env != nil && len(l.env.Setup) > 0 && l.what != goesBack {
		lines = append(lines, "Prepares: "+l.env.Name+", running "+strings.Join(l.env.Setup, " "))
	}
	switch l.what {
	case updates:
		d.Older = now.Previous
		data := "Data: copied first, so that 'nestbox extensions update " + name + " --back' goes back"
		if former := manifest.Former(now.Manifest); former != nil {
			d.NoBack = former.Interface
			data = "Data: copied first; there is no way back to " + noBack(l.was, d.NoBack)
		}
		lines = append(lines, "From: "+l.source.Shown()+", tag v"+l.version, data)
	case goesBack:
		lines = append(lines, "Data: as it was before the update to "+l.was+"; that of now is kept for the way forward")
	case inPlace:
		lines = append(lines, "From: "+m.home(l.source.Address)+" (runs in place)")
	}
	applies := "Applies at once"
	if d.Setup {
		applies = "Applies once it is prepared"
	}
	if m.book.ServiceRuns(name) {
		applies += map[bool]string{true: "; its background service is stopped meanwhile", false: "; its background service is started again"}[l.what == updates || l.what == goesBack]
	}
	source := ""
	if r.Caller.Class == 0 {
		source = "nestbox, after a switch of its version"
	}
	p := change.Plan{Source: source, Target: "extension " + name, Sentence: sentenceOfUpdate(l, x, y, g), Lines: append(lines, applies+"."),
		Targets: target(name), Content: c, NeedsConfirm: r.Caller.Class != 0 || r.RevertOf != "", // nestbox itself, after a switch
		Details: d, Old: l.was, New: l.version}
	p.What = name + ": version " + l.was + " -> " + l.version
	if l.what == again || l.what == inPlace {
		p.What = name + ": prepared and taken up again at version " + l.version
	}
	return p, nil
}

// noBack says why there is no way back to the version, which is written for the interface.
func noBack(version string, number int) string {
	return fmt.Sprintf("%s, which is written for interface %d", version, number)
}

func commandsGone(name string, was, m *manifest.Manifest) string {
	var out []string
	for _, c := range was.Commands {
		if _, still := m.Command(c.Name); !still {
			out = append(out, name+" "+c.Name)
		}
	}
	return strings.Join(out, ", ")
}

func sentenceOfUpdate(l *looked, x, y *extform.Installed, g extform.Gained) string {
	var s string
	switch l.what {
	case goesBack:
		s = fmt.Sprintf("Take %s back from version %s to %s, with its data as it was then", l.name, l.was, l.version)
	case again:
		s = fmt.Sprintf("Prepare %s %s again", l.name, l.version)
	case inPlace:
		s = fmt.Sprintf("Take up %s %s again as it is in its folder", l.name, l.version)
	default:
		s = fmt.Sprintf("Update %s from version %s to %s", l.name, l.was, l.version)
	}
	if more := gainsMore(l, x, y, g); len(more) > 0 {
		s += "; " + strings.Join(more, "; ")
	}
	return s + "."
}

// gainsMore is what it may do from then on and nobody was asked about so far.
func gainsMore(l *looked, x, y *extform.Installed, g extform.Gained) []string {
	old := x.With(l.m, extform.Carry(x.Record, l.m))
	old.Record.ServiceOff = old.Record.ServiceOff || g.Service
	more := widened(old, y)
	if was := x.Record.Messages; l.m.Inbox != nil && (was == nil || was.Inbox == nil) {
		more = append(more, carries(l.m.Inbox))
	}
	if was := x.Record.Messages; was != nil && l.m.Messages != nil && slices.ContainsFunc(l.m.Messages.Subscribe, func(t manifest.Take) bool {
		return t.Kind != manifest.TakesEvent && !manifest.Takes(was.Subscribe, t.Kind)
	}) {
		more = append(more, "it gets more of the inbox")
	}
	if was := x.Record.Messages; was != nil && len(newEvents(was, y)) > 0 {
		more = append(more, moreEvents)
	}
	return more
}

const (
	stepMove  = "began to switch the version"
	stepStays = "keeps the version in use" // what was placed of the other goes
)

func (m *Module) applyUpdate(a *change.Applying) {
	var c extform.UpdateContent
	_ = json.Unmarshal([]byte(a.Change.Content), &c)
	d, name := detailsOf(a.Change), c.Extension
	m.busy[name] = true
	m.book.Swept(name, func() { m.applyFree(a, c, d) })
}

func (m *Module) applyFree(a *change.Applying, c extform.UpdateContent, d details) {
	name, lay := c.Extension, m.c.Layout()
	m.freeOr(func(err error) { delete(m.busy, name); a.Fail(err) }, func() {
		x, now, ok := m.book.Now(name)
		switch a.Progress() {
		case stepPrepare: // the warden before was ended in it
			m.stayed(a, name, d, errors.New("nestbox was stopped while it was being prepared; update it again"))
			return
		case stepStays:
			m.stayed(a, name, d, errors.New(d.Why))
			return
		case stepMove:
			m.goOn(a, name, d)
			return
		}
		dir := d.dir(m, name)
		b, _ := os.ReadFile(filepath.Join(dir, manifest.File))
		mf, err := manifest.Parse(b, m.c.Version())
		environ, known := m.environOf(d)
		switch {
		case !ok || now.Revision != d.From:
			err = meanwhile(name)
		case d.Copy != "" && len(b) == 0:
			err = fmt.Errorf("what was fetched of %s is no longer there; update it again", name)
		case digest(string(b)) != d.Manifest || err != nil:
			err = meanwhile(name)
		case !known && d.Setup:
			delete(m.busy, name)
			a.Fail(errors.New("the login shell's environment is not read yet"))
			return
		default:
			if k := disk.NotGiven(lay, name, a.Change.ID, d.Secrets); k != "" {
				err = fmt.Errorf("the value typed for the secret setting %q is not there, so nothing was changed; run the update again", k)
			}
		}
		if err != nil {
			m.over(a, name, err)
			return
		}
		if d.What == goesBack {
			d.Environment = x.Record.PreviousEnvironment
			a.Wrote(d.Was, d.Version, d)
			a.Step(stepMove)
			m.goOn(a, name, d)
			return
		}
		m.stoppable(a.Change.ID)
		a.Step(stepPrepare)
		m.files(func() error {
			if d.Copy == "" {
				return nil
			}
			dir = lay.ExtensionVersion(name, d.Version)
			return disk.CopyOf(d.Copy, d.Version).Place(lay, name)
		}, func(err error) {
			if err != nil {
				m.stayed(a, name, d, err)
				return
			}
			m.setUp(a, name, mf, dir, environ, func(entry string, err error) {
				if err != nil {
					m.stayed(a, name, d, notPrepared("version "+d.Version+": ", err))
					return
				}
				d.Environment = entry
				a.Wrote(d.Was, d.Version, d)
				a.Step(stepMove)
				m.goOn(a, name, d)
			})
		})
	})
}

// whole says why the code that is to run does not lie in its place with the manifest that
// the yes was for.
func (d details) whole(m *Module, name string) error {
	dir := m.c.Layout().ExtensionVersion(name, d.Version)
	if d.At != nil && d.At.Kind == extform.FromFolder {
		dir = d.At.Address
	}
	b, err := os.ReadFile(filepath.Join(dir, manifest.File))
	switch {
	case err != nil:
		return fmt.Errorf("the code of version %s is not there as it was confirmed; update it again", d.Version)
	case digest(string(b)) != d.Manifest:
		return fmt.Errorf("%w; update it again", errEdited)
	}
	return nil
}

// dir is where the code of the version that is to run lies before it is placed.
func (d details) dir(m *Module, name string) string {
	switch {
	case d.Copy != "":
		return disk.CopyOf(d.Copy, d.Version).Dir
	case d.At != nil && d.At.Kind == extform.FromFolder:
		return d.At.Address
	}
	return m.c.Layout().ExtensionVersion(name, d.Version)
}

// stayed ends an update before the version was switched: the one in use stays, and the
// new one's code goes.
func (m *Module) stayed(a *change.Applying, name string, d details, why error) {
	if a.Progress() != stepStays { // cut off from here on, it does not begin again
		d.Why = why.Error()
		a.Wrote(d.Was, d.Version, d)
		a.Step(stepStays)
	}
	m.files(func() error {
		if d.Copy == "" {
			return nil
		}
		return disk.UndoPlace(m.c.Layout(), name, d.Version, d.Was, d.Copy)
	}, func(err error) {
		text := fmt.Sprintf("%s stays at version %s: %v", name, d.Was, why)
		if err != nil {
			text += fmt.Sprintf("; what was placed in %s could not be removed: %v", m.home(m.c.Layout().ExtensionVersion(name, d.Version)), err)
		}
		m.over(a, name, errors.New(text))
		m.book.Changed(name) // what was stopped for it goes on
	})
}

// goOn switches the version: from wherever a warden before was ended in it, too.
func (m *Module) goOn(a *change.Applying, name string, d details) {
	_, now, there := m.book.Now(name)
	apart := d.whole(m, name)
	fail := func(err error) {
		delete(m.busy, name)
		a.Fail(logx.Code(err, "file_write"))
	}
	switch {
	case !there:
		m.stayed(a, name, d, errors.New("it was removed meanwhile"))
	case now.Moving != "":
		m.settle(name, func(err error) {
			if err != nil {
				fail(err)
				return
			}
			m.goOn(a, name, d)
		})
	case now.Revision == d.From+1 && now.Environment == d.Environment && (d.At.Kind == extform.FromFolder || now.Version == d.Version): // it is switched
		m.finish(a, name, d)
	case now.Revision != d.From:
		m.stayed(a, name, d, meanwhile(name))
	case apart != nil: // nothing is stopped for what cannot be taken up
		m.stayed(a, name, d, apart)
	case d.What == updates || d.What == goesBack:
		m.move(a, name, d, fail)
	default: // the version stays, and with it the data
		m.write(name, d, a.Change.ID, func(rec *extform.Record, text string) error { return m.book.Write(name, rec, text) }, func(err error) {
			if err != nil {
				fail(err)
				return
			}
			m.book.Renewed(name)
			m.finish(a, name, d)
		})
	}
}

// move stops all that runs of the extension, and switches its data with its version.
func (m *Module) move(a *change.Applying, name string, d details, fail func(error)) {
	moving := disk.MoveUpdate
	if d.What == goesBack {
		moving = disk.MoveBack
	}
	lay := m.c.Layout()
	stopped := func() {
		if err := m.book.Note(name, moving); err != nil {
			fail(err)
			m.book.Changed(name)
			return
		}
		m.files(func() error { return disk.BeginMove(lay, name, moving) }, func(err error) {
			if err != nil { // nothing is switched: the data goes back, and the version stays
				m.settle(name, func(serr error) {
					if serr != nil {
						fail(errors.Join(err, serr))
						return
					}
					m.stayed(a, name, d, err)
				})
				return
			}
			m.write(name, d, a.Change.ID, func(rec *extform.Record, text string) error {
				return m.book.Switch(name, rec, text, disk.Switched(moving))
			}, func(err error) {
				if err != nil {
					fail(err) // the next try puts the data back first
					return
				}
				m.settle(name, func(err error) {
					if err != nil {
						fail(err)
						return
					}
					m.finish(a, name, d)
				})
			})
		})
	}
	m.book.StopService(name, func(err error) {
		if err != nil {
			m.stayed(a, name, d, err)
			return
		}
		m.book.Quiet(name, func(err error) {
			if err != nil {
				m.stayed(a, name, d, err)
				return
			}
			stopped()
		})
	})
}

// write puts the secrets of the change in force and has into write the record that it
// makes of the row.
func (m *Module) write(name string, d details, id string, into func(rec *extform.Record, text string) error, then func(error)) {
	_, now, _ := m.book.Now(name)
	rec, lay, text := now.Record, m.c.Layout(), ""
	if err := tables.FromChoices(d.After, &rec); err != nil {
		then(err)
		return
	}
	switch d.What {
	case updates:
		rec.Previous, rec.PreviousEnvironment = now.Version, now.Environment
		rec.Version = d.Version
	case goesBack:
		rec.Previous, rec.PreviousEnvironment = now.Version, now.Environment
		rec.Version = d.Version
	}
	rec.Environment = d.Environment
	dir := lay.ExtensionVersion(name, d.Version)
	if d.At.Kind == extform.FromFolder {
		dir = d.At.Address
	}
	m.files(func() error {
		b, err := os.ReadFile(filepath.Join(dir, manifest.File))
		if err != nil {
			return err
		}
		if text = string(b); digest(text) != d.Manifest {
			text = "" // edited since it was agreed to: nobody takes that up
		}
		return disk.PutInForce(lay, name, id, d.Secrets)
	}, func(err error) {
		if err == nil {
			err = into(&rec, text)
		}
		then(err)
	})
}

// updateEnded lets go of what waited for an update that is not made. One that was given up
// after it began leaves the version that the row has, with its data, and it runs again.
func (m *Module) updateEnded(r confirm.Record) {
	d, name := detailsOf(r), nameIn(r)
	defer m.tellEnd(name, "its update was ended")
	_, now, there := m.book.Now(name)
	if r.Progress == "" || !there {
		m.ended(r)
		return
	}
	m.files(func() error {
		switch {
		case d.Copy == "":
			return nil
		case now.Version == d.Version:
			return disk.SettleVersions(m.c.Layout(), name, now.Version)
		}
		return disk.UndoPlace(m.c.Layout(), name, d.Version, now.Version, d.Copy)
	}, func(err error) {
		if err != nil {
			m.c.Log().WarnErr("extensions.update", err, "what was placed of a version that is not taken up could not be deleted", "extension", name)
		}
		m.ended(r)
		m.settleOpen(name)
	})
}

// settleAgain is how long after a move could not be settled it is tried again.
const settleAgain = time.Minute

// settleOpen has an extension run again that no change goes on with, once its data is in
// its place.
func (m *Module) settleOpen(name string) {
	if m.busy[name] {
		return // the change that is under way does both
	}
	m.settle(name, func(err error) {
		if err != nil {
			m.c.Log().WarnErr("extensions.move", err, "the data of an extension could not be put in its place; it is tried again", "extension", name)
			m.c.At(m.c.Now().Add(settleAgain), core.Act, "extensions.settle_move", func() { m.settleOpen(name) })
			return
		}
		m.book.Changed(name)
	})
}

// settle puts the data of the extension in its place by the note of a move, and takes the
// note away. It is done by one at a time, and who asks meanwhile gets the same answer.
func (m *Module) settle(name string, then func(error)) {
	if waits, ok := m.settling[name]; ok {
		m.settling[name] = append(waits, then)
		return
	}
	_, now, ok := m.book.Now(name)
	if !ok || now.Moving == "" {
		then(nil)
		return
	}
	m.settling[name] = []func(error){then}
	answer := func(err error) {
		waits := m.settling[name]
		delete(m.settling, name)
		for _, w := range waits {
			w(err)
		}
	}
	aside := ""
	m.files(func() (err error) {
		aside, err = disk.EndMove(m.c.Layout(), name, now.Moving)
		return err
	}, func(err error) {
		if aside != "" {
			m.c.Log().Warn("extensions.move", "data_aside", "what a program of the extension wrote while its data was moved was put aside", "extension", name, "folder", aside)
		}
		if err == nil {
			err = m.book.Note(name, "")
		}
		answer(err)
	})
}

// finish ends an update whose version is switched.
func (m *Module) finish(a *change.Applying, name string, d details) {
	_, now, _ := m.book.Now(name)
	m.files(func() error {
		lay := m.c.Layout()
		if d.Older != "" && d.Older != now.Version && d.Older != now.Previous {
			disk.DropVersion(lay, name, d.Older)
		}
		if d.Copy != "" {
			return disk.SettleVersions(lay, name, now.Version)
		}
		return nil
	}, func(err error) {
		if err != nil { // only space is lost if something stays
			m.c.Log().WarnErr("extensions.update", err, "the code of a version before could not be deleted", "extension", name)
		}
		delete(m.busy, name)
		m.letGo(d)
		m.book.Changed(name)
		a.Done()
		m.tellEnd(name, "")
	})
}

func (m *Module) updated(r confirm.Record) string {
	d, name := detailsOf(r), nameIn(r)
	var s string
	switch d.What {
	case goesBack:
		s = fmt.Sprintf("%s went back from version %s to %s, with its data as it was", name, d.Was, d.Version)
	case updates:
		s = fmt.Sprintf("%s was updated from version %s to %s; 'nestbox extensions update %s --back' goes back", name, d.Was, d.Version, name)
		if d.NoBack > 0 {
			s = fmt.Sprintf("%s was updated from version %s to %s; there is no way back to %s", name, d.Was, d.Version, noBack(d.Was, d.NoBack))
		}
	case again:
		s = fmt.Sprintf("%s is up to date (version %s)", name, d.Version)
	default:
		s = fmt.Sprintf("%s runs in place from %s; a change there takes effect at once", name, m.home(d.At.Address))
	}
	if d.Setup && d.What != updates {
		s += fmt.Sprintf("; its environment was prepared with %s", d.Environment)
	}
	if after := (extform.Record{}); tables.FromChoices(d.After, &after) == nil && after.ServiceOff && slices.ContainsFunc(d.Rows, func(w row) bool {
		return w.Label == manifest.ServiceCapability.Row("service.on").Label
	}) {
		s = fmt.Sprintf("%s is updated to %s; its service is off", name, d.Version)
		if d.Off != "" {
			s += ": " + d.Off
		}
		s += fmt.Sprintf("; run 'nestbox extensions start %s' to turn it on", name)
	}
	return s + "."
}

// revertUpdate is the way back, while the version before is kept.
func (m *Module) revertUpdate(r confirm.Record) (json.RawMessage, error) {
	d, name := detailsOf(r), nameIn(r)
	no := func(format string, a ...any) error {
		return &api.Error{Code: "not_revertible", Exit: api.ExitError, Message: r.ID + " cannot be undone: " + fmt.Sprintf(format, a...)}
	}
	_, now, ok := m.book.Now(name)
	switch {
	case !ok:
		return nil, no("%s is no longer installed.", name)
	case d.What != updates && d.What != goesBack:
		return nil, no("it changed no version of %s. Run 'nestbox extensions set %s' to change what was chosen.", name, name)
	case d.NoBack > 0:
		return nil, no("there is no way back to version %s.", noBack(d.Was, d.NoBack))
	case now.Version != d.Version || now.Previous != d.Was:
		return nil, no("%s is at version %s now, and version %s is no longer the one kept beside it.", name, now.Version, d.Was)
	}
	return json.Marshal(extform.UpdateContent{Extension: name, Back: true})
}
