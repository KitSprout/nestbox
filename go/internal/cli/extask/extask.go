// Package extask asks a person at a terminal what an extension needs to
// know: its settings, and which sessions may run its actions.
package extask

import (
	"fmt"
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
}

// All asks an extension's settings and which sessions may run its
// actions; x, when not nil, is the installed extension whose present values
// are the defaults. False: the input ended or was interrupted.
func (k Asker) All(name string, m *extension.Manifest, x *extension.Installed) (Answers, bool) {
	a := Answers{Settings: map[string]string{}, Allowed: map[string]extension.Allowed{}}
	o := k.Out
	if len(m.Settings) > 0 {
		o.Blank()
		o.Heading("Settings")
	}
	for _, s := range m.Settings {
		now, has := "", false
		switch {
		case x != nil:
			now, has = x.Value(s)
		case s.Default != nil:
			now, has = *s.Default, true
		}
		v, given, ok := k.setting(s, now, has)
		if !ok {
			return a, false
		}
		if given {
			a.Settings[s.Key] = v
		}
	}
	var actions []string
	for _, c := range m.Commands {
		if c.Kind == extension.Action && c.Disabled == "" {
			actions = append(actions, c.Name)
		}
	}
	if len(actions) == 0 {
		return a, true
	}
	o.Blank()
	before := map[string]extension.Allowed{}
	if x != nil {
		before = x.Record.Allowed
	}
	return a, k.allowed(name, actions, before, a.Allowed)
}

// prompt asks for one line; false at the end of the input or an interrupt.
func (k Asker) prompt(text string) (string, bool) {
	k.Out.Prompt(text + " ")
	line, ok := k.ReadLine()
	if !ok {
		k.Out.Break()
		return "", false
	}
	return strings.TrimSpace(line), true
}

// Yes asks a yes or no question; anything that is neither is the default.
func (k Asker) Yes(question string, def bool) bool {
	v, ok := k.yesNo(question, def)
	return ok && v
}

func (k Asker) yesNo(question string, def bool) (value, ok bool) {
	hint := " [y/N]"
	if def {
		hint = " [Y/n]"
	}
	line, ok := k.prompt(question + hint)
	switch {
	case !ok:
		return false, false
	case def:
		return !slices.Contains([]string{"n", "no"}, strings.ToLower(line)), true
	}
	return api.IsYes(line), true
}

// setting asks one setting until its answer fits. An empty answer keeps
// the value shown; given says the setting has a value afterwards.
func (k Asker) setting(s extension.Setting, now string, has bool) (value string, given, ok bool) {
	if s.Type == extension.TypeSwitch {
		on, ok := k.yesNo("  "+s.Ask, has && now == extension.On)
		return map[bool]string{true: extension.On, false: extension.Off}[on], ok, ok
	}
	ask := "  " + s.Ask
	if len(s.Choices) > 0 {
		ask += " (" + strings.Join(s.Choices, ", ") + ")"
	}
	switch {
	case has && s.Optional && s.Default == nil:
		ask += " [" + textfmt.HomePath(now, k.Home) + ", - for none]"
	case has:
		ask += " [" + textfmt.HomePath(now, k.Home) + "]"
	case s.Optional:
		ask += " [none]"
	}
	for {
		line, ok := k.prompt(ask + ":")
		switch {
		case !ok:
			return "", false, false
		case line == "" && has:
			return s.Full(now, k.Home, k.Dir), true, true
		case s.Optional && (line == "" || line == "-" && has):
			return "", false, true
		case line == "":
			k.Out.Line(2, 4, "It needs a value.")
			continue
		}
		if err := s.Check(line); err != nil {
			k.Out.Line(2, 4, sentence(err.Error()))
			continue
		}
		return s.Full(line, k.Home, k.Dir), true, true
	}
}

// allowed asks which sessions may run the extension's actions: one
// question for all of them, or one for each when the user asks for that.
func (k Asker) allowed(name string, actions []string, before, out map[string]extension.Allowed) bool {
	if len(actions) > 1 {
		same := true
		for _, a := range actions[1:] {
			same = same && allowedText(before[a]) == allowedText(before[actions[0]]) && before[a].ByHand == before[actions[0]].ByHand
		}
		def := "each"
		if same {
			def = allowedText(before[actions[0]])
		}
		o := k.Out
		o.Line(0, 2, fmt.Sprintf("Let sessions run the actions of %s: %s?", name, strings.Join(actions, ", ")))
		allowed, each, ok := k.sessions("(no, all, folder names, or each to be asked one by one)", def, true)
		if !ok {
			return false
		}
		if !each {
			if allowed.ByHand, ok = k.yesNo(byHandQuestion, same && before[actions[0]].ByHand); !ok {
				return false
			}
			for _, a := range actions {
				out[a] = allowed
			}
			return true
		}
	}
	for _, a := range actions {
		allowed, _, ok := k.sessions(fmt.Sprintf("Let sessions run '%s %s'? (no, all, or folder names)", name, a), allowedText(before[a]), false)
		if !ok {
			return false
		}
		if allowed.ByHand, ok = k.yesNo(byHandQuestion, before[a].ByHand); !ok {
			return false
		}
		out[a] = allowed
	}
	return true
}

const byHandQuestion = "Also sessions you open yourself with 'claude'?"

func allowedText(a extension.Allowed) string {
	switch {
	case a.All:
		return "all"
	case len(a.Folders) > 0:
		return strings.Join(a.Folders, ", ")
	}
	return "no"
}

// sessions asks for no, all or folder names until the answer fits.
func (k Asker) sessions(question, def string, orEach bool) (a extension.Allowed, each, ok bool) {
	for {
		line, ok := k.prompt(question + " [" + def + "]:")
		if !ok {
			return a, false, false
		}
		if line == "" {
			line = def
		}
		switch strings.ToLower(line) {
		case "no", "n":
			return a, false, true
		case "all":
			return extension.Allowed{All: true}, false, true
		case "each":
			if orEach {
				return a, true, true
			}
		}
		var names []string
		wrong := ""
		for _, w := range strings.FieldsFunc(line, func(c rune) bool { return c == ',' || c == ' ' }) {
			switch {
			case k.Folders != nil && !slices.Contains(k.Folders, w):
				wrong = w
			case !slices.Contains(names, w):
				names = append(names, w)
			}
		}
		if wrong != "" || len(names) == 0 {
			k.Out.Line(2, 4, fmt.Sprintf("No folder named %q; the folders are %s.", wrong, strings.Join(k.Folders, ", ")))
			continue
		}
		return extension.Allowed{Folders: names}, false, true
	}
}

// sentence is a reason as a sentence of its own.
func sentence(s string) string { return strings.ToUpper(s[:1]) + s[1:] + "." }
