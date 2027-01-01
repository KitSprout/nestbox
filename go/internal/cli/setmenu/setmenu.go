// Package setmenu is the menu of nestbox's settings: every setting on one
// list that scrolls, a page for each folder, and one list of what was changed
// before it is saved.
package setmenu

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"nestbox/internal/cli/menu"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// Data are the settings as the warden gives them for the menu.
type Data struct {
	Host     string    `json:"host"`
	Settings []Setting `json:"settings"`
	Folders  []Folder  `json:"folders"`
}

// Folder are the settings of the entry or of a folder.
type Folder struct {
	Folder   string    `json:"folder"`
	Settings []Setting `json:"settings"`
}

// Setting is one setting: Own is the text its own place holds, Value what
// counts and From where that comes from when Own is empty, Under what counts
// without a value of its own.
type Setting struct {
	Key       string   `json:"key"`
	Label     string   `json:"label"` // its row's name, where that is not the key
	Page      string   `json:"page"`  // the operation of a list's page
	Group     string   `json:"group"`
	About     string   `json:"about"`
	Form      string   `json:"form"`
	Choices   []string `json:"choices"`
	Titles    []string `json:"titles"` // the choices as they are shown, where that is not the value
	Own       string   `json:"own"`
	Value     string   `json:"value"`
	From      string   `json:"from"`
	Under     string   `json:"under"`
	UnderFrom string   `json:"under_from"`
	Nothing   string   `json:"nothing"`
	Parent    string   `json:"parent"` // the host key its value comes from without its own
	Claude    bool     `json:"claude"`
	Fixed     string   `json:"fixed"`
}

// Edits are the settings the user changed, as the warden takes a change of
// several settings.
type Edits struct {
	Changes []Edit `json:"changes"`
}

// Edit is one of them: Key names one of nestbox's own, whose values are texts as
// its file writes them, and Path one of Claude Code's, whose values are JSON.
type Edit struct {
	Key    string          `json:"key,omitempty"`
	Folder string          `json:"folder,omitempty"`
	Path   string          `json:"key_path,omitempty"`
	Value  json.RawMessage `json:"value,omitempty"`
	Remove bool            `json:"remove,omitempty"` // take it out of its place
	// Old is what its place held when the menu was opened: "" for nothing of
	// nestbox's own, null for nothing of Claude Code's.
	Old json.RawMessage `json:"old"`
}

func inJSON(text string) json.RawMessage {
	b, _ := json.Marshal(text)
	return b
}

// Plan is a change of the edits, proposed and not yet confirmed, or applied already
// where none of them asks for a confirmation.
type Plan struct {
	Applied bool `json:"-"`
	Asks    bool `json:"asks"` // of one looked at: it needs the user's yes

	ID    string   `json:"id"`
	Rows  []Row    `json:"rows"`
	Notes []string `json:"notes"`
}

// Row says when one setting a plan changes takes effect.
type Row struct {
	Folder string `json:"folder"`
	Key    string `json:"key"`
	When   string `json:"when"`
}

// Host is what the menu needs of the command.
type Host interface {
	// Parse reads a value typed for one of nestbox's own keys as its file
	// writes it.
	Parse(key, typed string) (string, error)
	// List asks the operation of a list's page for the list as the menu holds it.
	List(op string, a decl.ListAsk) (decl.ListShown, error)
	// Look says what a change of the edits would do, and proposes nothing.
	Look(Edits) (Plan, error)
	// Propose proposes a change of the edits; the error says why it is
	// refused.
	Propose(Edits) (Plan, error)
	// Drop takes a proposed change back.
	Drop(id string)
}

const (
	mainHint   = "↑↓ move · type to search · Enter change or choose · Esc leave"
	folderHint = "↑↓ move · Enter change or choose · Esc back"
	aloneHint  = "↑↓ move · Enter change or choose · Esc leave"
	saveHint   = "↑↓ move · Enter choose · Esc back"

	// aboutLines are the lines kept for the text about the chosen setting, so
	// that the list does not move with it.
	aboutLines = 3
)

// item is a setting in the menu, with what the user made of it.
type item struct {
	Setting
	folder string // the entry's or the folder's name; "" for the host
	parent *item  // the host's setting its value comes from without its own
	edited bool
	text   string   // what its place is to hold, as its file writes it; "" for nothing
	value  string   // that value as a person types it
	says   []string // what a list that was changed does, in sentences
}

