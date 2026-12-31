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
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/extform"
	"nestbox/internal/manifest"
)

// planSet says what a change of an extension's choices does.
func (m *Module) planSet(r change.PlanRequest) (change.Plan, error) {
	var c extform.SetContent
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
	ch := Chooser{Name: x.Name, M: x.Manifest, Home: m.c.Layout().Home, Folders: m.folders()}
	next, err := ch.Choose(now.Record, c.Choices)
	if err != nil {
		return change.Plan{}, refuse("%v", err)
	}
	if c.ServiceAlone {
		next = now.Record
		if err := ch.service(&next, c.Choices); err != nil {
			return change.Plan{}, refuse("%v", err)
		}
	}
	next.Unask(c.Unasked)
	y := x.With(x.Manifest, next)
	if why := ch.Missing(x.With(x.Manifest, ch.Kept(now.Record)), y); why != "" && r.RevertOf == "" {
		return change.Plan{}, refuse("%s", why)
	}
	for _, k := range c.Secrets {
		if s, ok := x.Manifest.Setting(k); !ok || !s.Secret {
			return change.Plan{}, refuse("%s has no secret setting %q", x.Name, k)
		}
	}
	text := manifestOf(x)
	d := details{From: now.Revision, Manifest: digest(text), Before: kept(open(now.Record, x.Manifest)), After: kept(open(next, x.Manifest)), Secrets: c.Secrets, Rows: rowsOf(x, y), Edited: text != now.Manifest && !c.ServiceAlone, Alone: c.ServiceAlone}
	if len(d.Rows)+len(c.Secrets)+len(c.Unasked) == 0 && c.From == 0 && !d.Edited {
		return change.Plan{}, refuse("nothing would change; everything is chosen for %s so already", x.Name)
	}
	notes := append(dropped(now.Record, x.Manifest), m.since(r.RevertOf, x, d.Rows)...)
	lines := make([]string, 0, len(d.Rows)+3)
	for _, w := range d.Rows {
		lines = append(lines, w.text())
	}
	for _, k := range c.Secrets {
		s, _ := x.Manifest.Setting(k)
		lines = append(lines, s.Ask+": a new value, not shown")
	}
	if d.Edited {
		lines = append(lines, "Taken up: its manifest, which was edited since it was last agreed to")
	}
	if !c.ServiceAlone {
		lines = append(append(lines, m.grants(now, x, y)...), notes...)
	}
	applies := "Applies at once"
	if m.book.ServiceRuns(x.Name) && !next.ServiceOff && x.Manifest.Service != nil && x.Manifest.Service.Channel == "" {
		applies += "; its background service is started again"
	}
	p := change.Plan{Target: "extension " + x.Name, What: what(x, d), Sentence: sentence(x, y, d), Lines: append(lines, applies+"."),
		Targets: target(x.Name), Content: c, NeedsConfirm: true, Details: d}
	if len(d.Rows) == 1 && len(c.Secrets) == 0 {
		p.Old, p.New = d.Rows[0].Old, d.Rows[0].New
	}
	return p, nil
}

// open is what is chosen in r without the settings that the manifest calls secret: one
// that was none before is still among them.
func open(r extform.Record, m *manifest.Manifest) extform.Record {
	r.Settings = maps.Clone(r.Settings)
	maps.DeleteFunc(r.Settings, func(key, _ string) bool { s, ok := m.Setting(key); return ok && s.Secret })
	return r
}

