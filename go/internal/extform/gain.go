package extform

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/manifest"
)

// Everywhere lets Claude run an action in every conversation; what adding gives.
var Everywhere = Allowed{All: true}

// Defaults is what is chosen for an extension with the manifest m that is added
// without choosing anything. A setting's default counts by itself; only a relative path
// is kept, which starts at the folder dir that it was added from.
func Defaults(m *manifest.Manifest, home, dir string) Record {
	r := Record{Settings: map[string]string{}, Allowed: map[string]Allowed{}, ServiceAsked: m.Service != nil,
		ServiceOff: m.Service != nil && m.Service.OffAtFirst}
	for _, s := range m.Settings {
		if s.Default != nil && s.Type == manifest.TypePath && !filepath.IsAbs(*s.Default) && !strings.HasPrefix(*s.Default, "~") {
			r.Settings[s.Key] = s.Full(*s.Default, home, dir)
		}
	}
	for _, a := range m.Actions() {
		r.Allowed[a.Name] = Everywhere
	}
	if m.Messages != nil {
		s := Sending{Handling: HandlingData, From: TakesFrom(m)}.Agreed(m)
		r.Messages = &s
	}
	if m.Fetch != nil {
		c := m.Fetch.Proposed()
		r.Fetch = &c
	}
	if m.Report != nil {
		c := m.Report.Proposed()
		r.Report = &c
	}
	return r
}

// Gained is what an installed extension gets with the manifest of another version: what
// was chosen carried over, with each new part as adding gives it.
type Gained struct {
	Record Record
	// Labels are the rows of the choices that are new.
	Labels []string
	// Permissions are the lines of what it may do from then on and could not before.
	Permissions []string
	// Service says that it brings a background service.
	Service bool
}

// Gain is what the manifest m brings the installed extension x, was being the one that
// the user agreed to last, nil when that does not read.
func Gain(x *Installed, was, m *manifest.Manifest) Gained {
	g := Gained{Record: Carry(x.Record, m)}
	r := &g.Record
	label := func(c decl.ExtensionCapability, writes string) { g.Labels = append(g.Labels, c.Row(writes).Label) }
	for _, a := range m.Actions() {
		if _, known := r.Allowed[a.Name]; !known {
			r.Allowed[a.Name] = Everywhere
			g.Labels = append(g.Labels, "Claude can "+a.Brief)
		}
	}
	if m.Messages != nil {
		s, gains := GainMessages(r.Messages, m)
		if gains {
			if m.Messages.Send != "" && (r.Messages == nil || len(s.Folders) == 0) {
				label(manifest.MessagesCapability, "messages.folders")
				label(manifest.MessagesCapability, "messages.handling")
			}
			takes := manifest.Takes(m.Messages.Subscribe, manifest.TakesMessage)
			if takes && (r.Messages == nil || !manifest.Takes(r.Messages.Subscribe, manifest.TakesMessage)) {
				label(manifest.MessagesCapability, "messages.senders")
			}
			if len(NewEvents(r.Messages, m)) > 0 {
				label(manifest.MessagesCapability, "messages.events")
			}
		}
		r.Messages = &s
	}
	if m.Fetch != nil && r.Fetch == nil {
		c := m.Fetch.Proposed()
		r.Fetch = &c
		label(manifest.FetchCapability, "fetch")
	}
	if m.Report != nil && r.Report == nil {
		c := m.Report.Proposed()
		r.Report = &c
		label(manifest.ReportCapability, "report")
	}
	if m.Health != nil && (was == nil || was.Health == nil) {
		label(manifest.HealthCapability, "health.every")
	}
	if g.Service = m.Service != nil && !r.ServiceAsked; g.Service {
		r.ServiceAsked, r.ServiceOff = true, m.Service.OffAtFirst
		label(manifest.ServiceCapability, "service.on")
	}
	y := x.With(m, *r)
	for _, s := range m.Settings {
		if _, ok := y.Value(s); !ok && !s.Optional {
			g.Labels = append(g.Labels, s.Ask)
		}
	}
	before := []string{}
	if was != nil {
		before = Permissions(was)
	}
	for _, l := range Permissions(m) {
		if m.Fetch != nil && was != nil && was.Fetch != nil && l == FetchText(m.Fetch.Timing.Every) {
			continue // another interval is proposed, and the user's counts
		}
		if !slices.Contains(before, l) {
			g.Permissions = append(g.Permissions, l)
		}
	}
	g.Permissions = append(g.Permissions, FreeNow(x.Record, was, m)...)
	return g
}

