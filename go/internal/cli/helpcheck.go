package cli

import (
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/cli/console"
	"nestbox/internal/decl"
)

// HelpProblems says where the help does not match the declared commands: what
// is written by hand here (the everyday list, the order of help all, the
// meanings of the arguments) does not follow a new or changed command by
// itself. Empty when all of it does.
func HelpProblems(decls []*decl.Decl) []string {
	var out []string
	bad := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }
	t := console.NewTable(decls)
	byName := map[string]console.Command{}
	for _, c := range t.Cmds {
		byName[c.Name] = c
	}

	// The everyday list: each line a declared command with its own Brief.
	var listed []string
	for _, l := range everydayHelp {
		form, brief, ok := strings.Cut(strings.TrimPrefix(l, "  "), "  ")
		if !strings.HasPrefix(l, "  ") || !ok {
			continue
		}
		name, _, _ := strings.Cut(form, " <")
		listed = append(listed, name)
		if c, ok := byName[name]; !ok {
			bad("help lists %q, which is no command", name)
		} else if brief = strings.TrimSpace(brief); brief != c.Brief {
			bad("help says %q of %s, its Brief says %q", brief, name, c.Brief)
		}
	}
	if !slices.Equal(listed, everydayNames) {
		bad("the lines of help are %v, everydayNames %v", listed, everydayNames)
	}

	for _, c := range t.Cmds {
		if c.Brief == "" {
			bad("%s has no Brief, its line in the help", c.Name)
		}
		if len(c.Examples) == 0 {
			bad("%s has no example for its help", c.Name)
		}
		if !slices.Contains(everydayNames, c.Name) && !slices.Contains(allOrder, c.Words[0]) {
			bad("%s has no place in the order of help all (allOrder)", c.Name)
		}
		for _, p := range console.Positionals(c.Command) {
			name := "<" + p.Name + ">"
			if argDocs[c.Name+" "+name] == "" && argDocs[name] == "" {
				bad("%s: the help does not say what %s is (argDocs)", c.Name, name)
			}
		}
		// The form and the options name the same ones.
		for _, f := range c.Flags {
			dash := "--" + f.Name
			if f.Short {
				dash = "-" + f.Name
			}
			if !slices.Contains(optionsIn(c.Synopsis), dash) {
				bad("%s takes %s, its form does not show it", c.Name, dash)
			}
		}
		for _, o := range optionsIn(c.Synopsis) {
			if o != "--json" && !slices.ContainsFunc(c.Flags, func(f decl.Flag) bool { return strings.TrimLeft(o, "-") == f.Name }) {
				bad("%s shows %s in its form and does not take it", c.Name, o)
			}
		}
	}
	for _, w := range allOrder {
		if !slices.ContainsFunc(t.Cmds, func(c console.Command) bool { return c.Words[0] == w }) {
			bad("the order of help all has %q, which is no command", w)
		}
	}
	return out
}

// optionsIn are the options a synopsis shows.
func optionsIn(synopsis string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(synopsis, func(r rune) bool { return strings.ContainsRune(" []|", r) }) {
		if strings.HasPrefix(w, "-") {
			out = append(out, w)
		}
	}
	return out
}
