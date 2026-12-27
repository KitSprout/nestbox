package console

import (
	"regexp"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
)

// Command is a declared terminal command with what the command line reads
// from its synopsis.
type Command struct {
	decl.Command
	Words []string
	Pos   []Positional
	// Ext is set for a command of an installed extension: the extension, the
	// command as its manifest declares it, and what each argument is.
	Ext        *extension.Installed
	ExtCommand manifest.Command
	ArgDocs    map[string]string
}

// Positional is an argument written <name> in a synopsis; one inside
// brackets may be left out, and one ending in "..." takes the rest.
type Positional struct {
	Name     string
	Optional bool
	Rest     bool
	// With says it is in the same brackets as the one before it: both are
	// given or neither.
	With bool
}

// Table is every declared command and operation, read from the modules'
// declarations.
type Table struct {
	Cmds []Command
	Ops  map[string]decl.Op
	// About is what each noun's commands are about, as modules declared it.
	About map[string]string
}

// NewTable reads the commands and operations the modules declare.
func NewTable(decls []*decl.Decl) *Table {
	t := &Table{Ops: map[string]decl.Op{}, About: map[string]string{}}
	for _, d := range decls {
		for _, o := range d.Ops() {
			t.Ops[o.Name] = o
		}
	}
	for _, d := range decls {
		for _, n := range d.Nouns() {
			t.About[n.Name] = n.About
		}
		for _, c := range d.Commands() {
			t.Cmds = append(t.Cmds, Command{Command: c, Words: strings.Fields(c.Name),
				Pos: Positionals(c)})
		}
	}
	return t
}

// Find returns the command whose name is the longest run of words at the
// start of args, and the arguments after it.
func (t *Table) Find(args []string) (Command, []string, bool) {
	var best Command
	found := false
	for _, c := range t.Cmds {
		if len(c.Words) > len(args) || found && len(c.Words) <= len(best.Words) {
			continue
		}
		match := true
		for i, w := range c.Words {
			if args[i] != w {
				match = false
				break
			}
		}
		if match {
			best, found = c, true
		}
	}
	if !found {
		return Command{}, nil, false
	}
	return best, args[len(best.Words):], true
}

// Under lists the commands whose name starts with the given words: what a
// group word such as "changes" or "inbox" stands for.
func (t *Table) Under(words []string) []Command {
	var out []Command
	for _, c := range t.Cmds {
		if len(c.Words) >= len(words) && strings.Join(c.Words[:len(words)], " ") == strings.Join(words, " ") {
			out = append(out, c)
		}
	}
	return out
}

// Positionals reads the arguments out of a synopsis such as
// "nestbox events ack <id>" or "nestbox inbox read [<id>]". A flag's value
// placeholder is not an argument; one that has an alternative after it
// ("<id> | --folder <name>") is optional.
func Positionals(c decl.Command) []Positional {
	s := strings.TrimPrefix(c.Synopsis, "nestbox")
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, c.Name)
	valued := map[string]bool{}
	for _, f := range c.Flags {
		if f.Value != "" {
			valued["--"+f.Name] = true
		}
	}
	var out []Positional
	depth, skip, inside := 0, false, false
	toks := strings.Fields(s)
	for i, tok := range toks {
		open := strings.Count(tok, "[")
		bare := strings.Trim(tok, "[]|")
		depth += open
		switch {
		case skip:
			skip = false
		case strings.HasPrefix(bare, "--"):
			skip = valued[bare]
		case strings.HasPrefix(bare, "<") && (strings.HasSuffix(bare, ">") || strings.HasSuffix(bare, ">...")):
			name := strings.TrimSuffix(strings.TrimSuffix(bare, "..."), ">")[1:]
			// An argument with an alternative after it ("<id> | --folder <s>")
			// may be left out when the alternative is given.
			alt := i+1 < len(toks) && toks[i+1] == "|" || strings.HasSuffix(tok, "|")
			out = append(out, Positional{Name: name, Optional: depth > 0 || alt, Rest: strings.HasSuffix(bare, "..."), With: inside})
			inside = depth > 0
		}
		if depth -= strings.Count(tok, "]"); depth == 0 {
			inside = false
		}
	}
	return out
}

// Parsed is a command's command line read into its parts.
type Parsed struct {
	Flags map[string][]string
	Args  []string
	Help  bool
}

// OneArgument checks that a command run here was given its one argument.
func (r *Run) OneArgument(c Command, p Parsed) (code int, ok bool) {
	switch {
	case len(p.Args) == 0:
		return r.Usage(&c, "missing <%s>", c.Pos[0].Name), false
	case len(p.Args) > 1:
		return r.Usage(&c, "unexpected argument %q", p.Args[1]), false
	}
	return 0, true
}

// FlagValue is what the value of a command's option is called in its synopsis;
// "" for a switch.
func FlagValue(c Command, name string) string {
	for _, f := range c.Flags {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

// JSONName turns a command-line name into an argument's JSON name.
func JSONName(s string) string { return strings.ReplaceAll(s, "-", "_") }

// ShortForm is a command's synopsis as help lists it: without "nestbox"
// and without its options, which its own help gives.
func ShortForm(c Command) string {
	var b strings.Builder
	depth, skip := 0, false
	syn := strings.TrimPrefix(c.Synopsis, "nestbox ")
	for i := 0; i < len(syn); i++ {
		ch := syn[i]
		if ch == '[' {
			if depth == 0 {
				rest := strings.TrimLeft(syn[i+1:], " ")
				skip = strings.HasPrefix(rest, "-")
			}
			depth++
		}
		if !skip {
			b.WriteByte(ch)
		}
		if ch == ']' {
			depth--
			if depth == 0 {
				skip = false
			}
		}
	}
	form := altOption.ReplaceAllString(strings.Join(strings.Fields(b.String()), " "), "")
	return ShownForm(form)
}

// altOption is an alternative of a form that is an option ("| --folder
// <name>"), which help all leaves out with the other options.
var altOption = regexp.MustCompile(` \| --[a-z-]+( <[^>]+>)?`)

// argWord is an argument's name written with an underscore.
var argWord = regexp.MustCompile(`<[a-z]+(_[a-z]+)+>`)

// ShownForm is a command's form as a person reads it: an argument's name
// in words (<key path>, not <key_path>).
func ShownForm(s string) string {
	return argWord.ReplaceAllStringFunc(s, func(a string) string { return strings.ReplaceAll(a, "_", " ") })
}
