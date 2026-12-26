// Package extask asks a person at a terminal what an extension needs to
// know, its settings and what Claude may run, in one menu; and asks a yes
// or no.
package extask

import (
	"io"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/menu"
	"nestbox/internal/extension"
	"nestbox/internal/textfmt"
)

// Answers are what the user gave for an extension.
type Answers struct {
	Settings map[string]string
	Allowed  map[string]extension.Allowed
	// Sending is what was chosen for its messages, without the credential;
	// nil when it has none. Deliver has them come into the conversations of
	// the folders it sends to, at their next turn.
	Sending *extension.Sending
	Deliver bool
	// Report is what was chosen for the report of the host, its beginning
	// left out; nil when the extension asks for none.
	Report *extension.ReportChoice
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
	// Into are the folders whose conversations the installed extension's
	// messages come into now; Covered those that subscribe to every message
	// sent to them.
	Into, Covered []string
	// Service: the menu of an installed extension has the row that turns its
	// background service on or off.
	Service bool
}

// Everywhere lets Claude run an action in every conversation; what adding
// gives.
var Everywhere = extension.Allowed{All: true, ByHand: true}

// Defaults are the answers of an extension added without changing
// anything; missing are the questions of the settings that have no value
// then.
func (k Asker) Defaults(m *extension.Manifest) (a Answers, missing []string) {
	a = Answers{Settings: map[string]string{}, Allowed: map[string]extension.Allowed{}}
	for _, s := range m.Settings {
		switch {
		case s.Default != nil:
			a.Settings[s.Key] = s.Full(*s.Default, k.Home, k.Dir)
		case s.Type == extension.TypeSwitch:
			a.Settings[s.Key] = extension.Off
		case !s.Optional:
			missing = append(missing, s.Ask)
		}
	}
	for _, c := range actions(m) {
		a.Allowed[c.Name] = Everywhere
	}
	if m.Messages != nil {
		a.Sending = &extension.Sending{Handling: extension.HandlingData, From: takesFrom(m)}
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

// takesFrom is who may send an extension messages when nothing was chosen:
// the sessions of every folder, where it takes messages.
func takesFrom(m *extension.Manifest) extension.Allowed {
	return extension.Allowed{All: extension.Takes(m.Messages.Subscribe, extension.TakesMessage)}
}

// actions are the commands Claude may be let run.
func actions(m *extension.Manifest) []extension.Command {
	var out []extension.Command
	for _, c := range m.Commands {
		if c.Kind == extension.Action && c.Disabled == "" {
			out = append(out, c)
		}
	}
	return out
}

// Rows are the answers as a label and a value each, as the menu shows them.
func (k Asker) Rows(m *extension.Manifest, a Answers) [][2]string {
	var rows [][2]string
	for _, s := range m.Settings {
		v, ok := a.Settings[s.Key]
		rows = append(rows, [2]string{s.Ask, k.valueText(s, v, ok)})
	}
	for _, c := range actions(m) {
		rows = append(rows, [2]string{"Claude can " + c.Brief, claudeText(a.Allowed[c.Name])})
	}
	return append(append(append(rows, messageRows(m, a)...), reportRow(m, a)...), serviceRow(a)...)
}

// runsService is the row of the background service.
const runsService = "Runs its background service"

// serviceRow is the row of whether the background service runs; none when
// the menu does not ask.
func serviceRow(a Answers) [][2]string {
	if a.ServiceOff == nil {
		return nil
	}
	return [][2]string{{runsService, map[bool]string{false: "yes", true: "no"}[*a.ServiceOff]}}
}

// The rows of an extension's messages.
const (
	sendsTo = "Sends messages to"
	comesIn = "Its messages come into conversations"
	areWhat = "Its messages are"
	canSend = "Claude can send it messages"
)

// messageRows are the rows of what was chosen for an extension's messages,
// each where its manifest asks for it; none when it has none.
func messageRows(m *extension.Manifest, a Answers) [][2]string {
	if a.Sending == nil || m.Messages == nil {
		return nil
	}
	var from [][2]string
	if extension.Takes(m.Messages.Subscribe, extension.TakesMessage) {
		from = [][2]string{{canSend, claudeText(a.Sending.From)}}
	}
	if m.Messages.Send == "" {
		return from
	}
	to, in, are := "needs a folder", "no", "information only"
	if len(a.Sending.Folders) > 0 {
		to = strings.Join(a.Sending.Folders, ", ")
	}
	if a.Deliver {
		in = "at the next turn"
	}
	switch a.Sending.Handling {
	case extension.HandlingTask:
		are = "handled as: " + a.Sending.Task
	case extension.HandlingRequest:
		are = "requests"
	}
	return append([][2]string{{sendsTo, to}, {comesIn, in}, {areWhat, are}}, from...)
}

func (k Asker) valueText(s extension.Setting, v string, ok bool) string {
	switch {
	case !ok && s.Optional:
		return "none"
	case !ok:
		return "needs a value"
	case s.Secret:
		return "set, not shown"
	case s.Type == extension.TypeSwitch && v == extension.On:
		return "yes"
	case s.Type == extension.TypeSwitch:
		return "no"
	}
	return textfmt.HomePath(v, k.Home)
}

func claudeText(a extension.Allowed) string {
	switch {
	case a.All:
		return "yes"
	case len(a.Folders) > 0:
		return "only in " + strings.Join(a.Folders, ", ")
	}
	return "no"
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
func (k Asker) Menu(name string, m *extension.Manifest, x *extension.Installed) (Answers, bool) {
	n := &asked{Menu: menu.New(k.Keys, k.Screen), k: k, m: m, x: x}
	n.a, _ = k.Defaults(m)
	if x != nil {
		n.a = Answers{Settings: map[string]string{}, Allowed: map[string]extension.Allowed{}, Sending: n.a.Sending, Report: n.a.Report}
		for _, s := range m.Settings {
			if v, ok := x.Value(s); ok {
				n.a.Settings[s.Key] = v
				if s.Secret {
					n.a.Settings[s.Key] = extension.KeptSecret
				}
			}
		}
		for _, c := range actions(m) {
			n.a.Allowed[c.Name] = x.Record.Allowed[c.Name]
		}
		if m.Messages != nil && x.Record.Messages != nil {
			s := x.Record.Sending()
			s.Credential = ""
			n.a.Sending = &s
			n.a.Deliver = slices.ContainsFunc(s.Folders, func(f string) bool { return slices.Contains(k.Into, f) })
		}
		switch now := x.Record.Report; {
		case n.a.Report == nil:
		case now != nil:
			n.a.Report = &extension.ReportChoice{On: now.On, Live: now.Live, Every: now.Every}
		default:
			n.a.Report.On = k.Gains
		}
		if k.Service && m.Service != nil {
			off := x.Record.ServiceOff
			n.a.ServiceOff = &off
		}
	}
	defer n.Close()
	return n.a, n.main(name)
}

// asked is one extension's menu being shown.
type asked struct {
	*menu.Menu
	k Asker
	m *extension.Manifest
	x *extension.Installed
	a Answers
}

const mainHint = "↑↓ move · Enter change or choose · Esc cancel"

// main runs the menu's first screen; true when the user chose to add or
// save.
func (n *asked) main(name string) bool {
	acts := actions(n.m)
	plain := len(n.m.Settings) + len(acts)
	report := plain + len(messageRows(n.m, n.a))
	service := report + len(reportRow(n.m, n.a))
	rows := service + len(serviceRow(n.a))
	done, cur := "Save", 0
	switch {
	case n.x == nil:
		done, cur = "Add "+name, rows
	case n.k.Done != "":
		done, cur = n.k.Done, rows
	}
	note, at := "", 0
	for {
		p := textfmt.Page{At: &at}
		for i, s := range n.m.Settings {
			v, ok := n.a.Settings[s.Key]
			p.List = append(p.List, menu.Row(cur == i, s.Ask, n.k.valueText(s, v, ok)))
		}
		for i, c := range acts {
			p.List = append(p.List, menu.Row(cur == len(n.m.Settings)+i, "Claude can "+c.Brief, claudeText(n.a.Allowed[c.Name])))
		}
		for i, row := range messageRows(n.m, n.a) {
			p.List = append(p.List, menu.Row(cur == plain+i, row[0], row[1]))
		}
		for _, row := range reportRow(n.m, n.a) {
			p.List = append(p.List, menu.Row(cur == report, row[0], row[1]))
		}
		for _, row := range serviceRow(n.a) {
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
			case cur < len(n.m.Settings):
				n.setting(n.m.Settings[cur])
			case cur < plain:
				n.claude(acts[cur-len(n.m.Settings)])
			case cur < report:
				n.messages(name, messageRows(n.m, n.a)[cur-plain][0])
			case cur < service:
				n.report(name)
			case cur < rows:
				n.service()
			case cur == rows:
				if i := n.firstMissing(); i >= 0 {
					note, cur = n.m.Settings[i].Ask+" needs a value first.", i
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
func (n *asked) firstMissing() int {
	return slices.IndexFunc(n.m.Settings, func(s extension.Setting) bool {
		_, ok := n.a.Settings[s.Key]
		return !ok && !s.Optional
	})
}

// setting changes one setting: a switch turns over, choices are picked
// from, any other value is typed.
func (n *asked) setting(s extension.Setting) {
	v, has := n.a.Settings[s.Key]
	switch {
	case s.Type == extension.TypeSwitch:
		n.a.Settings[s.Key] = map[bool]string{true: extension.Off, false: extension.On}[v == extension.On]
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
func (n *asked) edit(s extension.Setting, v string, has bool) {
	t := menu.Typing{Title: s.Ask, Secret: s.Secret, Hint: "type · Enter done · Esc back"}
	if has && !s.Secret {
		t.Text = v
	}
	if has && s.Type == extension.TypePath { // a path is shown as it can be typed again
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
func (n *asked) claude(c extension.Command) {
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
		about := "At the next turn: a message comes into a conversation of the folder when you next speak there. " +
			"No: it waits in the inbox until it is asked for."
		if covered := slices.DeleteFunc(slices.Clone(s.Folders), func(f string) bool { return !slices.Contains(n.k.Covered, f) }); len(covered) > 0 {
			about += " " + strings.Join(covered, ", ") + " subscribes to every message sent to it, so they come in there either way."
		}
		cur := map[bool]int{false: 0, true: 1}[n.a.Deliver]
		if i, ok := n.Pick("Do its messages come into conversations?", about, []string{"No", "At the next turn"}, cur); ok {
			n.a.Deliver = i == 1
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

// Carry carries the settings and what Claude may run of the installed
// extension x over to the manifest m of another version: rec, with every
// action m adds allowed as adding does, y the extension as it would be, now
// the values then. asks: m adds an action or a setting without a value;
// missing is the question of the first such setting.
func Carry(x *extension.Installed, m *extension.Manifest) (rec extension.Record, y *extension.Installed, now Answers, missing string, asks bool) {
	rec = extension.Carry(x.Record, m)
	for _, c := range actions(m) {
		if _, known := rec.Allowed[c.Name]; !known {
			rec.Allowed[c.Name], asks = Everywhere, true
		}
	}
	now = Answers{Settings: map[string]string{}, Allowed: rec.Allowed}
	if m.Messages != nil {
		// What it sends or takes from this version on is asked for.
		s, gains := gained(rec.Messages, m)
		if rec.Messages != nil {
			rec.Messages = &s
		}
		if gains {
			asks, now.Sending = true, &s
			if m.Messages.Send != "" && len(s.Folders) == 0 {
				missing = sendsTo
			}
		}
	}
	if m.Report != nil {
		if now.Report = rec.Report; now.Report == nil {
			c := m.Report.Proposed()
			asks, now.Report = true, &c
		}
	}
	if GainsService(x, m) {
		asks = true
	}
	y = x.With(m, rec)
	for _, s := range m.Settings {
		v, ok := y.Value(s)
		switch {
		case ok && s.Secret:
			now.Settings[s.Key] = extension.KeptSecret
		case ok:
			now.Settings[s.Key] = v
		case !s.Optional && missing == "":
			asks, missing = true, s.Ask
		}
	}
	return rec, y, now, missing, asks
}

// ServiceText is the permission an extension's background service needs.
const ServiceText = "A background service runs all the time and starts with nestbox."

// GainsService says whether the manifest m brings the installed extension x
// a background service it did not have.
func GainsService(x *extension.Installed, m *extension.Manifest) bool {
	return m.Service != nil && (x.Manifest == nil || x.Manifest.Service == nil)
}

// gained is what the user chose for an extension's messages, old, nil when it
// had none, carried over to the manifest m, and whether m sends or takes
// what it did not before.
func gained(old *extension.Sending, m *extension.Manifest) (s extension.Sending, gains bool) {
	now := m.Messages.Subscribe
	if old == nil {
		return extension.Sending{Handling: extension.HandlingData, From: takesFrom(m), Subscribe: now}, true
	}
	s = old.Under(m.Messages)
	for _, t := range now {
		gains = gains || !extension.Takes(old.Subscribe, t.Kind)
	}
	if extension.Takes(now, extension.TakesMessage) && !extension.Takes(old.Subscribe, extension.TakesMessage) {
		s.From = takesFrom(m)
	}
	s.Subscribe = now
	return s, gains || m.Messages.Send != "" && len(old.Folders) == 0
}

// takesText says what an extension gets from the inbox.
func takesText(takes []extension.Take) string {
	var parts []string
	for _, k := range [][2]string{{extension.TakesMessage, "the messages sessions send to it"},
		{extension.TakesReply, "the replies to its own messages"}, {extension.TakesStatus, "how its own messages ended"}} {
		if extension.Takes(takes, k[0]) {
			parts = append(parts, k[1])
		}
	}
	if len(parts) > 1 {
		return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
	}
	return strings.Join(parts, "")
}

// Describe shows what an extension is before anything is asked: name, as
// it is added under name, from src, written for a person as from; prep is
// the entry of its environment tried first, nil when none; data is where its
// data kept from before is, "" when none is; form is a command's form.
func Describe(o *textfmt.Out, name string, src extension.Source, m *extension.Manifest, prep *extension.Environment, from, data string,
	form func(extension.Command) string) {
	title := m.Name + " " + m.Version
	if name != m.Name {
		title += ", added as " + name
	}
	o.Heading(title)
	o.Line(2, 4, extension.Capital(m.Brief))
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
		case c.Kind == extension.Action:
			brief += " (you choose below whether Claude may)"
		case c.Kind == extension.Change:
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
	if m.Messages == nil && m.Report == nil && m.Service == nil {
		o.Line(0, 0, "Permissions: none needed")
		return
	}
	o.Heading("Permissions")
	if m.Messages != nil && m.Messages.Send != "" {
		o.Line(2, 4, "Sends messages into the inbox, for the folders you choose below: "+m.Messages.Send)
	}
	if m.Messages != nil {
		if takes := takesText(m.Messages.Subscribe); takes != "" {
			o.Line(2, 4, "Gets from the inbox, by running its program: "+takes)
		}
	}
	if m.Report != nil {
		o.Line(2, 4, ReportText(m.Report.Proposed()))
	}
	if m.Service != nil {
		o.Line(2, 4, ServiceText)
	}
}
