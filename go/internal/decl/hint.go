package decl

import "strings"

// Hint is a line that says what to run next: a command with its arguments. A
// terminal is given the command, a session the tool that does the same, or the
// command where no tool does.
type Hint struct {
	// Text is the line, with {do} where the command stands: "When done: {do}",
	// "2 pending changes; run {do} to answer them." After the word run the command
	// is in single quotes, and a tool is not run but used.
	Text    string
	Command string // its words after nestbox
	// Args are the arguments: the name that both the command's argument and the
	// tool's have, and the value, or a placeholder such as <name>.
	Args []HintArg
	// Options are further options of the command line alone, as --json.
	Options string
	// Or is more of the line, about another command.
	Or *Hint
}

// HintArg is one argument of a hint. Flag says that the command takes it as an
// option; a value of "" is a switch.
type HintArg struct {
	Name, Value string
	Flag        bool
}

// HintAt is the hint with value in place of <id>.
func (h Hint) HintAt(value string) Hint {
	args := make([]HintArg, len(h.Args))
	for i, a := range h.Args {
		a.Value = strings.ReplaceAll(a.Value, "<id>", value)
		args[i] = a
	}
	h.Args = args
	if h.Or != nil {
		or := h.Or.HintAt(value)
		h.Or = &or
	}
	return h
}

// Line is the hint for a reader: tool is the tool that does what the command
// does, "" for a terminal and where none does.
func (h Hint) Line(tool string) string {
	if tool != "" && h.Options == "" {
		do, sep := tool, " with "
		for _, a := range h.Args {
			v := a.Value
			if v == "" {
				v = "true"
			}
			do += sep + a.Name + " " + v
			sep = ", "
		}
		s := strings.ReplaceAll(strings.ReplaceAll(h.Text, "run {do}", "use {do}"), "Run {do}", "Use {do}")
		return strings.ReplaceAll(s, "{do}", do)
	}
	do := "nestbox " + h.Command
	for _, a := range h.Args {
		if a.Flag && a.Name == "verbose" {
			do += " -v"
		} else if a.Flag {
			do += " --" + strings.ReplaceAll(a.Name, "_", "-")
		}
		if a.Value != "" {
			do += " " + a.Value
		}
	}
	if h.Options != "" {
		do += " " + h.Options
	}
	s := strings.ReplaceAll(strings.ReplaceAll(h.Text, "run {do}", "run '"+do+"'"), "Run {do}", "Run '"+do+"'")
	return strings.ReplaceAll(s, "{do}", do)
}
