package changes

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"nestbox/internal/api"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/extension"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/manifest"
)

// planSet says what a change of an extension's choices does.
func (m *Module) planSet(r change.PlanRequest) (change.Plan, error) {
	var c extension.SetContent
	if err := json.Unmarshal(r.Content, &c); err != nil || c.Extension == "" {
		return change.Plan{}, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage,
			Message: "A change of an extension's choices needs extension, its installed name, and choices, in the form that nestbox extensions --json gives them."}
	}
	x, now, err := m.installed(c.Extension, c.From)
	if err != nil {
		return change.Plan{}, err
	}
	if x.Manifest == nil {
		return change.Plan{}, refuse("%s cannot be used: %s", x.Name, x.Unusable())
	}
	ch := extension.Chooser{Name: x.Name, M: x.Manifest, Home: m.c.Layout().Home, Folders: m.folders()}
	next, err := ch.Choose(now.Record, c.Choices)
	if err != nil {
		return change.Plan{}, refuse("%v", err)
	}
	next.Unask(c.Unasked)
	y := x.With(x.Manifest, next)
	if why := ch.Missing(y); why != "" && r.RevertOf == "" {
		return change.Plan{}, refuse("%s", why)
	}
	for _, k := range c.Secrets {
		if s, ok := x.Manifest.Setting(k); !ok || !s.Secret {
			return change.Plan{}, refuse("%s has no secret setting %q", x.Name, k)
		}
	}
	text := manifestOf(x)
	d := details{From: now.Revision, Manifest: digest(text), Before: kept(open(now.Record, x.Manifest)), After: kept(open(next, x.Manifest)), Secrets: c.Secrets, Rows: rowsOf(x, y)}
	if len(d.Rows)+len(c.Secrets)+len(c.Unasked) == 0 && c.From == 0 && text == now.Manifest {
		return change.Plan{}, refuse("nothing would change; everything is chosen for %s so already", x.Name)
	}
	notes := m.since(r.RevertOf, x, d.Rows)
	lines := make([]string, 0, len(d.Rows)+3)
	for _, w := range d.Rows {
		lines = append(lines, w.text())
	}
	for _, k := range c.Secrets {
		s, _ := x.Manifest.Setting(k)
		lines = append(lines, s.Ask+": a new value, not shown")
	}
	lines = append(append(lines, grants(x, y)...), notes...)
	applies := "Applies at once"
	if m.book.ServiceRuns(x.Name) && !next.ServiceOff {
		applies += "; its background service is started again"
	}
	p := change.Plan{Target: "extension " + x.Name, What: what(x, d), Sentence: sentence(x, d), Lines: append(lines, applies+"."),
		Targets: target(x.Name), Content: c, NeedsConfirm: true, Details: d}
	if len(d.Rows) == 1 && len(c.Secrets) == 0 {
		p.Old, p.New = d.Rows[0].Old, d.Rows[0].New
	}
	return p, nil
}

// open is what is chosen in r without the settings that the manifest calls secret: one
// that was none before is still among them.
func open(r extension.Record, m *manifest.Manifest) extension.Record {
	r.Settings = maps.Clone(r.Settings)
	maps.DeleteFunc(r.Settings, func(key, _ string) bool { s, ok := m.Setting(key); return ok && s.Secret })
	return r
}

// rowsOf are the choices in which y differs from x, what Claude may do and what runs by
// itself before the settings: the summary names the first ones for sure.
func rowsOf(x, y *extension.Installed) []row {
	was, is := x.ChoiceRows(), y.ChoiceRows()
	var settings, others []row
	for i := range is {
		if was[i][1] == is[i][1] {
			continue
		}
		w := row{is[i][0], was[i][1], is[i][1]}
		if i < len(x.Manifest.Settings) {
			settings = append(settings, w)
		} else {
			others = append(others, w)
		}
	}
	return append(others, settings...)
}

// grants are the permissions that y needs and x did not have: its service and its
// report, where they are turned on.
func grants(x, y *extension.Installed) []string {
	var out []string
	runs := func(x *extension.Installed) bool {
		return x.Manifest.Service != nil && !x.ServiceHeld() && !x.Record.ServiceOff
	}
	if runs(y) && !runs(x) {
		out = append(out, "Permission: "+manifest.ServiceCapability.Permission[0])
	}
	on := func(x *extension.Installed) bool { return x.Record.Report != nil && x.Record.Report.On }
	if on(y) && !on(x) {
		out = append(out, "Permission: "+extension.ReportText(*y.Record.Report))
	}
	return out
}

