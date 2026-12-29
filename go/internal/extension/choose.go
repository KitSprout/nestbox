package extension

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// What the user chooses for an extension is one object (Choices). What is asked for is
// that object or the parts of it that are meant: at a terminal those that the menu
// changed, in the entry those that the session names.

// Wanted are the parts of the choices that a change is to set. One that is left out
// stays as it is.
type Wanted struct {
	Settings map[string]json.RawMessage `json:"settings,omitempty" doc:"by the key of each setting, its value; null takes it out, so that its default counts" is:"an object by key; a secret setting is given at a terminal only"`
	Sessions map[string]Who             `json:"sessions,omitempty" doc:"by the name of each action, which folders' sessions Claude may run it in" is:"an object by action, each {all, folders}; neither is nowhere"`
	Messages *WantedMessages            `json:"messages,omitempty" doc:"what is done with its messages"`
	Service  *ServiceChoice             `json:"service,omitempty" doc:"whether its background service runs"`
	Health   *EveryChoice               `json:"health,omitempty" doc:"when its health check runs"`
	Report   *WantedReport              `json:"report,omitempty" doc:"whether it is given the report of this host, and how often"`
}

// WantedMessages are what is to change of an extension's messages.
type WantedMessages struct {
	Folders  *[]string `json:"folders,omitempty" doc:"the folders it may send to" is:"short names, entry for the entry"`
	Handling string    `json:"handling,omitempty" doc:"how a session takes what it sends" is:"data, task or request"`
	Task     string    `json:"task,omitempty" doc:"the user's words on what to do with each message" is:"with the handling task"`
	Senders  *Who      `json:"senders,omitempty" doc:"which folders' sessions may send it messages"`
}

// WantedReport is what is to change of when an extension is given the report.
type WantedReport struct {
	On    *bool  `json:"on,omitempty" doc:"whether it is given the report"`
	Every string `json:"every,omitempty" doc:"how often" is:"live, or an interval such as 1h"`
}

// Empty says that nothing is asked for.
func (w Wanted) Empty() bool {
	return len(w.Settings)+len(w.Sessions) == 0 && w.Messages == nil && w.Service == nil && w.Health == nil && w.Report == nil
}

