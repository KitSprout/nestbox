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
	return a, missing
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
	return rows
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
	k.Out.Prompt(question + " [y/N] ")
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
		n.a = Answers{Settings: map[string]string{}, Allowed: map[string]extension.Allowed{}}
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
	rows := len(n.m.Settings) + len(acts)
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
			case cur < rows:
				n.claude(acts[cur-len(n.m.Settings)])
			case cur == rows:
				if i := n.firstMissing(); i >= 0 {
					note, cur = n.m.Settings[i].Ask+" needs a value first.", i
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
	const yes, some, no = "Yes, in every conversation", "Only in some folders", "No"
	items := []string{yes, some, no}
	if len(n.k.Folders) == 0 {
		items = []string{yes, no}
	}
	now := n.a.Allowed[c.Name]
	cur := len(items) - 1
	switch {
	case now.All:
		cur = 0
	case len(now.Folders) > 0 && len(n.k.Folders) > 0:
		cur = 1
	}
	i, ok := n.Pick("Can Claude "+c.Brief+"?", "", items, cur)
	switch {
	case !ok:
	case items[i] == yes:
		n.a.Allowed[c.Name] = Everywhere
	case items[i] == no:
		n.a.Allowed[c.Name] = extension.Allowed{}
	default:
		if folders, ok := n.Tick("In which folders can Claude "+c.Brief+"?", "", n.k.Folders, now.Folders,
			"Tick a folder with Space first, or press Esc to go back."); ok {
			n.a.Allowed[c.Name] = extension.Allowed{Folders: folders}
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
	y = x.With(m, rec)
	now = Answers{Settings: map[string]string{}, Allowed: rec.Allowed}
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
	o.Line(2, 9, "Runs:  "+strings.Join(m.Programs(), ", ")+", as your user")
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
	o.Blank()
	o.Heading("Commands")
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
	o.Entries(2, rows)
	o.Blank()
	o.Line(0, 0, "Permissions: none needed")
}
