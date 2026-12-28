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
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// Answers are what the user gave for an extension.
type Answers struct {
	Settings map[string]string
	Allowed  map[string]extension.Allowed
	// Sending is what was chosen for its messages, without the credential;
	// nil when it has none. Delivery is how they come into the conversations
	// of the folders it sends to: Manual, or a subscription's when (turn,
	// auto or ask; another one written by hand is kept as it is); Every, with
	// auto or ask, how long they gather first, "" not at all.
	Sending  *extension.Sending
	Delivery string
	Every    string
	// Rechosen: the user changed Delivery or Every in the menu; else the
	// items the folders have stay as they are.
	Rechosen bool
	// Report is what was chosen for the report of the host, its beginning
	// left out; nil when the extension asks for none.
	Report *manifest.ReportChoice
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
	// messages come into now, Ways how in each (Heard); Covered those that
	// subscribe to every message sent to them; Halts those whose permission
	// mode stops a turn of its own at a permission question, Refuses those
	// whose mode denies the question.
	Into, Covered  []string
	Ways           map[string]extension.DeliveryWay
	Halts, Refuses []string
	// Service: the menu of an installed extension has the row that turns its
	// background service on or off.
	Service bool
}

// Heard takes in where and how the extension's messages come in now.
func (k *Asker) Heard(d extension.DeliveryReply) {
	k.Into, k.Covered, k.Ways, k.Halts, k.Refuses = d.Into, d.Covered, d.Ways, d.Halts, d.Refuses
}

// Present is how the messages come into the conversations of folders now,
// as in the first of them they come into: Manual when into none of them.
func (k Asker) Present(folders []string) (delivery, every string) {
	i := slices.IndexFunc(folders, func(f string) bool { return slices.Contains(k.Into, f) })
	if i < 0 {
		return Manual, ""
	}
	w := k.Ways[folders[i]]
	if w.When == "" {
		return events.WhenTurn, ""
	}
	return w.When, w.Every
}

// Manual: an extension's messages come into no conversation by themselves;
// they are found by asking.
const Manual = ""

// Everywhere lets Claude run an action in every conversation; what adding
// gives.
var Everywhere = extension.Allowed{All: true, ByHand: true}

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
func takesFrom(m *manifest.Manifest) extension.Allowed {
	return extension.Allowed{All: manifest.Takes(m.Messages.Subscribe, manifest.TakesMessage)}
}

// actions are the commands Claude may be let run.
func actions(m *manifest.Manifest) []manifest.Command {
	var out []manifest.Command
	for _, c := range m.Commands {
		if c.Kind == manifest.Action && c.Disabled == "" {
			out = append(out, c)
		}
	}
	return out
}

// Rows are the answers as a label and a value each, as the menu shows them.
func (k Asker) Rows(m *manifest.Manifest, a Answers) [][2]string {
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
		from = [][2]string{{canSend, claudeText(a.Sending.From)}}
	}
	if m.Messages.Send == "" {
		return from
	}
	to, are := "needs a folder", "information only"
	if len(a.Sending.Folders) > 0 {
		to = strings.Join(a.Sending.Folders, ", ")
	}
	switch a.Sending.Handling {
	case extension.HandlingTask:
		are = "handled as: " + a.Sending.Task
	case extension.HandlingRequest:
		are = "requests"
	}
	rows := [][2]string{{sendsTo, to}, {comesIn, deliveryText(a.Delivery)}}
	if timed(a.Delivery) {
		rows = append(rows, [2]string{timedAt, strings.ToLower(timings[max(slices.Index(everies, a.Every), 0)])})
	}
	return append(append(rows, [2]string{areWhat, are}), from...)
}

// The ways an extension's messages come in, as the menu offers them, and
// their timings.
var (
	deliveries = []string{Manual, events.WhenTurn, events.WhenAuto, events.WhenAsk}
	delivered  = []string{"Manual", "Next turn", "Automatic", "Ask first"}
	everies    = []string{"", "15m", "30m", "1h"}
	timings    = []string{"Immediately", "Every 15 minutes", "Every 30 minutes", "Every hour"}
)

// Offered says whether delivery is one of the ways the menu offers.
func Offered(delivery string) bool { return slices.Contains(deliveries, delivery) }

// timed says whether messages that come in as delivery have a timing.
func timed(delivery string) bool { return delivery == events.WhenAuto || delivery == events.WhenAsk }

// deliveryText is how messages come in, as the row shows it.
func deliveryText(delivery string) string {
	if i := slices.Index(deliveries, delivery); i >= 0 {
		return strings.ToLower(delivered[i])
	}
	switch delivery {
	case events.WhenStart:
		return "when a new session starts"
	case events.DoNotice: // an item written by hand with do notice
		return "a notice line only"
	}
	return delivery
}