// name is the key as its page shows it: a folder's without its start.
func (it *item) name() string {
	if it.Label != "" {
		return it.Label
	}
	if it.folder == "" {
		return it.Key
	}
	return strings.TrimPrefix(strings.TrimPrefix(it.Key, "folder."), "entry.")
}

// title is the heading of the setting's own page.
func (it *item) title() string {
	switch {
	case it.Label == "":
		return it.name()
	case it.folder == "":
		return it.Label + ": host default"
	}
	return it.Label + ": " + it.folder
}

// now is the value the setting would have and where that comes from.
func (it *item) now() (value, from string) {
	switch {
	case it.edited && it.text != "":
		return it.value, ""
	case it.edited, it.Own == "" && it.parent != nil:
		return it.under()
	}
	return it.Value, it.From
}

// under is the value that would count without one of its own and where that
// comes from: a host default as it is changed in this menu.
func (it *item) under() (value, from string) {
	if it.parent == nil || !it.parent.edited {
		return it.Under, it.UnderFrom
	}
	value, from = it.parent.now()
	if from == "" {
		from = "host default"
	}
	return value, from
}

// put gives the setting a value; what its place holds already is no change.
func (it *item) put(text, value string) {
	it.edited, it.text, it.value = text != it.Own, text, value
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// change is the value before and after; where only the place changes that
// holds it, the other place is named.
func (it *item) change() string {
	value, from := it.now()
	if it.isList() {
		return it.listChange(value, from)
	}
	before, after := orDash(it.Value), orDash(value)
	if before == after && from != "" {
		after += " (" + from + ")"
	} else if before == after && it.From != "" {
		before += " (" + it.From + ")"
	}
	return before + " → " + after
}

func (it *item) row(on bool) textfmt.MenuLine {
	value, from := it.now()
	if it.isList() && from != "" {
		value, from = it.follows(value, from), ""
	}
	l := menu.Row(on, it.name(), orDash(value))
	if it.edited {
		l.Value, l.Changed = it.change(), true
	}
	if from != "" {
		l.Note = "(" + from + ")"
	}
	return l
}

type page struct {
	*menu.Menu
	host    Host
	title   string
	items   []*item // the host's
	folders []string
	of      map[string][]*item // a folder's
}

// Run shows the menu, at once on the page of folder when that is not "", and
// gives the proposed change the user chose to save; nil: nothing is changed.
func Run(m *menu.Menu, d Data, folder string, h Host) *Plan {
	defer m.Close()
	p := &page{Menu: m, host: h, title: "Settings of " + d.Host, of: map[string][]*item{}}
	for _, s := range d.Settings {
		p.items = append(p.items, &item{Setting: s})
	}
	for _, f := range d.Folders {
		p.folders = append(p.folders, f.Folder)
		for _, s := range f.Settings {
			it := &item{Setting: s, folder: f.Folder}
			if i := slices.IndexFunc(p.items, func(h *item) bool { return h.Key == s.Parent }); i >= 0 {
				it.parent = p.items[i]
			}
			p.of[f.Folder] = append(p.of[f.Folder], it)
		}
	}
	if folder != "" {
		return p.folder(folder, true)
	}
	return p.main()
}

// changed are the settings the user changed: the host's, then each folder's.
func (p *page) changed() []*item {
	all := slices.Clone(p.items)
	for _, f := range p.folders {
		all = append(all, p.of[f]...)
	}
	return slices.DeleteFunc(all, func(it *item) bool { return !it.edited })
}

// ending are the rows that end a page, the one of at 0 or 1 chosen.
func (p *page) ending(at int) []textfmt.MenuLine {
	count := ""
	if n := len(p.changed()); n == 1 {
		count = "1 change"
	} else if n > 1 {
		count = fmt.Sprintf("%d changes", n)
	}
	return []textfmt.MenuLine{{}, menu.Row(at == 0, "Save", count), menu.Row(at == 1, "Cancel", "")}
}

func about(text string) textfmt.MenuLine {
	return textfmt.MenuLine{Kind: textfmt.MenuAbout, Label: text, Least: aboutLines}
}

// leave ends a page that saves: with changes it shows them. done: the menu is
// over, with the change to carry out, if any; else note is why it goes on. out says
// that the user pressed Esc: they want to get out, so nothing is saved by that alone.
func (p *page) leave(out bool) (plan *Plan, done bool, note string) {
	if len(p.changed()) == 0 {
		return nil, true, ""
	}
	return p.save(out)
}

// main runs the list of every setting.
func (p *page) main() *Plan {
	cur, at, find, note := 0, 0, "", ""
	for {
		rows := p.found(find)
		if len(rows) == 0 && cur == 0 {
			cur = -1 // Enter after a search without a match saves nothing
		}
		out := textfmt.Page{Top: []textfmt.MenuLine{{Kind: textfmt.MenuTitle, Label: p.title, Value: find}, {}}, At: &at}
		group := ""
		for i, r := range rows {
			if r.group != group || i == 0 && r.group != "" {
				if i > 0 {
					out.List = append(out.List, textfmt.MenuLine{})
				}
				out.List = append(out.List, menu.Line(textfmt.MenuHeading, r.group))
				group = r.group
			}
			out.List = append(out.List, r.line(i == cur))
		}
		text := ""
		switch {
		case len(rows) == 0:
			out.List = append(out.List, menu.Line(textfmt.MenuNote, "Nothing matches."))
		case cur >= 0 && cur < len(rows):
			text = rows[cur].about
		}
		out.Foot = p.ending(cur - len(rows))
		if cur < 0 {
			out.Foot = p.ending(-1)
		}
		out.Foot = append(out.Foot, menu.Foot(mainHint, menu.Line(textfmt.MenuNote, note), about(text))...)
		p.Show(out)
		note = ""
		key, leave := p.Key(), false
		if key == menu.Space && find != "" { // it belongs to the text searched for
			find, cur, at = find+key, 0, 0
			continue
		}
		switch key {
		case menu.Esc:
			if find != "" && !p.Stopped() {
				find, cur, at = "", 0, 0
				continue
			}
			leave = true
		case menu.Back:
			if find != "" {
				_, n := utf8.DecodeLastRuneInString(find)
				find, cur, at = find[:len(find)-n], 0, 0
			}
		case menu.Enter, menu.Space:
			switch {
			case cur < 0:
			case cur < len(rows):
				rows[cur].open()
			case cur == len(rows):
				leave = true
			default:
				return nil
			}
		default:
			if to, ok := menu.Move(key, cur, len(rows)+2); ok {
				cur = to
			} else if key != "" {
				find, cur, at = find+key, 0, 0
			}
		}
		if p.Stopped() {
			return nil
		}
		if leave {
			plan, done, why := p.leave(key == menu.Esc)
			if done {
				return plan
			}
			note = why
		}
	}
}

// listed is one row of the list of every setting.
type listed struct {
	group, about string
	line         func(on bool) textfmt.MenuLine
	open         func()
}

// found are the rows a search finds: a setting by its key, its description or
// its heading, a folder also by what its page has.
func (p *page) found(find string) []listed {
	find = strings.ToLower(find)
	hit := func(texts ...string) bool {
		return find == "" || strings.Contains(strings.ToLower(strings.Join(texts, " ")), find)
	}
	var out []listed
	add := func(first bool) {
		for _, it := range p.items {
			if (it.Group == "") == first && hit(it.Key, it.Label, it.About, it.Group) {
				out = append(out, listed{group: it.Group, about: it.About, line: it.row, open: func() { p.change(it) }})
			}
		}
	}
	add(true)
	for _, f := range p.folders {
		texts := []string{f, "folders"}
		for _, it := range p.of[f] {
			texts = append(texts, it.name(), it.Key)
		}
		if hit(texts...) {
			out = append(out, listed{group: "Folders", about: p.folderAbout(f), line: func(on bool) textfmt.MenuLine { return menu.Row(on, f, p.summary(f)) },
				open: func() { p.folder(f, false) }})
		}
	}
	add(false)
	return out
}

func (p *page) folderAbout(f string) string {
	if f == "entry" {
		return "The settings of the entry."
	}
	return "The settings of the folder " + f + "."
}

// summary is a folder's row: its mode, its model and how much was changed.
func (p *page) summary(f string) string {
	n := 0
	mode, model := "-", "-"
	for _, it := range p.of[f] {
		value, _ := it.now()
		switch it.name() {
		case "permission_mode":
			mode = orDash(value)
		case "model":
			model = orDash(value)
		}
		if it.edited {
			n++
		}
	}
	out := mode + " · " + model
	if n > 0 {
		out += fmt.Sprintf(" · %d changed", n)
	}
	return out
}

// folder runs the page of a folder; alone, when the menu opened on it, it
// saves by itself.
func (p *page) folder(f string, alone bool) *Plan {
	items := p.of[f]
	cur, at, note := 0, 0, ""
	for {
		out := textfmt.Page{Top: []textfmt.MenuLine{menu.Line(textfmt.MenuTitle, "Settings of "+f), {}}, At: &at}
		for i, it := range items {
			out.List = append(out.List, it.row(i == cur))
		}
		rows, hint, text := len(items), folderHint, ""
		if cur < len(items) {
			text = items[cur].About
		}
		if alone {
			out.Foot, rows, hint = p.ending(cur-len(items)), rows+2, aloneHint
		}
		out.Foot = append(out.Foot, menu.Foot(hint, menu.Line(textfmt.MenuNote, note), about(text))...)
		p.Show(out)
		note = ""
		key, leave := p.Key(), false
		switch key {
		case menu.Esc:
			leave = true
		case menu.Enter, menu.Space:
			switch {
			case cur < len(items):
				p.change(items[cur])
			case cur == len(items):
				leave = true
			default:
				return nil
			}
		}
		if p.Stopped() || leave && !alone {
			return nil
		}
		if leave {
			plan, done, why := p.leave(key == menu.Esc)
			if done {
				return plan
			}
			note = why
		}
		cur, _ = menu.Move(key, cur, rows)
	}
}

// change has one setting changed, the way its form asks for.
func (p *page) change(it *item) {
	switch {
	case it.Fixed != "":
		p.only(it, it.Fixed, "")
	case it.Form == string(settings.FormTable):
		command := "nestbox settings set " + it.Key + " '<value>'"
		if strings.HasPrefix(it.Key, "folder.") {
			command += " --folder " + it.folder
		}
		p.only(it, "This one holds a table; set it with:", command)
	case it.Form == string(settings.FormSwitch):
		value, _ := it.now()
		off, on := "false", "true"
		if len(it.Choices) == 2 {
			off, on = it.Choices[0], it.Choices[1]
		}
		p.put(it, map[bool]string{true: off, false: on}[value == on])
	case it.Form == string(settings.FormChoice):
		items := append([]string{it.use()}, it.Choices...)
		titles := items
		if len(it.Titles) == len(it.Choices) {
			titles = append(items[:1:1], it.Titles...)
		}
		cur := 0
		if value, from := it.now(); from == "" {
			cur = max(slices.Index(it.Choices, value)+1, 0)
		}
		switch i, ok := p.Pick(it.name(), it.About, titles, cur); {
		case !ok:
		case i == 0:
			it.put("", "")
		default:
			it.put(p.text(it, items[i]), items[i])
		}
	case it.isList():
		p.list(it)
	default:
		p.typed(it)
	}
}

// put gives a setting a value it need not be asked about; without a value of
// its own, the one it has now is no change.
func (p *page) put(it *item, value string) {
	if under, _ := it.under(); it.Own == "" && value == under {
		it.put("", "")
		return
	}
	it.put(p.text(it, value), value)
}

// text is a value picked or turned over as its file writes it.
func (p *page) text(it *item, value string) string {
	if value == "true" || value == "false" {
		return value
	}
	b, _ := json.Marshal(value)
	return string(b)
}

// use says what taking a setting's own value out gives.
func (it *item) use() string {
	under, from := it.under()
	what := orDash(under)
	if under == "" {
		what = it.Nothing
	}
	switch from {
	case "default":
		return "Use the default (" + what + ")"
	case "host default":
		return "Use the host's default (" + what + ")"
	}
	return "Use the value of the " + from + " (" + what + ")"
}

// typed has a value typed until it fits; empty takes it out.
func (p *page) typed(it *item) {
	value, _ := it.now()
	use := it.use()
	text := ""
	typed, ok := p.Type(menu.Typing{Title: it.name(), About: it.About, Text: value,
		Hint: "Enter keep · empty: " + strings.ToLower(use[:1]) + use[1:] + " · Esc back",
		Check: func(typed string) string {
			var err error
			switch {
			case typed == "":
				text = ""
			case it.Claude:
				b, _ := json.Marshal(typed)
				text = string(b)
			default:
				text, err = p.host.Parse(it.Key, typed)
			}
			if err != nil {
				return sentence(strings.TrimPrefix(err.Error(), it.Key+": "))
			}
			return ""
		}})
	if ok && typed == value {
		return // looked at, not changed
	}
	if ok {
		it.put(text, typed)
	}
}

// sentence is an error's text as a sentence.
func sentence(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return strings.TrimSuffix(string(unicode.ToUpper(r))+s[n:], ".") + "."
}

// only shows a setting the menu does not change, with why and, when there is
// one, the command that does.
func (p *page) only(it *item, why, command string) {
	for {
		list := []textfmt.MenuLine{menu.Line(textfmt.MenuNote, orDash(it.Value)), {}, menu.Line(textfmt.MenuNote, why)}
		if command != "" {
			list = append(list, menu.Line(textfmt.MenuNote, command))
		}
		p.Show(textfmt.Page{Top: []textfmt.MenuLine{menu.Line(textfmt.MenuTitle, it.name()), {}},
			List: append(list, textfmt.MenuLine{}, menu.Row(true, "Back", "")), Foot: menu.Foot("Enter or Esc back")})
		switch p.Key() {
		case menu.Enter, menu.Space, menu.Esc:
			return
		}
	}
}

// save proposes what was changed and shows what it does; done when the user
// saves it or discards it all, or when it needed no yes and is applied already; else the
// menu goes on, with why it was refused. With out the list is shown whatever the settings,
// and one that needs no yes is proposed only by the list's own Save.
func (p *page) save(out bool) (plan *Plan, done bool, note string) {
	var e Edits
	items, wide := p.changed(), 0
	for _, it := range items {
		if it.isList() { // the host's may have been changed since
			l := &listing{p: p, it: it}
			if l.ask(nil) == "" {
				it.says = l.Says
			}
		}
		wide = max(wide, textfmt.DisplayWidth(it.folder))
		c := Edit{Key: it.Key, Remove: it.text == "", Old: inJSON(it.Own)}
		if !c.Remove {
			c.Value = inJSON(it.text)
		}
		if strings.HasPrefix(it.Key, "folder.") {
			c.Folder = it.folder
		}
		if it.Claude {
			c = Edit{Folder: it.folder, Path: it.Key, Remove: c.Remove, Old: json.RawMessage("null")}
			if it.text != "" {
				c.Value = json.RawMessage(it.text)
			}
			if it.Own != "" {
				c.Old = json.RawMessage(it.Own)
			}
		}
		e.Changes = append(e.Changes, c)
	}
	var made Plan
	var err error
	if out {
		made, err = p.host.Look(e)
	}
	if err == nil && (!out || made.Asks) {
		made, err = p.host.Propose(e)
	}
	if err != nil {
		return nil, false, err.Error()
	}
	drop := func() {
		if made.ID != "" {
			p.host.Drop(made.ID)
		}
	}
	if made.Applied {
		return &made, true, ""
	}
	when := func(it *item) string {
		for _, r := range made.Rows {
			if r.Folder == it.folder && r.Key == it.Key {
				return r.When
			}
		}
		return ""
	}
	cur, at := len(items), 0
	for {
		out := textfmt.Page{Top: []textfmt.MenuLine{menu.Line(textfmt.MenuTitle, "Save these changes?"), {}}, At: &at}
		for i, it := range items {
			label := it.name()
			if it.folder != "" {
				label = it.folder + strings.Repeat(" ", wide-textfmt.DisplayWidth(it.folder)+2) + label
			}
			l := menu.Row(i == cur, label, it.change())
			l.Note = when(it)
			out.List = append(out.List, l)
		}
		for i, n := range slices.Concat(listsSay(items), made.Notes) {
			if i == 0 {
				out.List = append(out.List, textfmt.MenuLine{})
			}
			out.List = append(out.List, menu.Line(textfmt.MenuNote, n))
		}
		at := cur - len(items)
		out.Foot = append([]textfmt.MenuLine{{}, menu.Row(at == 0, "Save", ""), menu.Row(at == 1, "Back", ""), menu.Row(at == 2, "Discard them", "")},
			menu.Foot(saveHint)...)
		p.Show(out)
		key := p.Key()
		switch key {
		case menu.Enter, menu.Space:
			switch at {
			case 0:
				if made.ID == "" {
					if made, err = p.host.Propose(e); err != nil {
						return nil, false, err.Error()
					}
				}
				return &made, true, ""
			case 1:
				drop()
				return nil, false, ""
			case 2:
				drop()
				return nil, true, ""
			}
		case menu.Esc:
			drop()
			return nil, p.Stopped(), ""
		}
		cur, _ = menu.Move(key, cur, len(items)+3)
	}
}
