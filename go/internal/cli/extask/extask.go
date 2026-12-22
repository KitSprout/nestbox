// Package extask asks a person at a terminal what an extension needs to
// know, its settings and what Claude may run, in one menu; and asks a yes
// or no.
package extask

import (
	"bufio"
	"io"
	"slices"
	"strings"

	"nestbox/internal/api"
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
	n := &menu{k: k, m: m, x: x, keys: bufio.NewReader(k.Keys)}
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
	defer k.Screen.Close()
	return n.a, n.main(name)
}

// menu is one menu being shown.
type menu struct {
	k       Asker
	m       *extension.Manifest
	x       *extension.Installed
	a       Answers
	keys    *bufio.Reader
	stopped bool // Ctrl-C or the end of the keys
}

const (
	keyUp    = "up"
	keyDown  = "down"
	keyEnter = "enter"
	keyEsc   = "esc"
	keyBack  = "back"
	keySpace = " "

	mainHint = "↑↓ move · Enter change or choose · Esc cancel"
	pickHint = "↑↓ move · Enter choose · Esc back"
	tickHint = "↑↓ move · Space tick · Enter done · Esc back"
)

// key is the next key pressed: a name above or the character typed; ""
// for a key that does nothing. At Ctrl-C or the end of the keys the menu
// stops, and every key after is Esc.
func (n *menu) key() string {
	if n.stopped {
		return keyEsc
	}
	r, _, err := n.keys.ReadRune()
	if err != nil || r == 0x03 || r == 0x04 {
		n.stopped = true
		return keyEsc
	}
	switch r {
	case '\r', '\n':
		return keyEnter
	case '\t':
		return keyDown
	case 0x7f, 0x08:
		return keyBack
	case 0x1b:
		if n.keys.Buffered() == 0 {
			return keyEsc
		}
		return n.sequence()
	}
	if r < 0x20 {
		return ""
	}
	return string(r)
}

// sequence reads the rest of a key sent as an escape sequence.
func (n *menu) sequence() string {
	b, err := n.keys.ReadByte()
	if err != nil || b != '[' && b != 'O' {
		return ""
	}
	for {
		c, err := n.keys.ReadByte()
		switch {
		case err != nil:
			return ""
		case c >= 0x40 && c <= 0x7e:
			return map[byte]string{'A': keyUp, 'B': keyDown}[c]
		}
	}
}

func row(on bool, label, value string) textfmt.MenuLine {
	return textfmt.MenuLine{Kind: textfmt.MenuRow, On: on, Label: label, Value: value}
}

func line(kind textfmt.LineKind, text string) textfmt.MenuLine {
	return textfmt.MenuLine{Kind: kind, Label: text}
}

// main runs the menu's first screen; true when the user chose to add or
// save.
func (n *menu) main(name string) bool {
	acts := actions(n.m)
	rows := len(n.m.Settings) + len(acts)
	done, cur := "Save", 0
	switch {
	case n.x == nil:
		done, cur = "Add "+name, rows
	case n.k.Done != "":
		done, cur = n.k.Done, rows
	}
	note := ""
	for {
		var lines []textfmt.MenuLine
		for i, s := range n.m.Settings {
			v, ok := n.a.Settings[s.Key]
			lines = append(lines, row(cur == i, s.Ask, n.k.valueText(s, v, ok)))
		}
		for i, c := range acts {
			lines = append(lines, row(cur == len(n.m.Settings)+i, "Claude can "+c.Brief, claudeText(n.a.Allowed[c.Name])))
		}
		if note != "" {
			lines = append(lines, line(textfmt.MenuBlank, ""), line(textfmt.MenuNote, note))
		}
		lines = append(lines, line(textfmt.MenuBlank, ""), row(cur == rows, done, ""), row(cur == rows+1, "Cancel", ""),
			line(textfmt.MenuBlank, ""), line(textfmt.MenuHint, mainHint))
		n.k.Screen.Draw(lines)
		note = ""
		switch n.key() {
		case keyUp:
			cur = (cur + rows + 1) % (rows + 2)
		case keyDown:
			cur = (cur + 1) % (rows + 2)
		case keyEsc:
			return false
		case keyEnter, keySpace:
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
			if n.stopped {
				return false
			}
		}
	}
}

// firstMissing is the first setting that needs a value and has none; -1:
// none.
func (n *menu) firstMissing() int {
	return slices.IndexFunc(n.m.Settings, func(s extension.Setting) bool {
		_, ok := n.a.Settings[s.Key]
		return !ok && !s.Optional
	})
}