// rowsOf are the choices in which y differs from x, what Claude may do and what runs by
// itself before the settings: the summary names the first ones for sure.
func rowsOf(x, y *extform.Installed) []row {
	was, is := ChoiceRows(x), ChoiceRows(y)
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

// dropped are the choices of r that the manifest no longer asks for, which go.
func dropped(r extform.Record, m *manifest.Manifest) []string {
	var out []string
	left := extform.Carry(r, m)
	for _, key := range slices.Sorted(maps.Keys(r.Settings)) {
		if _, ok := left.Settings[key]; !ok {
			out = append(out, fmt.Sprintf("Dropped: the setting %q, which it no longer has", key))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.Allowed)) {
		if _, ok := left.Allowed[name]; ok {
			continue
		}
		why := "which it no longer has"
		if c, still := m.Command(name); still {
			why = "which is a " + c.Kind + " now"
		}
		out = append(out, fmt.Sprintf("Dropped: what was chosen for the action %q, %s", name, why))
	}
	if r.Fetch != nil && left.Fetch == nil {
		out = append(out, "Dropped: what was chosen for when it looks for messages, which it no longer does")
	}
	if r.Report != nil && left.Report == nil {
		out = append(out, "Dropped: what was chosen for its report, which it no longer asks for")
	}
	if r.Messages != nil && left.Messages == nil {
		out = append(out, "Dropped: what was chosen for its messages, which it no longer has")
	}
	return out
}

// grants are the permissions that y needs and nobody agreed to so far: its service and
// its report, where they are turned on, and what its folder gained since its manifest
// was last taken up.
func (m *Module) grants(now extform.Row, x, y *extform.Installed) []string {
	var out []string
	add := func(line string) {
		if line = "Permission: " + line; !slices.Contains(out, line) {
			out = append(out, line)
		}
	}
	service := manifest.ServiceCapability.Permission[0]
	if serves(y) && !serves(x) {
		add(service)
	}
	if fetches(y) && !fetches(x) {
		add(extform.FetchText(y.Record.Fetch.Every))
	}
	if reports(y) && !reports(x) {
		add(extform.ReportText(*y.Record.Report))
	}
	if codes := newEvents(now.Messages, y); len(codes) > 0 {
		add("Gets these events of nestbox, which it did not before: " + strings.Join(codes, ", "))
	}
	var before []string
	was := extform.AgreedTo(now.Record, now.Manifest, x.Manifest)
	if was != nil {
		before = extform.Permissions(was)
	} else if s := now.Messages; s != nil && x.Manifest.Messages != nil {
		before = extform.Permissions(&manifest.Manifest{Messages: &manifest.Messages{Send: x.Manifest.Messages.Send, Subscribe: s.Subscribe}, Inbox: s.Inbox})
	}
	for _, l := range extform.Permissions(x.Manifest) {
		// Of the service, the runs that look for messages and the report the choice above says it.
		if l != service && (x.Manifest.Fetch == nil || l != extform.FetchText(x.Manifest.Fetch.Timing.Every)) && (x.Manifest.Report == nil || l != extform.ReportText(x.Manifest.Report.Proposed())) && !slices.Contains(before, l) {
			add(l)
		}
	}
	for _, l := range extform.FreeNow(now.Record, was, x.Manifest) {
		add(l)
	}
	return out
}

func serves(x *extform.Installed) bool {
	return x.Manifest.Service != nil && !x.ServiceHeld() && !x.Record.ServiceOff
}

func reports(x *extform.Installed) bool { return x.Record.Report != nil && x.Record.Report.On }

func fetches(x *extform.Installed) bool { return x.Record.Fetch != nil && x.Record.Fetch.On }

// looksItself says it in a summary.
const looksItself = "it looks for messages by itself"

const moreEvents = "it gets more events of nestbox"

// newEvents are the events that x is given from then on and that nobody agreed to so far, was
// being what is kept of its messages.
func newEvents(was *extform.Sending, x *extform.Installed) []string {
	if x.Manifest.Messages == nil {
		return nil
	}
	on := x.Record.Sending().EventsFor(x.Manifest.Messages.Subscribe)
	return slices.DeleteFunc(extform.NewEvents(was, x.Manifest), func(c string) bool { return !on[c] })
}

// widened says in a few words each what y may do that x may not, for a summary that
// cannot name every choice.
func widened(x, y *extform.Installed) []string {
	var out []string
	more := func(a, b extform.Allowed) bool {
		return b.All && !a.All || !a.All && slices.ContainsFunc(b.Folders, func(f string) bool { return !slices.Contains(a.Folders, f) })
	}
	var acts []string
	for _, a := range x.Manifest.Actions() {
		if more(x.Record.Allowed[a.Name], y.Record.Allowed[a.Name]) {
			acts = append(acts, a.Brief)
		}
	}
	switch len(acts) {
	case 0:
	case 1:
		out = append(out, "Claude can "+acts[0]+" in more places")
	default:
		out = append(out, fmt.Sprintf("Claude can run %d actions in more places", len(acts)))
	}
	if fetches(y) && !fetches(x) {
		out = append(out, looksItself)
	}
	if reports(y) && !reports(x) {
		out = append(out, "it gets the report of this host")
	}
	if serves(y) && !serves(x) {
		out = append(out, "its background service runs")
	}
	a, b := x.Record.Sending(), y.Record.Sending()
	if more(extform.Allowed{Folders: a.Folders}, extform.Allowed{Folders: b.Folders}) {
		out = append(out, "it may send to more folders")
	}
	if a.Handling != b.Handling && b.Handling != extform.HandlingData {
		out = append(out, "Claude acts on its messages")
	}
	if more(a.From, b.From) {
		out = append(out, "more sessions may write to it")
	}
	if m := x.Manifest.Messages; m != nil {
		was := a.EventsFor(m.Subscribe)
		for code, on := range b.EventsFor(m.Subscribe) {
			if on && !was[code] {
				return append(out, moreEvents)
			}
		}
	}
	return out
}

// since says, of a revert, which choices are not as the change that it undoes left them,
// and which it cannot put back.
func (m *Module) since(of string, x *extform.Installed, rows []row) []string {
	r, ok := m.recordOf(of)
	if of == "" || !ok {
		return nil
	}
	d := detailsOf(r)
	var out []string
	rec := x.Record
	if tables.FromChoices(d.After, &rec) == nil {
		for _, left := range ChoiceRows(x.With(x.Manifest, rec)) {
			i := slices.IndexFunc(rows, func(w row) bool { return w.Label == left[0] })
			if i >= 0 && rows[i].Old != left[1] {
				out = append(out, fmt.Sprintf("Changed since: %s, which %s set to %s", left[0], of, left[1]))
			}
		}
	}
	if d.Edited {
		out = append(out, "Not undone: what was taken up of its manifest")
	}
	for _, k := range d.Secrets {
		out = append(out, fmt.Sprintf("Not undone: the secret setting %q, whose former value is not kept", k))
	}
	return out
}

func what(x *extform.Installed, d details) string {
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

// sentence is the summary: each choice with its values where that is short enough, else
// how many there are and what the extension may do then that it may not now.
func sentence(x, y *extform.Installed, d details) string {
	var whole []string
	for _, w := range d.Rows {
		whole = append(whole, fmt.Sprintf("%s, from %s to %s", w.Label, w.Old, w.New))
	}
	for _, k := range d.Secrets {
		s, _ := x.Manifest.Setting(k)
		whole = append(whole, s.Ask+", a new value")
	}
	edited := ""
	if d.Edited {
		edited = " Its edited manifest is taken up."
	}
	if len(whole) == 0 {
		return "Take " + x.Name + " up again as it is now, with its choices unchanged." + edited
	}
	if s := "Change " + x.Name + ": " + strings.Join(whole, "; ") + "."; utf8.RuneCountInString(s) <= sentenceMax {
		return s + edited
	}
	choices := "a choice"
	if len(whole) > 1 {
		choices = fmt.Sprintf("%d choices", len(whole))
	}
	return strings.Join(append([]string{"Change " + choices + " of " + x.Name}, widened(x, y)...), "; ") + "." + edited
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

func partly(name string) error {
	return fmt.Errorf("%s was changed meanwhile, so of this change only the secret settings are in force; ask for the rest again", name)
}

// unchanged says why the row of the extension is not the one the change was stated from; nil when
// it is.
func (m *Module) unchanged(name string, d details) error {
	if _, r, ok := m.book.Now(name); !ok || r.Revision != d.From {
		if len(d.Secrets) > 0 {
			return partly(name)
		}
		return meanwhile(name)
	}
	return nil
}

func (m *Module) applySet(a *change.Applying) {
	var c extform.SetContent
	_ = json.Unmarshal([]byte(a.Change.Content), &c)
	d, name, id, lay := detailsOf(a.Change), c.Extension, a.Change.ID, m.c.Layout()
	m.free(a, func() {
		x, now, ok := m.book.Now(name)
		if ok && x.Manifest != nil && a.Progress() != "" && now.Revision == d.From+1 && string(kept(open(now.Record, x.Manifest))) == string(kept(chosen(d.After))) {
			m.book.Changed(name) // it was written, and that not recorded
			a.Done()
			return
		}
		why, begun, text := m.stands(name, d), a.Progress() != "", ""
		if ok && !d.Alone {
			text = manifestOf(x)
		}
		if begun && len(d.Secrets) > 0 && ok && now.Revision == d.From && why != nil {
			// Its manifest was edited after the secrets were put in force: the choices
			// that go with them are written, and the edit is taken up by no one.
			why, text = nil, ""
		} else if begun && why != nil && len(d.Secrets) > 0 {
			why = partly(name)
		}
		if k := disk.NotGiven(lay, name, id, d.Secrets); why == nil && !begun && k != "" {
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
		m.files(func() error { return disk.PutInForce(lay, name, id, d.Secrets) }, func(err error) {
			if err == nil {
				if err = m.unchanged(name, d); err != nil {
					m.refuse(a, name, err)
					return
				}
				if len(d.Secrets) > 0 {
					m.book.SecretsGiven(name)
				}
				err = m.book.Write(name, &next, text)
			}
			if err != nil {
				a.Fail(err)
				return
			}
			m.book.Changed(name)
			a.Done()
		})
	})
}

func (m *Module) setOutcome(r confirm.Record) string {
	var c extform.SetContent
	_ = json.Unmarshal([]byte(r.Content), &c)
	return c.Extension + " was changed."
}

// revertSet is the change that puts back what was chosen before.
func (m *Module) revertSet(r confirm.Record) (json.RawMessage, error) {
	var c extform.SetContent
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
	back, unasked := extform.PutBack(chosen(d.Before), chosen(d.After), x.Manifest)
	back = m.listed(back)
	if back.Empty() && len(unasked) == 0 {
		if len(d.Secrets) > 0 {
			return nil, no("gave the secret setting %q of %s a new value, and the former one is not kept. Run 'nestbox extensions set %s' to give it another.",
				strings.Join(d.Secrets, `", "`), c.Extension, c.Extension)
		}
		return nil, no("changed no choice of %s, so there is nothing to undo.", c.Extension)
	}
	return json.Marshal(extform.SetContent{Extension: c.Extension, Choices: back, Unasked: unasked})
}

// listed is what a revert puts back without the folders that are no longer listed.
func (m *Module) listed(w extform.Wanted) extform.Wanted {
	listed := m.folders()
	keep := func(in []string) []string {
		return slices.DeleteFunc(append([]string{}, in...), func(f string) bool { return !slices.Contains(listed, f) })
	}
	for name, s := range w.Sessions {
		w.Sessions[name] = extform.Who{All: s.All, Folders: keep(s.Folders)}
	}
	if s := w.Messages; s != nil {
		if s.Folders != nil {
			some := keep(*s.Folders)
			s.Folders = &some
		}
		if s.Senders != nil {
			s.Senders = &extform.Who{All: s.Senders.All, Folders: keep(s.Senders.Folders)}
		}
	}
	return w
}
