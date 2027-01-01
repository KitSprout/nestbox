package changes

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"nestbox/internal/extform"
	"nestbox/internal/manifest"
)

// Chooser puts what is wanted into the record of an extension with the manifest M.
type Chooser struct {
	Name string
	M    *manifest.Manifest
	Home string
	// Folders are the short names of the listed folders, the entry among them.
	Folders []string
}

// Choose is rec with what is wanted; the error says, for whoever asked, what of it
// cannot be. A folder that is no longer listed goes from what was chosen before.
func (c Chooser) Choose(rec extform.Record, w extform.Wanted) (extform.Record, error) {
	rec = c.Kept(rec)
	for _, step := range []func(*extform.Record, extform.Wanted) error{c.settings, c.sessions, c.messages, c.service, c.health, c.fetch, c.report} {
		if err := step(&rec, w); err != nil {
			return rec, err
		}
	}
	return rec, nil
}

// Missing says what still needs a value that has no default: a setting that is no
// secret, or the folders that the extension sends to; "" for nothing. What was missing
// in before already, nil for nothing, is not named.
func (c Chooser) Missing(before, x *extform.Installed) string {
	for _, s := range c.M.Settings {
		had := true
		if before != nil {
			_, had = before.Value(s)
		}
		if _, ok := x.Value(s); !ok && had && !s.Optional && !s.Secret {
			return fmt.Sprintf("%s needs a value for the setting %q (%s)", c.Name, s.Key, s.Ask)
		}
	}
	if m := c.M.Messages; m != nil && m.Send != "" && len(x.Record.Sending().Folders) == 0 && (before == nil || len(before.Record.Sending().Folders) > 0) {
		return c.Name + " needs a folder that it may send messages to, in messages.folders"
	}
	return ""
}

// Kept is rec with a copy of its choices, without the folders that are no longer listed
// and without what the manifest no longer asks for: that is asked about anew where it
// comes back.
func (c Chooser) Kept(rec extform.Record) extform.Record {
	rec = extform.Carry(rec, c.M)
	keep := func(folders []string) []string {
		return slices.DeleteFunc(slices.Clone(folders), func(f string) bool { return !slices.Contains(c.Folders, f) })
	}
	allowed := map[string]extform.Allowed{}
	for name, a := range rec.Allowed {
		allowed[name] = extform.Allowed{All: a.All, Folders: keep(a.Folders)}
	}
	rec.Settings, rec.Allowed = maps.Clone(rec.Settings), allowed
	if rec.Settings == nil {
		rec.Settings = map[string]string{}
	}
	if rec.Messages != nil {
		s := *rec.Messages
		s.Folders, s.From.Folders = keep(s.Folders), keep(s.From.Folders)
		rec.Messages = &s
	}
	return rec
}

// none says that the extension has nothing of the kind that a part is for.
func (c Chooser) none(part, what string) error {
	return fmt.Errorf("%s has no %s, so its choices have no %s", c.Name, what, part)
}

func names(list []string) string {
	if len(list) == 0 {
		return "it has none"
	}
	return "it has " + strings.Join(list, ", ")
}

func (c Chooser) settings(rec *extform.Record, w extform.Wanted) error {
	for _, key := range slices.Sorted(maps.Keys(w.Settings)) {
		i := slices.IndexFunc(c.M.Settings, func(s manifest.Setting) bool { return s.Key == key })
		if i < 0 {
			var keys []string
			for _, s := range c.M.Settings {
				keys = append(keys, s.Key)
			}
			return fmt.Errorf("%s has no setting %q; %s", c.Name, key, names(keys))
		}
		s := c.M.Settings[i]
		if s.Secret {
			return &SecretError{c.Name, key}
		}
		text, given, err := settingText(s, w.Settings[key])
		if err == nil && given {
			err = s.Check(text)
		}
		if err == nil && given && s.Type == manifest.TypePath && !strings.HasPrefix(text, "/") && text != "~" && !strings.HasPrefix(text, "~/") {
			err = errors.New("a path begins with / or ~/")
		}
		if err != nil {
			return fmt.Errorf("the setting %q of %s: %v", key, c.Name, err)
		}
		if !given {
			delete(rec.Settings, key)
			continue
		}
		rec.Settings[key] = s.Full(text, c.Home, c.Home)
	}
	return nil
}

// SecretError refuses a secret setting in what is asked for.
type SecretError struct{ Name, Key string }

func (e *SecretError) Error() string {
	return fmt.Sprintf("the setting %q of %s is a secret, which is given at a terminal only: 'nestbox extensions set %s' asks for it", e.Key, e.Name, e.Name)
}