// FreeNow has a line for each command that the user alone ran, or let Claude run, and that
// Claude can run everywhere by the manifest m, since it is a query there. r is what was
// chosen, was the manifest that the user agreed to last, nil when that does not read.
func FreeNow(r Record, was, m *manifest.Manifest) []string {
	var out []string
	for _, c := range m.Commands {
		if c.Kind != manifest.Query || c.Disabled != "" {
			continue
		}
		_, yours := r.Allowed[c.Name]
		if was != nil && !yours {
			before, had := was.Command(c.Name)
			yours = had && before.Kind != manifest.Query
		}
		if yours {
			out = append(out, fmt.Sprintf("Claude can run %q in every conversation; until now it was yours to allow", c.Name))
		}
	}
	return out
}

// GainMessages is what the user chose for an extension's messages, old, nil when it
// had none, carried over to the manifest m, and whether m sends or takes what it did
// not before.
func GainMessages(old *Sending, m *manifest.Manifest) (s Sending, gains bool) {
	now := m.Messages.Subscribe
	if old == nil {
		return Sending{Handling: HandlingData, From: TakesFrom(m)}.Agreed(m), true
	}
	s = old.Under(m.Messages)
	for _, t := range now {
		gains = gains || !manifest.Takes(old.Subscribe, t.Kind)
	}
	gains = gains || len(NewEvents(old, m)) > 0
	if manifest.Takes(now, manifest.TakesMessage) && !manifest.Takes(old.Subscribe, manifest.TakesMessage) {
		s.From = TakesFrom(m)
	}
	s = s.Agreed(m)
	gains = gains || m.Inbox != nil && old.Inbox == nil
	return s, gains || m.Messages.Send != "" && len(old.Folders) == 0
}

// NewEvents are the event codes that m takes and was not among what was agreed to in old,
// nil when it had no messages.
func NewEvents(old *Sending, m *manifest.Manifest) []string {
	var had []string
	if old != nil {
		had = manifest.EventsOf(old.Subscribe)
	}
	return slices.DeleteFunc(manifest.EventsOf(m.Messages.Subscribe), func(c string) bool { return slices.Contains(had, c) })
}

// Carry is rec for the manifest m of another version: a setting m no
// longer has is dropped, and so are the tick of a command that is gone or no
// longer an action and what was chosen for messages, the runs that look for them or a
// report m does not have.
func Carry(rec Record, m *manifest.Manifest) Record {
	settings, allowed := map[string]string{}, map[string]Allowed{}
	for _, s := range m.Settings {
		if v, ok := rec.Settings[s.Key]; ok {
			settings[s.Key] = v
		}
	}
	for _, c := range m.Commands {
		if a, ok := rec.Allowed[c.Name]; ok && c.Kind == manifest.Action {
			allowed[c.Name] = a
		}
	}
	rec.Settings, rec.Allowed = settings, allowed
	switch {
	case m.Messages == nil:
		rec.Messages = nil
	case rec.Messages != nil:
		s := rec.Messages.Under(m.Messages)
		rec.Messages = &s
	}
	if m.Fetch == nil {
		rec.Fetch = nil
	}
	if m.Report == nil {
		rec.Report = nil
	}
	if m.Service == nil { // one that a later version brings is asked about
		rec.ServiceOff, rec.ServiceAsked = false, false
	}
	return rec
}

// AgreedTo is the manifest that the user agreed to last, whose text is kept with the record r,
// to hold m, that of another version, against; nil where it does not read. Of one that is
// written for an interface which is served no more it is what can be held against m.
func AgreedTo(r Record, text string, m *manifest.Manifest) *manifest.Manifest {
	if was, err := manifest.Parse([]byte(text), ""); err == nil {
		return was
	}
	former := manifest.Former(text)
	if former == nil {
		return nil
	}
	was := Agreed(r, m)
	was.Commands = former.Commands
	if was.Messages != nil && former.Messages != nil && (former.Messages.Send != "" || len(r.Messages.Folders) == 0) {
		was.Messages.Send = former.Messages.Send
	}
	return was
}

// Agreed are the capabilities that the record says the user agreed to, as the manifest m of a
// later version would word them.
func Agreed(r Record, m *manifest.Manifest) *manifest.Manifest {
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
