// Package extask asks a person at a terminal what an extension needs to
// know, its settings and what Claude may run, in one menu; and asks a yes
// or no.
package extask

import (
	"cmp"
	"io"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/menu"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// Answers are what the user gave for an extension.
type Answers struct {
	Settings map[string]string
	Allowed  map[string]extension.Allowed
	// Sending is what was chosen for its messages, without the credential;
	// nil when it has none. Delivery is how they come into the sessions
	// of the folders it sends to, a way of folder.deliver's items; Every, with
	// scheduled, how long they gather, "" for a timing written by hand.
	Sending  *extension.Sending
	Delivery string
	Every    string
	// Rechosen: the user changed Delivery or Every in the menu; else the
	// items the folders have stay as they are.
	Rechosen bool
	// Report is what was chosen for the report of the host, its beginning
	// left out; nil when the extension asks for none.
	Report *manifest.ReportChoice
	// HealthEvery is when its health check runs, 0 for when it is looked at.
	HealthEvery time.Duration
	// ServiceOff is whether its background service is turned off; nil when
	// the menu does not ask.
	ServiceOff *bool
}

// Asker asks on one terminal.
type Asker struct {
	Out *textfmt.Out
	// ReadLine gives the line typed, or false at the end of the input or an
	// interrupt.
	ReadLine func() (string, bool)
	Home     string
	Dir      string // where a relative path starts
	// Folders are the short names of the listed folders; nil: not known.
	Folders []string
	// Keys are the keys pressed, one at a time, and Screen where the menu
	// is drawn.
	Keys   io.Reader
	Screen *textfmt.Screen
	// Done, when not "", names the row that ends the menu of an installed
	// extension, which then starts on it.
	Done string
	// Gains: what the record of the installed extension does not know is
	// shown as adding gives it, not as it is now, which is off.
	Gains bool
	// Ways are how the installed extension's messages come into each folder now
	// (Heard); Halts are the folders whose permission
	// mode stops a turn of its own at a permission question, Refuses those
	// whose mode denies the question.
	Ways           map[string]extension.DeliveryWay
	Halts, Refuses []string
	// Service: the menu of an installed extension has the row that turns its
	// background service on or off.
	Service bool
	// New, when not nil, are the labels of the rows that the menu has: those that an
	// update brings. With the folders it sends to come the rows of how its messages
	// come in.
	New []string
}

// Heard takes in where and how the extension's messages come in now.
func (k *Asker) Heard(d extension.DeliveryReply) {
	k.Ways, k.Halts, k.Refuses = d.Ways, d.Halts, d.Refuses
}

// Present is how the messages come into the sessions of folders now: Differs where that
// is not the same in all, Manual without a folder.
func (k Asker) Present(folders []string) (delivery, every string) {
	for i, f := range folders {
		w := k.Ways[f]
		if w.Way == "" {
			w.Way = Manual
		}
		if i > 0 && (w.Way != delivery || w.Every != every) {
			return Differs, ""
		}
		delivery, every = w.Way, w.Every
	}
	return cmp.Or(delivery, Manual), every
}

// Differs is shown for a way that is not the same in every folder. It cannot be chosen.
const Differs = "differs by folder"

// Manual: an extension's messages come into no session by themselves;
// they are found by asking.
const Manual = extension.WayManual

// Everywhere lets Claude run an action in every conversation; what adding
// gives.
var Everywhere = extension.Everywhere

// Defaults are the answers of an extension added without changing
// anything; missing are the questions of the settings that have no value
// then.
func (k Asker) Defaults(m *manifest.Manifest) (a Answers, missing []string) {
	a = Answers{Settings: map[string]string{}, Allowed: map[string]extension.Allowed{}}
	for _, s := range m.Settings {
		switch {
		case s.Default != nil:
			a.Settings[s.Key] = s.Full(*s.Default, k.Home, k.Dir)
		case s.Type == manifest.TypeSwitch:
			a.Settings[s.Key] = manifest.Off
		case !s.Optional:
			missing = append(missing, s.Ask)
		}
	}
	for _, c := range m.Actions() {
		a.Allowed[c.Name] = Everywhere
	}
	if m.Messages != nil {
		a.Sending, a.Delivery = &extension.Sending{Handling: extension.HandlingData, From: extension.TakesFrom(m)}, Manual
		if m.Messages.Send != "" {
			missing = append(missing, sendsTo) // the folders have no default
		}
	}
	if m.Report != nil {
		c := m.Report.Proposed()
		a.Report = &c
	}
	return a, missing
}

// Rows are the answers as a label and a value each, as the menu shows them.
func (k Asker) Rows(m *manifest.Manifest, a Answers) [][2]string {
	var rows [][2]string
	for _, s := range k.settings(m) {
		v, ok := a.Settings[s.Key]
		rows = append(rows, [2]string{s.Ask, extension.SettingShown(s, v, ok, k.Home)})
	}
	for _, c := range k.actions(m) {
		rows = append(rows, [2]string{"Claude can " + c.Brief, extension.WhoShown(a.Allowed[c.Name])})
	}
	return append(append(append(rows, k.shown(messageRows(m, a))...), k.shown(reportRow(m, a))...), append(k.shown(healthRow(m, a)), k.shown(serviceRow(a))...)...)
}

// runsService is the row of the background service.
var runsService = manifest.ServiceCapability.Row("service.on").Label

// serviceRow is the row of whether the background service runs; none when
// the menu does not ask.
func serviceRow(a Answers) [][2]string {
	if a.ServiceOff == nil {
		return nil
	}
	return [][2]string{{runsService, map[bool]string{false: "yes", true: "no"}[*a.ServiceOff]}}
}

// The rows of an extension's messages.
var (
	sendsTo = manifest.MessagesCapability.Row("messages.folders").Label
	comesIn = manifest.MessagesCapability.Row("messages.deliver.way").Label
	timedAt = manifest.MessagesCapability.Row("messages.deliver.timing").Label
	areWhat = manifest.MessagesCapability.Row("messages.handling").Label
	canSend = manifest.MessagesCapability.Row("messages.senders").Label
)

// messageRows are the rows of what was chosen for an extension's messages,
// each where its manifest asks for it; none when it has none.
func messageRows(m *manifest.Manifest, a Answers) [][2]string {
	if a.Sending == nil || m.Messages == nil {
		return nil
	}
	var from [][2]string
	if manifest.Takes(m.Messages.Subscribe, manifest.TakesMessage) {
		from = [][2]string{{canSend, extension.WhoShown(a.Sending.From)}}
	}
	if m.Messages.Send == "" {
		return from
	}
	to := "needs a folder"
	if len(a.Sending.Folders) > 0 {
		to = strings.Join(a.Sending.Folders, ", ")
	}
	rows := [][2]string{{sendsTo, to}, {comesIn, deliveryText(a.Delivery)}}
	if timed(a.Delivery) {
		rows = append(rows, [2]string{timedAt, timingText(a.Every)})
	}
	return append(append(rows, [2]string{areWhat, extension.HandlingShown(*a.Sending)}), from...)
}

// The ways an extension's messages come in, as the menu offers them, and
// their timings.
var (
	deliveries = []string{Manual, extension.WayNextTurn, extension.WayAutomatic, extension.WayScheduled, extension.WayAskFirst}
	delivered  = []string{"Manual", "Next turn", "Automatic", "Scheduled", "Ask first"}
	everies    = []string{"15m", "30m", "1h"}
	timings    = []string{"Every 15 minutes", "Every 30 minutes", "Every hour"}
)

// timed says whether messages that come in as delivery have a timing.
func timed(delivery string) bool { return delivery == extension.WayScheduled }

// deliveryText is how messages come in, as the row shows it.
func deliveryText(delivery string) string {
	if delivery == "" {
		delivery = Manual
	}
	if i := slices.Index(deliveries, delivery); i >= 0 {
		return strings.ToLower(delivered[i])
	}
	return delivery
}

// timingText is when scheduled messages come in, as the row shows it.
func timingText(every string) string {
	if i := slices.Index(everies, every); i >= 0 {
		return strings.ToLower(timings[i])
	}
	return "as the folder's list says"
}

// Yes asks a yes or no question; anything else is no, as is the end of the
// input or an interrupt.
func (k Asker) Yes(question string) bool {
	k.Out.Question(question)
	line, ok := k.ReadLine()
	if !ok {
		k.Out.Break()
	}
	return ok && api.IsYes(strings.TrimSpace(line))
}

// Menu shows an extension's settings and what Claude may run in one menu
// and gives what the user chose. x, when not nil, is the installed
// extension, whose present values the menu starts with and which it saves;
// else it adds, starting on the row that adds with the defaults. False: the
// user cancelled, or the keys ended.
func (k Asker) Menu(name string, m *manifest.Manifest, x *extension.Installed) (Answers, bool) {
	n := &asked{Menu: menu.New(k.Keys, k.Screen), k: k, m: m, x: x}
	if x == nil {
		n.a, _ = k.Defaults(m)
	} else {
		n.a = k.Now(m, x)
	}
	defer n.Close()
	return n.a, n.main(name)
}

// Now are the answers of an installed extension as it is.
func (k Asker) Now(m *manifest.Manifest, x *extension.Installed) Answers {
	a, _ := k.Defaults(m)
	a = Answers{Settings: map[string]string{}, Allowed: map[string]extension.Allowed{}, Sending: a.Sending, Report: a.Report, HealthEvery: x.Record.HealthEvery}
	for _, s := range m.Settings {
		if v, ok := x.Value(s); ok {
			a.Settings[s.Key] = v
			if s.Secret {
				a.Settings[s.Key] = extension.KeptSecret
			}
		}
	}
	for _, c := range m.Actions() {
		a.Allowed[c.Name] = x.Record.Allowed[c.Name]
	}
	if m.Messages != nil && x.Record.Messages != nil {
		s := x.Record.Sending()
		s.Credential = ""
		a.Sending = &s
		a.Delivery, a.Every = k.Present(s.Folders)
	}
	switch now := x.Record.Report; {
	case a.Report == nil:
	case now != nil:
		a.Report = &manifest.ReportChoice{On: now.On, Live: now.Live, Every: now.Every}
	default:
		a.Report.On = k.Gains
	}
	if k.Service && m.Service != nil {
		off := x.Record.ServiceOff || x.ServiceHeld() && !k.Gains // one its folder gained is off until allowed
		a.ServiceOff = &off
	}
	return a
}

// has says whether the menu has the row of the label.
func (k Asker) has(label string) bool {
	if label == comesIn || label == timedAt {
		label = sendsTo
	}
	return k.New == nil || slices.Contains(k.New, label)
}

// settings, actions and shown are those rows that the menu has.
func (k Asker) settings(m *manifest.Manifest) []manifest.Setting {
	return slices.DeleteFunc(slices.Clone(m.Settings), func(s manifest.Setting) bool { return !k.has(s.Ask) })
}

func (k Asker) actions(m *manifest.Manifest) []manifest.Command {
	return slices.DeleteFunc(m.Actions(), func(c manifest.Command) bool { return !k.has("Claude can " + c.Brief) })
}

func (k Asker) shown(rows [][2]string) [][2]string {
	return slices.DeleteFunc(rows, func(r [2]string) bool { return !k.has(r[0]) })
}

// asked is one extension's menu being shown.
type asked struct {
	*menu.Menu
	k Asker
	m *manifest.Manifest
	x *extension.Installed
	a Answers
}

const mainHint = "↑↓ move · Enter change or choose · Esc cancel"

// main runs the menu's first screen; true when the user chose to add or
// save.
func (n *asked) main(name string) bool {
	acts, settings := n.k.actions(n.m), n.k.settings(n.m)
	plain := len(settings) + len(acts)
	// The rows of the messages grow or shrink with what is chosen there.
	var report, health, service, rows int
	bounds := func() {
		report = plain + len(n.k.shown(messageRows(n.m, n.a)))
		health = report + len(n.k.shown(reportRow(n.m, n.a)))
		service = health + len(n.k.shown(healthRow(n.m, n.a)))
		rows = service + len(n.k.shown(serviceRow(n.a)))
	}
	bounds()
	done, cur := "Save", 0
	switch {
	case n.x == nil:
		done, cur = "Add "+name, rows
	case n.k.Done != "":
		done, cur = n.k.Done, rows
	}
	note, at := "", 0
	for {
		bounds()
		p := textfmt.Page{At: &at}
		for i, s := range settings {
			v, ok := n.a.Settings[s.Key]
			p.List = append(p.List, menu.Row(cur == i, s.Ask, extension.SettingShown(s, v, ok, n.k.Home)))
		}
		for i, c := range acts {
			p.List = append(p.List, menu.Row(cur == len(settings)+i, "Claude can "+c.Brief, extension.WhoShown(n.a.Allowed[c.Name])))
		}
		for i, row := range n.k.shown(messageRows(n.m, n.a)) {
			p.List = append(p.List, menu.Row(cur == plain+i, row[0], row[1]))
		}
		for _, row := range n.k.shown(reportRow(n.m, n.a)) {
			p.List = append(p.List, menu.Row(cur == report, row[0], row[1]))
		}
		for _, row := range n.k.shown(healthRow(n.m, n.a)) {
			p.List = append(p.List, menu.Row(cur == health, row[0], row[1]))
		}
		for _, row := range n.k.shown(serviceRow(n.a)) {
			p.List = append(p.List, menu.Row(cur == service, row[0], row[1]))
		}
		if note != "" {
			p.Foot = append(p.Foot, textfmt.MenuLine{}, menu.Line(textfmt.MenuNote, note))
		}
		p.Foot = append(p.Foot, textfmt.MenuLine{}, menu.Row(cur == rows, done, ""), menu.Row(cur == rows+1, "Cancel", ""))
		p.Foot = append(p.Foot, menu.Foot(mainHint)...)
		n.Show(p)
		note = ""
		key := n.Key()
		switch key {
		case menu.Esc:
			return false
		case menu.Enter, menu.Space:
			switch {
			case cur < len(settings):
				n.setting(settings[cur])
			case cur < plain:
				n.claude(acts[cur-len(settings)])
			case cur < report:
				n.messages(name, n.k.shown(messageRows(n.m, n.a))[cur-plain][0])
			case cur < health:
				n.report(name)
			case cur < service:
				n.health(name)
			case cur < rows:
				n.service()
			case cur == rows:
				if i := n.firstMissing(settings); i >= 0 {
					note, cur = settings[i].Ask+" needs a value first.", i
					continue
				}
				if n.a.Sending != nil && n.m.Messages.Send != "" && len(n.a.Sending.Folders) == 0 {
					note, cur = sendsTo+" needs a folder first.", plain
					continue
				}
				return true
			default:
				return false
			}
			if n.Stopped() {
				return false
			}
		}
		bounds()
		cur, _ = menu.Move(key, cur, rows+2)
	}
}

// service chooses whether the background service runs.
func (n *asked) service() {
	cur := map[bool]int{false: 0, true: 1}[*n.a.ServiceOff]
	if i, ok := n.Pick("Does its background service run?", "No stops it and keeps it stopped until yes.", []string{"Yes", "No"}, cur); ok {
		off := i == 1
		n.a.ServiceOff = &off
	}
}

// firstMissing is the first setting that needs a value and has none; -1:
// none.
func (n *asked) firstMissing(settings []manifest.Setting) int {
	return slices.IndexFunc(settings, func(s manifest.Setting) bool {
		_, ok := n.a.Settings[s.Key]
		return !ok && !s.Optional
	})
}

// setting changes one setting: a switch turns over, choices are picked
// from, any other value is typed.
func (n *asked) setting(s manifest.Setting) {
	v, has := n.a.Settings[s.Key]
	switch {
	case s.Type == manifest.TypeSwitch:
		n.a.Settings[s.Key] = map[bool]string{true: manifest.Off, false: manifest.On}[v == manifest.On]
	case len(s.Choices) > 0:
		items := slices.Clone(s.Choices)
		if s.Optional {
			items = append(items, "none")
		}
		cur := slices.Index(items, v)
		if !has && s.Optional {
			cur = len(items) - 1
		}
		i, ok := n.Pick(s.Ask, "", items, max(cur, 0))
		switch {
		case !ok:
		case i == len(s.Choices):
			delete(n.a.Settings, s.Key)
		default:
			n.a.Settings[s.Key] = s.Choices[i]
		}
	default:
		n.edit(s, v, has)
	}
}

// edit has a value typed, until it fits or the user goes back.
func (n *asked) edit(s manifest.Setting, v string, has bool) {
	t := menu.Typing{Title: s.Ask, Secret: s.Secret, Hint: "type · Enter done · Esc back"}
	if has && !s.Secret {
		t.Text = v
	}
	if has && s.Type == manifest.TypePath { // a path is shown as it can be typed again
		t.Text = textfmt.HomePath(v, n.k.Home)
		if n.x != nil {
			t.Note = "Files already in " + t.Text + " stay there; they are not moved."
		}
	}
	keeps := s.Secret && has
	switch {
	case keeps:
		t.Hint = "type, not shown · Enter done, empty keeps it · Esc back"
	case s.Secret:
		t.Hint = "type, not shown · Enter done · Esc back"
	case s.Optional:
		t.Hint = "type · Enter done, empty for none · Esc back"
	}
	t.Check = func(typed string) string {
		if typed == "" {
			if keeps || s.Optional {
				return ""
			}
			return "It needs a value."
		}
		if err := s.Check(typed); err != nil {
			return strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
		}
		return ""
	}
	typed, ok := n.Type(t)
	switch {
	case !ok, typed == "" && keeps:
	case typed == "":
		delete(n.a.Settings, s.Key)
	default:
		n.a.Settings[s.Key] = s.Full(typed, n.k.Home, n.k.Dir)
	}
}

// claude chooses where Claude may run one action.
func (n *asked) claude(c manifest.Command) {
	if a, ok := n.where("Can Claude "+c.Brief+"?", "In which folders can Claude "+c.Brief+"?", n.a.Allowed[c.Name]); ok {
		n.a.Allowed[c.Name] = a
	}
}

// where chooses in which folders Claude may do something, now being what
// was chosen; false: nothing was.
func (n *asked) where(question, folders string, now extension.Allowed) (extension.Allowed, bool) {
	const yes, some, no = "Yes, in every conversation", "Only in some folders", "No"
	items := []string{yes, some, no}
	if len(n.k.Folders) == 0 {
		items = []string{yes, no}
	}
	cur := len(items) - 1
	switch {
	case now.All:
		cur = 0
	case len(now.Folders) > 0 && len(n.k.Folders) > 0:
		cur = 1
	}
	i, ok := n.Pick(question, "", items, cur)
	switch {
	case !ok:
		return now, false
	case items[i] == yes:
		return Everywhere, true
	case items[i] == no:
		return extension.Allowed{}, true
	}
	ticked, ok := n.Tick(folders, "", n.k.Folders, now.Folders, "Tick a folder with Space first, or press Esc to go back.")
	return extension.Allowed{Folders: ticked}, ok
}

// messages changes one row of the extension's messages: the folders it sends
// to, whether its messages come into their conversations, how a session takes
// them, and who may send it messages.
func (n *asked) messages(name, row string) {
	s := n.a.Sending
	switch row {
	case sendsTo:
		if len(n.k.Folders) == 0 {
			return
		}
		if folders, ok := n.Tick("Which folders does "+name+" send messages to?", "", n.k.Folders, s.Folders,
			"Tick a folder with Space first, or press Esc to go back."); ok {
			s.Folders = folders
		}
	case canSend:
		if a, ok := n.where("Can Claude send messages to "+name+"?", "In which folders can Claude send messages to "+name+"?", s.From); ok {
			s.From = extension.Allowed{All: a.All, Folders: a.Folders}
		}
	case comesIn:
		about := "Manual: they wait in the inbox until they are asked for. The other ways bring in what the extension sends to a " +
			"session; a message for a folder alone waits until an item of folder.deliver names a session. Next turn: when you next speak " +
			"there. Automatic: as they arrive; a session at work takes them at its next step. Scheduled: the same, together at set times. Ask " +
			"first: the session asks you whether to bring them in."
		about += n.modes()
		cur := max(slices.Index(deliveries, n.a.Delivery), 0)
		if i, ok := n.Pick("How do its messages come into conversations?", about, delivered, cur); ok && deliveries[i] != n.a.Delivery {
			n.a.Delivery, n.a.Every, n.a.Rechosen = deliveries[i], "", true
			if timed(n.a.Delivery) {
				n.a.Every = "30m"
			}
		}
	case timedAt:
		about := "What has gathered by then, counted from midnight, comes in together; with nothing waiting nothing " +
			"happens. Each delivery spends one turn of usage." + n.modes()
		if i, ok := n.Pick("When do its messages come in?", about, timings, max(slices.Index(everies, n.a.Every), 0)); ok && everies[i] != n.a.Every {
			n.a.Every, n.a.Rechosen = everies[i], true
		}
	case areWhat:
		const data, task, request = "Information only", "Handled as I write here", "Requests"
		items := []string{data, task, request}
		cur := max(slices.Index([]string{extension.HandlingData, extension.HandlingTask, extension.HandlingRequest}, s.Handling), 0)
		i, ok := n.Pick("How does Claude take its messages?", "Information only: nothing is asked of Claude. Handled as I write "+
			"here: each message comes with your words about what to do with it. Requests: Claude acts on what the message asks, "+
			"as on a request from another conversation. What it replies to a conversation's message is information in every case.", items, cur)
		switch {
		case !ok:
		case items[i] == data:
			s.Handling, s.Task = extension.HandlingData, ""
		case items[i] == request:
			s.Handling, s.Task = extension.HandlingRequest, ""
		default:
			typed, ok := n.Type(menu.Typing{Title: "What should Claude do with a message of " + name + "?", Text: s.Task,
				Hint: "type · Enter done · Esc back", Check: func(t string) string {
					if t == "" {
						return "It needs a few words."
					}
					return ""
				}})
			if ok {
				s.Handling, s.Task = extension.HandlingTask, typed
			}
		}
	}
}

// chosen are those of folders that the extension sends to.
func (n *asked) chosen(folders []string) []string {
	return slices.DeleteFunc(slices.Clone(n.a.Sending.Folders), func(f string) bool { return !slices.Contains(folders, f) })
}

// modes says where the permission mode of the folders the extension sends to
// stops a turn of its own or denies the question; "" nowhere.
func (n *asked) modes() string {
	out := ""
	if halts := n.chosen(n.k.Halts); len(halts) > 0 {
		out += " The sessions of " + strings.Join(halts, ", ") + " start in default mode, where a turn of its own stops at the " +
			"first permission question."
	}
	if refuses := n.chosen(n.k.Refuses); len(refuses) > 0 {
		out += " The sessions of " + strings.Join(refuses, ", ") + " start in dontAsk mode, which denies the question, so " +
			"with Ask first they come in when you next speak there."
	}
	return out
}

// Describe shows what an extension is before anything is asked: name, as
// it is added under name, from src, written for a person as from; prep is
// the entry of its environment tried first, nil when none; data is where its
// data kept from before is, "" when none is; form is a command's form.
func Describe(o *textfmt.Out, name string, src extension.Source, m *manifest.Manifest, prep *manifest.Environment, from, data string,
	form func(manifest.Command) string) {
	title := m.Name + " " + m.Version
	if name != m.Name {
		title += ", added as " + name
	}
	o.Heading(title)
	o.Line(2, 4, manifest.Capital(m.Brief))
	if src.Kind == extension.FromFolder {
		o.Line(2, 9, "From:  "+from+" (runs in place)")
	} else {
		o.Line(2, 9, "From:  "+from+", tag v"+m.Version)
	}
	if progs := m.Programs(); len(progs) > 0 {
		o.Line(2, 9, "Runs:  "+strings.Join(progs, ", ")+", as your user")
	}
	if len(m.Needs.Programs) > 0 {
		o.Line(2, 9, "Needs: "+strings.Join(m.Needs.Programs, ", "))
	}
	if m.Docs != "" {
		o.Line(2, 9, "Docs:  "+strings.TrimPrefix(m.Docs, "./"))
	}
	if prep != nil && len(prep.Setup) > 0 {
		o.Line(2, 12, "Prepares: "+prep.Name+", running "+strings.Join(prep.Setup, " "))
	}
	if data != "" {
		o.Line(2, 9, "Data:  kept from before in "+data+", used again")
	}
	var rows [][2]string
	for _, c := range m.Commands {
		if c.Name == "" {
			continue
		}
		brief := c.Brief
		switch {
		case c.Disabled != "":
			brief += " (turned off: it needs a newer nestbox)"
		case c.Kind == manifest.Action:
			brief += " (you choose below whether Claude may)"
		case c.Kind == manifest.Change:
			brief += " (only you, in a terminal)"
		}
		rows = append(rows, [2]string{form(c), brief})
	}
	if len(rows) > 0 {
		o.Blank()
		o.Heading("Commands")
		o.Entries(2, rows)
	}
	o.Blank()
	lines := extension.Permissions(m)
	if len(m.Skipped) > 0 {
		o.Line(0, 13, "Passed over: "+manifest.SkippedText(m.Skipped))
	}
	if len(lines) == 0 {
		o.Line(0, 0, "Permissions: none needed")
		return
	}
	o.Heading("Permissions")
	for _, l := range lines {
		o.Line(2, 4, l)
	}
}