// The capabilities whose choices can be taken back to where nobody was asked about them.
const (
	partMessages = "messages"
	partService  = "service"
	partReport   = "report"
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
func (c Chooser) Choose(rec Record, w Wanted) (Record, error) {
	rec = c.Kept(rec)
	for _, step := range []func(*Record, Wanted) error{c.settings, c.sessions, c.messages, c.service, c.health, c.report} {
		if err := step(&rec, w); err != nil {
			return rec, err
		}
	}
	return rec, nil
}

// Missing says what still needs a value that has no default: a setting that is no
// secret, or the folders that the extension sends to; "" for nothing. What was missing
// in before already, nil for nothing, is not named.
func (c Chooser) Missing(before, x *Installed) string {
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
func (c Chooser) Kept(rec Record) Record {
	rec = Carry(rec, c.M)
	keep := func(folders []string) []string {
		return slices.DeleteFunc(slices.Clone(folders), func(f string) bool { return !slices.Contains(c.Folders, f) })
	}
	allowed := map[string]Allowed{}
	for name, a := range rec.Allowed {
		allowed[name] = Allowed{All: a.All, Folders: keep(a.Folders)}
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

func (c Chooser) settings(rec *Record, w Wanted) error {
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

// settingJSON is a value as it is kept in the form that settingText reads.
func settingJSON(s manifest.Setting, text string) json.RawMessage {
	var v any = text
	switch {
	case s.Type == manifest.TypeSwitch:
		v = text == manifest.On
	case s.Type == manifest.TypeNumber:
		if f, err := strconv.ParseFloat(text, 64); err == nil && !json.Valid([]byte(text)) {
			v = f // written as 007
		} else if err == nil {
			v = json.Number(text)
		}
	}
	b, _ := json.Marshal(v)
	return b
}

// who checks which folders are named.
func (c Chooser) who(what string, w Who) (Allowed, error) {
	if w.All && len(w.Folders) > 0 {
		return Allowed{}, fmt.Errorf("%s: give either all or folders", what)
	}
	if err := c.folders(what, w.Folders); err != nil || w.All {
		return Allowed{All: w.All}, err
	}
	return Allowed{Folders: slices.Compact(slices.Sorted(slices.Values(w.Folders)))}, nil
}

func (c Chooser) folders(what string, list []string) error {
	for _, f := range list {
		if !slices.Contains(c.Folders, f) {
			return fmt.Errorf("%s: nestbox lists no folder %q", what, f)
		}
	}
	return nil
}

func (c Chooser) sessions(rec *Record, w Wanted) error {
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

func (c Chooser) messages(rec *Record, w Wanted) error {
	want, m := w.Messages, c.M.Messages
	if want == nil {
		return nil
	}
	if m == nil {
		return c.none(partMessages, "messages")
	}
	s := rec.Sending()
	if rec.Messages == nil { // nobody was asked about them so far
		s.From = TakesFrom(c.M)
	}
	s.Subscribe, s.Inbox = m.Subscribe, c.M.Inbox
	if (want.Folders != nil || want.Handling != "" || want.Task != "") && m.Send == "" {
		return fmt.Errorf("%s sends no messages of its own, so messages has senders alone", c.Name)
	}
	if want.Folders != nil {
		if err := c.folders("messages.folders of "+c.Name, *want.Folders); err != nil {
			return err
		}
		s.Folders = slices.Clone(*want.Folders)
	}
	switch want.Handling {
	case "":
		if want.Task != "" && s.Handling != HandlingTask {
			return errors.New("messages.task goes with the handling task alone")
		}
	case HandlingData, HandlingRequest:
		if want.Task != "" {
			return errors.New("messages.task goes with the handling task alone")
		}
		s.Handling, s.Task = want.Handling, ""
	case HandlingTask:
		s.Handling = HandlingTask
	default:
		return fmt.Errorf("messages.handling is data, task or request, not %q", want.Handling)
	}
	if want.Task != "" {
		s.Task = want.Task
	}
	if s.Handling == HandlingTask && strings.TrimSpace(s.Task) == "" {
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
	rec.Messages = &s
	return nil
}

func (c Chooser) service(rec *Record, w Wanted) error {
	switch {
	case w.Service == nil:
	case c.M.Service == nil:
		return c.none(partService, "background service")
	default:
		rec.ServiceAsked, rec.ServiceOff = true, !w.Service.On
	}
	return nil
}

func (c Chooser) health(rec *Record, w Wanted) error {
	if w.Health == nil {
		return nil
	}
	if c.M.Health == nil {
		return c.none("health", "health check of its own")
	}
	every, err := ParseHealthEvery(w.Health.Every)
	if err != nil {
		return fmt.Errorf("health.every of %s: %v", c.Name, err)
	}
	rec.HealthEvery = every
	return nil
}

func (c Chooser) report(rec *Record, w Wanted) error {
	if w.Report == nil {
		return nil
	}
	if c.M.Report == nil {
		return c.none(partReport, "report")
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

// TakesFrom is who may send an extension messages when nothing was chosen: the sessions
// of every folder, where it takes messages.
func TakesFrom(m *manifest.Manifest) Allowed {
	return Allowed{All: manifest.Takes(m.Messages.Subscribe, manifest.TakesMessage)}
}

func sameWho(a, b Allowed) bool {
	return a.All == b.All && (a.All || slices.Equal(slices.Sorted(slices.Values(a.Folders)), slices.Sorted(slices.Values(b.Folders))))
}

// Between are the parts in which what to chooses differs from how x is now, as a menu
// gives it: with each setting that has a value. A secret one is not looked at.
func Between(x *Installed, to Record) Wanted {
	w := Wanted{}
	m := x.Manifest
	for _, s := range m.Settings {
		if s.Secret {
			continue
		}
		was, had := x.Value(s)
		is, has := to.Settings[s.Key]
		if given, there := x.Record.Settings[s.Key]; had == has && was == is && (!there || given == was) {
			continue
		}
		w.set(s, is, has)
	}
	w.others(x.Record, to, m)
	return w
}

func (w *Wanted) set(s manifest.Setting, value string, given bool) {
	if w.Settings == nil {
		w.Settings = map[string]json.RawMessage{}
	}
	w.Settings[s.Key] = json.RawMessage("null")
	if given {
		w.Settings[s.Key] = settingJSON(s, value)
	}
}

// others are the parts beside the settings in which to differs from the record from.
func (w *Wanted) others(from, to Record, m *manifest.Manifest) {
	for _, a := range m.Actions() {
		if !sameWho(from.Allowed[a.Name], to.Allowed[a.Name]) {
			if w.Sessions == nil {
				w.Sessions = map[string]Who{}
			}
			w.Sessions[a.Name] = to.Allowed[a.Name].who()
		}
	}
	if m.Messages != nil && to.Messages != nil {
		had, now, some := from.Sending(), to.Sending(), WantedMessages{}
		anew := from.Messages == nil
		if m.Messages.Send != "" {
			if anew || !slices.Equal(had.Folders, now.Folders) {
				folders := append([]string{}, now.Folders...)
				some.Folders = &folders
			}
			if anew || had.Handling != now.Handling || had.Task != now.Task {
				some.Handling, some.Task = now.Handling, now.Task
			}
		}
		if manifest.Takes(m.Messages.Subscribe, manifest.TakesMessage) && (anew || !sameWho(had.From, now.From)) {
			from := now.From.who()
			some.Senders = &from
		}
		if anew || some != (WantedMessages{}) {
			w.Messages = &some
		}
	}
	if m.Service != nil && to.ServiceAsked && (!from.ServiceAsked || from.ServiceOff != to.ServiceOff) {
		w.Service = &ServiceChoice{On: !to.ServiceOff}
	}
	if m.Health != nil && from.HealthEvery != to.HealthEvery {
		w.Health = &EveryChoice{Every: HealthEveryText(to.HealthEvery)}
	}
	if m.Report != nil && to.Report != nil && (from.Report == nil || *from.Report != *to.Report) {
		on := to.Report.On
		w.Report = &WantedReport{On: &on, Every: to.Report.EveryText()}
	}
}

// PutBack are the parts that put what was chosen in was back in the place of what a change
// made of it, is, and unasked the capabilities about which nobody had been asked then.
func PutBack(was, is Record, m *manifest.Manifest) (w Wanted, unasked []string) {
	for _, s := range m.Settings {
		old, had := was.Settings[s.Key]
		now, has := is.Settings[s.Key]
		if !s.Secret && (had != has || old != now) {
			w.set(s, old, had)
		}
	}
	w.others(is, was, m)
	if m.Messages != nil && was.Messages == nil && is.Messages != nil {
		unasked = append(unasked, partMessages)
	}
	if m.Service != nil && !was.ServiceAsked && is.ServiceAsked {
		unasked = append(unasked, partService)
	}
	if m.Report != nil && was.Report == nil && is.Report != nil {
		unasked = append(unasked, partReport)
	}
	return w, unasked
}

// Unask takes from the record that anybody was asked about these capabilities.
func (r *Record) Unask(parts []string) {
	for _, p := range parts {
		switch p {
		case partMessages:
			r.Messages = nil
		case partService:
			r.ServiceAsked, r.ServiceOff = false, false
		case partReport:
			r.Report = nil
		}
	}
}

// ChoiceRows are what is chosen for the extension as a label and a value each, as its
// menu names them; how its messages come in is not among them. A secret says only
// whether it has a value.
func (x *Installed) ChoiceRows() [][2]string {
	m := x.Manifest
	var rows [][2]string
	add := func(label, value string) { rows = append(rows, [2]string{label, value}) }
	for _, s := range m.Settings {
		v, ok := x.Value(s)
		add(s.Ask, SettingShown(s, v, ok, x.lay.Home))
	}
	for _, a := range m.Actions() {
		add("Claude can "+a.Brief, WhoShown(x.Record.Allowed[a.Name]))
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
			add(manifest.MessagesCapability.Row("messages.handling").Label, word(HandlingShown(s)))
		}
		if manifest.Takes(m.Messages.Subscribe, manifest.TakesMessage) {
			add(manifest.MessagesCapability.Row("messages.senders").Label, word(WhoShown(s.From)))
		}
	}
	if m.Report != nil {
		v := nobody
		if x.Record.Report != nil {
			v = ReportShown(*x.Record.Report)
		}
		add(manifest.ReportCapability.Row("report").Label, v)
	}
	if m.Health != nil {
		add(manifest.HealthCapability.Row("health.every").Label, HealthEveryShown(x.Record.HealthEvery))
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

// SettingShown is a setting's value as a menu and a statement show it, ok false for
// none.
func SettingShown(s manifest.Setting, v string, ok bool, home string) string {
	switch {
	case !ok && s.Optional:
		return "none"
	case !ok:
		return "needs a value"
	case s.Secret:
		return "set, not shown"
	case s.Type == manifest.TypeSwitch && v == manifest.On:
		return "yes"
	case s.Type == manifest.TypeSwitch:
		return "no"
	}
	return textfmt.HomePath(v, home)
}

// WhoShown is which folders' sessions may do something.
func WhoShown(a Allowed) string {
	switch {
	case a.All:
		return "yes"
	case len(a.Folders) > 0:
		return "only in " + strings.Join(a.Folders, ", ")
	}
	return "no"
}

// HandlingShown is how a session takes what the extension sends.
func HandlingShown(s Sending) string {
	switch s.Handling {
	case HandlingTask:
		return "handled as: " + s.Task
	case HandlingRequest:
		return "requests"
	}
	return "information only"
}

// ReportShown is when an extension is given the report.
func ReportShown(c manifest.ReportChoice) string {
	switch {
	case c.On && c.Live:
		return "live, with each usage reading"
	case c.On:
		return "every " + textfmt.Span(c.Every)
	}
	return "no"
}

// ReportText says what an extension that is given the report of the host gets, all of
// it: what the user agrees to.
func ReportText(c manifest.ReportChoice) string {
	often := "every " + textfmt.Span(c.Every)
	if c.Live {
		often = "with each reading of the usage (`usage.interval`), at least every " + textfmt.Span(manifest.LiveAtLeast) + ","
	}
	return strings.ReplaceAll(manifest.ReportCapability.Permission[0], "{every}", often)
}