// settingText is a value as JSON has it in the form in which it is kept; given is false
// for null.
func settingText(s manifest.Setting, raw json.RawMessage) (text string, given bool, err error) {
	var v any
	in := json.NewDecoder(strings.NewReader(string(raw)))
	in.UseNumber()
	if err := in.Decode(&v); err != nil {
		return "", false, errors.New("its value does not read")
	}
	switch v := v.(type) {
	case nil:
		return "", false, nil
	case bool:
		if s.Type == manifest.TypeSwitch {
			return map[bool]string{true: manifest.On, false: manifest.Off}[v], true, nil
		}
	case json.Number:
		if s.Type == manifest.TypeNumber {
			return v.String(), true, nil
		}
	case string:
		if s.Type != manifest.TypeSwitch && s.Type != manifest.TypeNumber {
			return v, true, nil
		}
	}
	return "", false, errors.New("it takes " + cmp.Or(map[string]string{manifest.TypeSwitch: "true or false", manifest.TypeNumber: "a number"}[s.Type], "a text"))
}

// who checks which folders are named.
func (c Chooser) who(what string, w extform.Who) (extform.Allowed, error) {
	if w.All && len(w.Folders) > 0 {
		return extform.Allowed{}, fmt.Errorf("%s: give either all or folders", what)
	}
	if err := c.folders(what, w.Folders); err != nil || w.All {
		return extform.Allowed{All: w.All}, err
	}
	return extform.Allowed{Folders: slices.Compact(slices.Sorted(slices.Values(w.Folders)))}, nil
}

func (c Chooser) folders(what string, list []string) error {
	for _, f := range list {
		if !slices.Contains(c.Folders, f) {
			return fmt.Errorf("%s: nestbox lists no folder %q", what, f)
		}
	}
	return nil
}

func (c Chooser) sessions(rec *extform.Record, w extform.Wanted) error {
	for _, name := range slices.Sorted(maps.Keys(w.Sessions)) {
		var acts []string
		for _, a := range c.M.Actions() {
			acts = append(acts, a.Name)
		}
		if !slices.Contains(acts, name) {
			return fmt.Errorf("%s has no action %q; %s", c.Name, name, names(acts))
		}
		a, err := c.who(fmt.Sprintf("the action %q of %s", name, c.Name), w.Sessions[name])
		if err != nil {
			return err
		}
		rec.Allowed[name] = a
	}
	return nil
}

func (c Chooser) messages(rec *extform.Record, w extform.Wanted) error {
	want, m := w.Messages, c.M.Messages
	if want == nil {
		return nil
	}
	if m == nil {
		return c.none(extform.PartMessages, "messages")
	}
	s := rec.Sending()
	if rec.Messages == nil { // nobody was asked about them so far
		s.From = extform.TakesFrom(c.M)
	}
	s = s.Agreed(c.M)
	if (want.Folders != nil || want.Handling != "" || want.Task != "") && m.Send == "" {
		return fmt.Errorf("%s sends no messages of its own, so messages has no folders, handling or task", c.Name)
	}
	if want.Folders != nil {
		if err := c.folders("messages.folders of "+c.Name, *want.Folders); err != nil {
			return err
		}
		s.Folders = slices.Clone(*want.Folders)
	}
	switch want.Handling {
	case "":
		if want.Task != "" && s.Handling != extform.HandlingTask {
			return errors.New("messages.task goes with the handling task alone")
		}
	case extform.HandlingData, extform.HandlingRequest:
		if want.Task != "" {
			return errors.New("messages.task goes with the handling task alone")
		}
		s.Handling, s.Task = want.Handling, ""
	case extform.HandlingTask:
		s.Handling = extform.HandlingTask
	default:
		return fmt.Errorf("messages.handling is data, task or request, not %q", want.Handling)
	}
	if want.Task != "" {
		s.Task = want.Task
	}
	if s.Handling == extform.HandlingTask && strings.TrimSpace(s.Task) == "" {
		return errors.New("the handling task needs messages.task, the user's words on what to do with each message")
	}
	if want.Senders != nil {
		if !manifest.Takes(m.Subscribe, manifest.TakesMessage) {
			return fmt.Errorf("%s takes no messages of sessions, so messages has no senders", c.Name)
		}
		from, err := c.who("messages.senders of "+c.Name, *want.Senders)
		if err != nil {
			return err
		}
		s.From = from
	}
	codes := manifest.EventsOf(m.Subscribe)
	for _, code := range slices.Sorted(maps.Keys(want.Events)) {
		if !slices.Contains(codes, code) {
			return fmt.Errorf("%s takes no event %q, which messages.events names; %s", c.Name, code, names(codes))
		}
		s.Events[code] = want.Events[code]
	}
	rec.Messages = &s
	return nil
}