func (k Asker) valueText(s manifest.Setting, v string, ok bool) string {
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
func (k Asker) Menu(name string, m *manifest.Manifest, x *extension.Installed) (Answers, bool) {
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
			n.a.Delivery, n.a.Every = k.Present(s.Folders)
		}
		switch now := x.Record.Report; {
		case n.a.Report == nil:
		case now != nil:
			n.a.Report = &manifest.ReportChoice{On: now.On, Live: now.Live, Every: now.Every}
		default:
			n.a.Report.On = k.Gains
		}
		if k.Service && m.Service != nil {
			off := x.Record.ServiceOff || x.ServiceHeld() // one its folder gained is off until allowed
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
	m *manifest.Manifest
	x *extension.Installed
	a Answers
}

const mainHint = "↑↓ move · Enter change or choose · Esc cancel"

// main runs the menu's first screen; true when the user chose to add or
// save.
func (n *asked) main(name string) bool {
	acts := actions(n.m)
	plain := len(n.m.Settings) + len(acts)
	// The rows of the messages grow or shrink with what is chosen there.
	var report, service, rows int
	bounds := func() {
		report = plain + len(messageRows(n.m, n.a))
		service = report + len(reportRow(n.m, n.a))
		rows = service + len(serviceRow(n.a))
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
func (n *asked) firstMissing() int {
	return slices.IndexFunc(n.m.Settings, func(s manifest.Setting) bool {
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
		about := "Manual: they wait in the inbox until they are asked for. Next turn: they come into a conversation of the " +
			"folder when you next speak there. Automatic: an idle conversation there gets them in a turn of its own once " +
			"you have not spoken there for a while. Ask first: an idle conversation there asks you whether to bring them in."
		if covered := n.chosen(n.k.Covered); len(covered) > 0 {
			about += " " + strings.Join(covered, ", ") + " subscribes to every message sent to it, so they come in there at " +
				"the next turn either way."
		}
		about += n.modes()
		cur := slices.Index(deliveries, n.a.Delivery)
		if cur < 0 { // one written by hand: the nearest is offered
			cur = 1
		}
		if i, ok := n.Pick("How do its messages come into conversations?", about, delivered, cur); ok && deliveries[i] != n.a.Delivery {
			n.a.Delivery, n.a.Every, n.a.Rechosen = deliveries[i], "", true
			if n.a.Delivery == events.WhenAuto { // a turn of its own at most every half hour unless chosen otherwise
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
			"Automatic and Ask first come in at the next turn there."
	}
	return out
}

// Carry carries the settings and what Claude may run of the installed
// extension x over to the manifest m of another version: rec, with every
// action m adds allowed as adding does, y the extension as it would be, now
// the values then. asks: m adds an action or a setting without a value;
// missing is the question of the first such setting.
func Carry(x *extension.Installed, m *manifest.Manifest) (rec extension.Record, y *extension.Installed, now Answers, missing string, asks bool) {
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
var ServiceText = manifest.ServiceCapability.Permission[0]

// GainsService says whether the manifest m brings the installed extension x
// a background service it did not have.
func GainsService(x *extension.Installed, m *manifest.Manifest) bool {
	return m.Service != nil && (x.Manifest == nil || x.Manifest.Service == nil)
}

// gained is what the user chose for an extension's messages, old, nil when it
// had none, carried over to the manifest m, and whether m sends or takes
// what it did not before.
func gained(old *extension.Sending, m *manifest.Manifest) (s extension.Sending, gains bool) {
	now := m.Messages.Subscribe
	if old == nil {
		return extension.Sending{Handling: extension.HandlingData, From: takesFrom(m), Subscribe: now, Inbox: m.Inbox}, true
	}
	s = old.Under(m.Messages)
	for _, t := range now {
		gains = gains || !manifest.Takes(old.Subscribe, t.Kind)
	}
	if manifest.Takes(now, manifest.TakesMessage) && !manifest.Takes(old.Subscribe, manifest.TakesMessage) {
		s.From = takesFrom(m)
	}
	s.Subscribe, s.Inbox = now, m.Inbox
	gains = gains || m.Inbox != nil && old.Inbox == nil
	return s, gains || m.Messages.Send != "" && len(old.Folders) == 0
}

// takesText says what an extension gets from the inbox.
func takesText(takes []manifest.Take) string {
	var parts []string
	for _, k := range [][2]string{{manifest.TakesMessage, "the messages sessions send to it"},
		{manifest.TakesReply, "the replies to its own messages"}, {manifest.TakesStatus, "how its own messages ended"},
		{manifest.TakesState, "the state changes of the messages it brought in"}, {manifest.TakesEvent, "events of nestbox"}} {
		if manifest.Takes(takes, k[0]) {
			parts = append(parts, k[1])
		}
	}
	return manifest.AndList(parts)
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
	lines := Permissions(m)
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

// Permissions are the lines the user agrees to by adding an extension, those of
// each capability that its manifest has.
func Permissions(m *manifest.Manifest) []string {
	var out []string
	// say adds a line of a capability, word filled in; none without a word.
	say := func(c decl.ExtensionCapability, i int, of, word string) {
		if word != "" {
			out = append(out, strings.ReplaceAll(c.Permission[i], "{"+of+"}", word))
		}
	}
	if m.Messages != nil {
		say(manifest.MessagesCapability, 0, "send", m.Messages.Send)
		say(manifest.MessagesCapability, 1, "takes", takesText(m.Messages.Subscribe))
	}
	if m.Inbox != nil {
		if len(m.Inbox.Schemes) == 0 {
			out = append(out, manifest.InboxText)
		} else {
			say(manifest.InboxCapability, 0, "names", targetsText(m.Inbox.Schemes))
		}
		say(manifest.InboxCapability, 1, "sender", strings.Join(m.Inbox.Sender, ", "))
	}
	if m.Fetch != nil {
		say(manifest.FetchCapability, 0, "every", textfmt.Span(m.Fetch.Timing.Every))
	}
	if m.Report != nil {
		out = append(out, ReportText(m.Report.Proposed()))
	}
	if m.Service != nil {
		out = append(out, ServiceText)
	}
	return out
}

// targetsText names what the targets of schemes are.
func targetsText(schemes []manifest.Scheme) string {
	var out []string
	for _, s := range schemes {
		out = append(out, s.Names[1])
	}
	return manifest.AndList(out)
}