// setting changes one setting: a switch turns over, choices are picked
// from, any other value is typed.
func (n *menu) setting(s extension.Setting) {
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
		i, ok := n.pick(s.Ask, items, max(cur, 0))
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
func (n *menu) edit(s extension.Setting, v string, has bool) {
	text := ""
	if has && !s.Secret {
		text = v
	}
	if has && s.Type == extension.TypePath { // a path is shown as it can be typed again
		text = textfmt.HomePath(v, n.k.Home)
	}
	moved := ""
	if s.Type == extension.TypePath && n.x != nil && has {
		moved = "Files already in " + text + " stay there; they are not moved."
	}
	hint := "type · Enter done · Esc back"
	switch {
	case s.Secret && has:
		hint = "type, not shown · Enter done, empty keeps it · Esc back"
	case s.Secret:
		hint = "type, not shown · Enter done · Esc back"
	case s.Optional:
		hint = "type · Enter done, empty for none · Esc back"
	}
	wrong := ""
	for {
		shown := text
		if s.Secret {
			shown = strings.Repeat("•", len([]rune(text)))
		}
		lines := []textfmt.MenuLine{line(textfmt.MenuTitle, s.Ask), line(textfmt.MenuBlank, ""),
			{Kind: textfmt.MenuInput, On: true, Label: shown}}
		for _, t := range []string{wrong, moved} {
			if t != "" {
				lines = append(lines, line(textfmt.MenuBlank, ""), line(textfmt.MenuNote, t))
			}
		}
		n.k.Screen.Draw(append(lines, line(textfmt.MenuBlank, ""), line(textfmt.MenuHint, hint)))
		wrong = ""
		switch k := n.key(); k {
		case keyEsc:
			return
		case keyBack:
			if r := []rune(text); len(r) > 0 {
				text = string(r[:len(r)-1])
			}
		case keyEnter:
			typed := strings.TrimSpace(text)
			if typed == "" && s.Secret && has {
				return
			}
			if typed == "" && s.Optional {
				delete(n.a.Settings, s.Key)
				return
			}
			if typed == "" {
				wrong = "It needs a value."
				continue
			}
			if err := s.Check(typed); err != nil {
				wrong = strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
				continue
			}
			n.a.Settings[s.Key] = s.Full(typed, n.k.Home, n.k.Dir)
			return
		case keyUp, keyDown, "":
		default:
			text += k
		}
	}
}

// pick has one of items chosen; false when the user goes back.
func (n *menu) pick(title string, items []string, cur int) (int, bool) {
	for {
		lines := []textfmt.MenuLine{line(textfmt.MenuTitle, title), line(textfmt.MenuBlank, "")}
		for i, t := range items {
			lines = append(lines, row(i == cur, t, ""))
		}
		n.k.Screen.Draw(append(lines, line(textfmt.MenuBlank, ""), line(textfmt.MenuHint, pickHint)))
		switch n.key() {
		case keyUp:
			cur = (cur + len(items) - 1) % len(items)
		case keyDown:
			cur = (cur + 1) % len(items)
		case keyEnter, keySpace:
			return cur, true
		case keyEsc:
			return 0, false
		}
	}
}

// claude chooses where Claude may run one action.
func (n *menu) claude(c extension.Command) {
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
	i, ok := n.pick("Can Claude "+c.Brief+"?", items, cur)
	switch {
	case !ok:
	case items[i] == yes:
		n.a.Allowed[c.Name] = Everywhere
	case items[i] == no:
		n.a.Allowed[c.Name] = extension.Allowed{}
	default:
		if folders, ok := n.tick("In which folders can Claude "+c.Brief+"?", now.Folders); ok {
			n.a.Allowed[c.Name] = extension.Allowed{Folders: folders}
		}
	}
}

// tick has some of the folders ticked; false when the user goes back.
func (n *menu) tick(title string, ticked []string) ([]string, bool) {
	names := n.k.Folders
	on := map[string]bool{}
	for _, f := range ticked {
		on[f] = true
	}
	cur, note := 0, ""
	for {
		lines := []textfmt.MenuLine{line(textfmt.MenuTitle, title), line(textfmt.MenuBlank, "")}
		for i, f := range names {
			box := "[ ] "
			if on[f] {
				box = "[x] "
			}
			lines = append(lines, row(i == cur, box+f, ""))
		}
		if note != "" {
			lines = append(lines, line(textfmt.MenuBlank, ""), line(textfmt.MenuNote, note))
		}
		n.k.Screen.Draw(append(lines, line(textfmt.MenuBlank, ""), line(textfmt.MenuHint, tickHint)))
		note = ""
		switch n.key() {
		case keyUp:
			cur = (cur + len(names) - 1) % len(names)
		case keyDown:
			cur = (cur + 1) % len(names)
		case keySpace:
			on[names[cur]] = !on[names[cur]]
		case keyEnter:
			out := slices.DeleteFunc(slices.Clone(names), func(f string) bool { return !on[f] })
			if len(out) > 0 {
				return out, true
			}
			note = "Tick a folder with Space first, or press Esc to go back."
		case keyEsc:
			return nil, false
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