func (c Chooser) service(rec *extform.Record, w extform.Wanted) error {
	switch {
	case w.Service == nil:
	case c.M.Service == nil:
		return c.none(extform.PartService, "background service")
	default:
		rec.ServiceAsked, rec.ServiceOff = true, !w.Service.On
	}
	return nil
}

func (c Chooser) health(rec *extform.Record, w extform.Wanted) error {
	if w.Health == nil {
		return nil
	}
	if c.M.Health == nil {
		return c.none("health", "health check of its own")
	}
	every, err := extform.ParseHealthEvery(w.Health.Every)
	if err != nil {
		return fmt.Errorf("health.every of %s: %v", c.Name, err)
	}
	rec.HealthEvery = every
	return nil
}

func (c Chooser) fetch(rec *extform.Record, w extform.Wanted) error {
	if w.Fetch == nil {
		return nil
	}
	if c.M.Fetch == nil {
		return c.none(extform.PartFetch, "program that looks for messages")
	}
	now := c.M.Fetch.Proposed()
	if rec.Fetch != nil {
		now = *rec.Fetch
	}
	if w.Fetch.On != nil {
		now.On = *w.Fetch.On
	}
	if t := w.Fetch.Timing; t != nil {
		every, err := manifest.ParseInterval(t.Every)
		if err != nil {
			return fmt.Errorf("fetch.timing.every of %s: %v", c.Name, err)
		}
		now.Every = every
	}
	rec.Fetch = &now
	return nil
}

func (c Chooser) report(rec *extform.Record, w extform.Wanted) error {
	if w.Report == nil {
		return nil
	}
	if c.M.Report == nil {
		return c.none(extform.PartReport, "report")
	}
	now := c.M.Report.Proposed()
	if rec.Report != nil {
		now = *rec.Report
	}
	if w.Report.On != nil {
		now.On = *w.Report.On
	}
	if every := w.Report.Every; every != "" {
		chosen, err := manifest.ReportAt(now.On, every)
		if err == nil && !chosen.Live {
			_, err = manifest.ParseInterval(every)
		}
		if err != nil {
			return fmt.Errorf("report.every of %s: %v", c.Name, err)
		}
		now = chosen
	}
	rec.Report = &now
	return nil
}

// ChoiceRows are what is chosen for the extension as a label and a value each, as its
// menu names them; how its messages come in is not among them. A secret says only
// whether it has a value.
func ChoiceRows(x *extform.Installed) [][2]string {
	m := x.Manifest
	var rows [][2]string
	add := func(label, value string) { rows = append(rows, [2]string{label, value}) }
	for _, s := range m.Settings {
		v, ok := x.Value(s)
		add(s.Ask, extform.SettingShown(s, v, ok, x.Home()))
	}
	for _, a := range m.Actions() {
		add("Claude can "+a.Brief, extform.WhoShown(x.Record.Allowed[a.Name]))
	}
	const nobody = "not asked about"
	if m.Messages != nil {
		s, asked := x.Record.Sending(), x.Record.Messages != nil
		word := func(v string) string {
			if !asked {
				return nobody
			}
			return v
		}
		if m.Messages.Send != "" {
			to := "needs a folder"
			if len(s.Folders) > 0 {
				to = strings.Join(s.Folders, ", ")
			}
			add(manifest.MessagesCapability.Row("messages.folders").Label, word(to))
			add(manifest.MessagesCapability.Row("messages.handling").Label, word(extform.HandlingShown(s)))
		}
		if manifest.Takes(m.Messages.Subscribe, manifest.TakesMessage) {
			add(manifest.MessagesCapability.Row("messages.senders").Label, word(extform.WhoShown(s.From)))
		}
		if manifest.Takes(m.Messages.Subscribe, manifest.TakesEvent) {
			add(manifest.MessagesCapability.Row("messages.events").Label, word(s.EventsShown(m.Messages.Subscribe)))
		}
	}
	if m.Fetch != nil {
		v := nobody
		if x.Record.Fetch != nil {
			v = extform.FetchShown(*x.Record.Fetch)
		}
		add(manifest.FetchCapability.Row("fetch").Label, v)
	}
	if m.Report != nil {
		v := nobody
		if x.Record.Report != nil {
			v = extform.ReportShown(*x.Record.Report)
		}
		add(manifest.ReportCapability.Row("report").Label, v)
	}
	if m.Health != nil {
		add(manifest.HealthCapability.Row("health.every").Label, extform.HealthEveryShown(x.Record.HealthEvery))
	}
	if m.Service != nil {
		v := map[bool]string{false: "yes", true: "no"}[x.Record.ServiceOff]
		if x.ServiceHeld() {
			v = nobody
		}
		add(manifest.ServiceCapability.Row("service.on").Label, v)
	}
	return rows
}