// since says, of a revert, which choices are not as the change that it undoes left them,
// and which it cannot put back.
func (m *Module) since(of string, x *extension.Installed, rows []row) []string {
	r, ok := m.recordOf(of)
	if of == "" || !ok {
		return nil
	}
	d := detailsOf(r)
	var out []string
	rec := x.Record
	if tables.FromChoices(d.After, &rec) == nil {
		for _, left := range x.With(x.Manifest, rec).ChoiceRows() {
			i := slices.IndexFunc(rows, func(w row) bool { return w.Label == left[0] })
			if i >= 0 && rows[i].Old != left[1] {
				out = append(out, fmt.Sprintf("Changed since: %s, which %s set to %s", left[0], of, left[1]))
			}
		}
	}
	for _, k := range d.Secrets {
		out = append(out, fmt.Sprintf("Not undone: the secret setting %q, whose former value is not kept", k))
	}
	return out
}

func what(x *extension.Installed, d details) string {
	var parts []string
	for _, w := range d.Rows {
		parts = append(parts, fmt.Sprintf("%s: %s -> %s", w.Label, w.Old, w.New))
	}
	for _, k := range d.Secrets {
		parts = append(parts, k+": a new value")
	}
	if len(parts) == 0 {
		return x.Name + ": taken up again with its choices as they are"
	}
	return x.Name + ": " + strings.Join(parts, "; ")
}

// sentenceMax is how long a summary may be to be read whole on a phone.
const sentenceMax = 120

func sentence(x *extension.Installed, d details) string {
	var whole, labels []string
	for _, w := range d.Rows {
		whole, labels = append(whole, fmt.Sprintf("%s, from %s to %s", w.Label, w.Old, w.New)), append(labels, w.Label)
	}
	for _, k := range d.Secrets {
		s, _ := x.Manifest.Setting(k)
		whole, labels = append(whole, s.Ask+", a new value"), append(labels, s.Ask)
	}
	if len(whole) == 0 {
		return "Take " + x.Name + " up again as it is now, with its choices unchanged."
	}
	if s := "Change " + x.Name + ": " + strings.Join(whole, "; ") + "."; utf8.RuneCountInString(s) <= sentenceMax {
		return s
	}
	head := fmt.Sprintf("Change %d choices of %s: ", len(labels), x.Name)
	if len(labels) == 1 {
		head = "Change a choice of " + x.Name + ": "
	}
	for n := len(labels); n > 0; n-- {
		s := head + strings.Join(labels[:n], ", ")
		if n < len(labels) {
			s += fmt.Sprintf(" and %d more", len(labels)-n)
		}
		if utf8.RuneCountInString(s) < sentenceMax {
			return s + "."
		}
	}
	return strings.TrimSuffix(head, ": ") + "."
}

// The markers of how far the apply of a change has come.
const (
	stepSecrets = "began to write"                 // the secrets typed are put in force, and then what was chosen
	stepStop    = "stopped its background service" // of one that is removed
	stepRemove  = "took it off the list"           // its row goes, and then its files
)

// stands says why the extension is not the one that the change was stated for; nil when
// it is.
func (m *Module) stands(name string, d details) error {
	x, r, ok := m.book.Now(name)
	if !ok || r.Revision != d.From || d.Manifest != "" && digest(manifestOf(x)) != d.Manifest {
		return meanwhile(name)
	}
	return nil
}

// unchanged says why the row of the extension is not that of the revision from; nil when
// it is.
func (m *Module) unchanged(name string, from int64) error {
	if _, r, ok := m.book.Now(name); !ok || r.Revision != from {
		return meanwhile(name)
	}
	return nil
}

func (m *Module) applySet(a *change.Applying) {
	var c extension.SetContent
	_ = json.Unmarshal([]byte(a.Change.Content), &c)
	d, name, id, lay := detailsOf(a.Change), c.Extension, a.Change.ID, m.c.Layout()
	m.free(a, name, func() {
		x, now, ok := m.book.Now(name)
		if ok && x.Manifest != nil && a.Progress() != "" && now.Revision == d.From+1 && string(kept(open(now.Record, x.Manifest))) == string(kept(chosen(d.After))) {
			a.Done() // it was written, and that not recorded
			m.book.Changed(name)
			return
		}
		why := m.stands(name, d)
		if a.Progress() != "" && ok && now.Revision == d.From { // a manifest that was edited since its secrets were put in force
			why = nil
		}
		if k := extension.NotGiven(lay, name, id, d.Secrets); why == nil && a.Progress() == "" && k != "" {
			why = fmt.Errorf("the value typed for the secret setting %q is not there, so nothing was changed; run 'nestbox extensions set %s' again", k, name)
		}
		next := now.Record
		if why == nil {
			why = tables.FromChoices(d.After, &next)
		}
		if why != nil {
			m.refuse(a, name, why)
			return
		}
		a.Step(stepSecrets)
		text := manifestOf(x)
		if next.Messages != nil && now.Messages != nil {
			next.Messages.Credential = now.Messages.Credential
		}
		m.files(name, func() error {
			if err := extension.PutInForce(lay, name, id); err != nil {
				return err
			}
			if s := next.Messages; s != nil && !s.Holds(extension.Credential(lay, name)) {
				hash, err := extension.IssueCredential(lay, name)
				s.Credential = hash
				return err
			}
			return nil
		}, func(err error) {
			if err == nil {
				if err = m.unchanged(name, d.From); err != nil {
					m.refuse(a, name, err)
					return
				}
				err = m.book.Write(name, &next, text)
			}
			if err != nil {
				a.Fail(err)
				return
			}
			a.Done()
			m.book.Changed(name)
		})
	})
}

func (m *Module) setOutcome(r confirm.Record) string {
	var c extension.SetContent
	_ = json.Unmarshal([]byte(r.Content), &c)
	return c.Extension + " was changed."
}

// revertSet is the change that puts back what was chosen before.
func (m *Module) revertSet(r confirm.Record) (json.RawMessage, error) {
	var c extension.SetContent
	_ = json.Unmarshal([]byte(r.Content), &c)
	no := func(format string, a ...any) error {
		return &api.Error{Code: "not_revertible", Exit: api.ExitError, Message: r.ID + " " + fmt.Sprintf(format, a...)}
	}
	x, _, ok := m.book.Now(c.Extension)
	switch {
	case !ok:
		return nil, no("cannot be undone: %s is no longer installed.", c.Extension)
	case x.Manifest == nil:
		return nil, no("cannot be undone now: %s cannot be used: %s.", c.Extension, strings.TrimSuffix(x.Unusable(), "."))
	}
	d := detailsOf(r)
	back, unasked := extension.PutBack(chosen(d.Before), chosen(d.After), x.Manifest)
	back = m.listed(back)
	if back.Empty() && len(unasked) == 0 {
		if len(d.Secrets) > 0 {
			return nil, no("gave the secret setting %q of %s a new value, and the former one is not kept. Run 'nestbox extensions set %s' to give it another.",
				strings.Join(d.Secrets, `", "`), c.Extension, c.Extension)
		}
		return nil, no("changed no choice of %s, so there is nothing to undo.", c.Extension)
	}
	return json.Marshal(extension.SetContent{Extension: c.Extension, Choices: back, Unasked: unasked})
}

// listed is what a revert puts back without the folders that are no longer listed.
func (m *Module) listed(w extension.Wanted) extension.Wanted {
	listed := m.folders()
	keep := func(in []string) []string {
		return slices.DeleteFunc(append([]string{}, in...), func(f string) bool { return !slices.Contains(listed, f) })
	}
	for name, s := range w.Sessions {
		w.Sessions[name] = extension.Who{All: s.All, Folders: keep(s.Folders)}
	}
	if s := w.Messages; s != nil {
		if s.Folders != nil {
			some := keep(*s.Folders)
			s.Folders = &some
		}
		if s.Senders != nil {
			s.Senders = &extension.Who{All: s.Senders.All, Folders: keep(s.Senders.Folders)}
		}
	}
	return w
}
